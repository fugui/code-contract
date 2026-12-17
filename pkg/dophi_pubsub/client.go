package dophi_pubsub

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"code-contract/pkg/csgdlink"
)

// ControlDialerFn allows injecting a mock control-plane socket dialer in unit tests.
type ControlDialerFn func(ctx context.Context, uid uint32, netnsPath string) (net.Conn, error)

// MQDialerFn allows injecting a mock MQ TCP dialer in unit tests.
type MQDialerFn func(ctx context.Context, addr string) (net.Conn, error)

// Config configures the pure Go pubsub Broker client.
type Config struct {
	UID               uint32
	ExpectedUserID    int // > 0 enables mqPort == 32500 + ExpectedUserID cross-check (disabled by default; Keeper allocates MQ ports from pool)
	SkipPortBaseCheck bool
	NetnsPath         string
	InstanceName      string
	Timeout           time.Duration
	ControlDialer     ControlDialerFn
	MQDialer          MQDialerFn
}

// PublishResult describes a completed 7-step one-way event injection.
type PublishResult struct {
	Topic         string
	TopicID       uint64
	MQAddr        string
	ReplayTraceID uint64
}

// Client implements the 7-step pure Go DophiServer pubsub publish flow (ADR-42 D2).
type Client struct {
	cfg       Config
	mu        sync.Mutex
	ctrlConn  net.Conn
	mqConn    net.Conn
	connID    uint32
	corrSeq   uint32
	seenAcks  map[uint64]bool
	pubTopics map[string]TopicPubAck
	mqRegSent map[uint64]bool
	msgSeq    map[uint64]uint64
}

// NewClient creates a pure Go pubsub Broker client.
func NewClient(cfg Config) *Client {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 3 * time.Second
	}
	if cfg.InstanceName == "" {
		cfg.InstanceName = fmt.Sprintf("cctr_inj_%d", os.Getpid())
	}
	// 默认禁用 mqPort == 32500+uid 交叉校验。MQ 数据面端口由 Keeper 端口池分配并经
	// 0x8003 ack 下发（直取自 ack 偏移 22/24..28），仅显式传入正整数 ExpectedUserID 时才启用校验。
	if cfg.SkipPortBaseCheck || cfg.ExpectedUserID <= 0 {
		cfg.ExpectedUserID = -1
	}
	return &Client{
		cfg:       cfg,
		seenAcks:  make(map[uint64]bool),
		pubTopics: make(map[string]TopicPubAck),
		mqRegSent: make(map[uint64]bool),
		msgSeq:    make(map[uint64]uint64),
	}
}

// Close idempotently closes MQ and DLNK control connections, triggering Broker cleanup.
func (c *Client) Close() error {
	c.mu.Lock()
	ctrl := c.ctrlConn
	mq := c.mqConn
	c.ctrlConn = nil
	c.mqConn = nil
	c.connID = 0
	c.seenAcks = make(map[uint64]bool)
	c.pubTopics = make(map[string]TopicPubAck)
	c.mqRegSent = make(map[uint64]bool)
	c.msgSeq = make(map[uint64]uint64)
	c.mu.Unlock()

	var firstErr error
	if mq != nil {
		if err := mq.Close(); err != nil {
			firstErr = err
		}
	}
	if ctrl != nil {
		if err := ctrl.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// ProbeEndpoint executes non-invasive Steps 1..4 on an isolated topic (CCTR_SELFTEST_<pid>),
// returning the Broker-assigned TopicPubAck (including real MQHost/MQPort) without publishing data.
func (c *Client) ProbeEndpoint(ctx context.Context, uid uint32, netnsPath string) (TopicPubAck, string, error) {
	tempCli := NewClient(Config{
		UID:               uid,
		ExpectedUserID:    c.cfg.ExpectedUserID,
		SkipPortBaseCheck: c.cfg.SkipPortBaseCheck,
		NetnsPath:         netnsPath,
		InstanceName:      fmt.Sprintf("cctr_chk_%d", os.Getpid()),
		Timeout:           c.cfg.Timeout,
		ControlDialer:     c.cfg.ControlDialer,
		MQDialer:          c.cfg.MQDialer,
	})
	defer func() { _ = tempCli.Close() }()

	if err := tempCli.ensureControlConnected(ctx); err != nil {
		return TopicPubAck{}, "", err
	}
	topic := fmt.Sprintf("CCTR_SELFTEST_%d", os.Getpid())
	ack, err := tempCli.registerTopicPub(topic)
	if err != nil {
		return TopicPubAck{}, "", err
	}
	if ack.TopicID == 0 || ack.MQPort == 0 {
		return TopicPubAck{}, "", fmt.Errorf("dophi_pubsub: invalid self-check ack %+v", ack)
	}
	detail := fmt.Sprintf("broker_ns%d ready (topicId=0x%x, mq=%s:%d)", uid, ack.TopicID, ack.MQHost, ack.MQPort)
	return ack, detail, nil
}

// SelfCheck executes non-invasive Steps 1..4 on an isolated topic (CCTR_SELFTEST_<pid>),
// verifying topicId and MQ address validity without publishing data or touching business topics.
func (c *Client) SelfCheck(ctx context.Context, uid uint32, netnsPath string) (string, error) {
	_, detail, err := c.ProbeEndpoint(ctx, uid, netnsPath)
	return detail, err
}

// PublishOneWay executes the 7-step flow to publish payload with a fresh replay_trace_id.
func (c *Client) PublishOneWay(ctx context.Context, topic string, rawPayload []byte, recordedTraceID uint64) (PublishResult, error) {
	if topic == "" {
		return PublishResult{}, fmt.Errorf("dophi_pubsub: empty topic")
	}
	if len(rawPayload) == 0 {
		return PublishResult{}, fmt.Errorf("dophi_pubsub: empty payload")
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.ensureControlConnectedLocked(ctx); err != nil {
		return PublishResult{}, err
	}

	ack, ok := c.pubTopics[topic]
	if !ok {
		var err error
		ack, err = c.registerTopicPubLocked(topic)
		if err != nil {
			_ = c.resetLocked()
			return PublishResult{}, err
		}
		c.pubTopics[topic] = ack
	}

	mqAddr := net.JoinHostPort(ack.MQHost, fmt.Sprintf("%d", ack.MQPort))
	if err := c.ensureMQConnectedLocked(ctx, mqAddr); err != nil {
		_ = c.resetLocked()
		return PublishResult{}, err
	}

	if !c.mqRegSent[ack.TopicID] {
		regPkt := EncodeMQPubRegFrame(ack.TopicID, topic, c.cfg.InstanceName)
		if err := c.setMQDeadline(); err != nil {
			_ = c.resetLocked()
			return PublishResult{}, err
		}
		if _, err := c.mqConn.Write(regPkt); err != nil {
			_ = c.resetLocked()
			return PublishResult{}, fmt.Errorf("dophi_pubsub: write MQ pubReg failed: %w", err)
		}
		if err := c.readMQPubRegAckLocked(); err != nil {
			_ = c.resetLocked()
			return PublishResult{}, err
		}
		c.mqRegSent[ack.TopicID] = true
	}

	replayTraceID := generateFreshTraceID(recordedTraceID)
	dwt := EncodeDataWithTrace(rawPayload, replayTraceID, 2, 1)
	seq := c.msgSeq[ack.TopicID]
	dataPkt := EncodeMQPubDataFrame(ack.TopicID, seq, dwt)

	if err := c.setMQDeadline(); err != nil {
		_ = c.resetLocked()
		return PublishResult{}, err
	}
	if _, err := c.mqConn.Write(dataPkt); err != nil {
		_ = c.resetLocked()
		return PublishResult{}, fmt.Errorf("dophi_pubsub: write MQ pubData failed: %w", err)
	}
	c.msgSeq[ack.TopicID] = seq + 1

	return PublishResult{
		Topic:         topic,
		TopicID:       ack.TopicID,
		MQAddr:        mqAddr,
		ReplayTraceID: replayTraceID,
	}, nil
}

func (c *Client) ensureControlConnected(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ensureControlConnectedLocked(ctx)
}

func (c *Client) ensureControlConnectedLocked(ctx context.Context) error {
	if c.ctrlConn != nil && c.connID != 0 {
		return nil
	}
	dialFn := c.cfg.ControlDialer
	if dialFn == nil {
		dialFn = DialBrokerControl
	}
	conn, err := dialFn(ctx, c.cfg.UID, c.cfg.NetnsPath)
	if err != nil {
		return err
	}
	c.ctrlConn = conn

	// STEP 2: DLNK REGISTER (0xFF00) with corrID=0; uiRst == 0 is success
	regFrame := EncodeDLNKRegisterFrame(0, uint32(os.Getpid()))
	if err := c.setCtrlDeadline(); err != nil {
		_ = c.resetLocked()
		return err
	}
	if _, err := c.ctrlConn.Write(regFrame); err != nil {
		_ = c.resetLocked()
		return fmt.Errorf("dophi_pubsub: write REGISTER failed: %w", err)
	}
	regAckBody, err := c.readDedupAckLocked(csgdlink.SubTypeRegisterAck, 0)
	if err != nil {
		_ = c.resetLocked()
		return err
	}
	if err := ValidateDLNKRegisterAck(regAckBody); err != nil {
		_ = c.resetLocked()
		return err
	}

	// STEP 3: PUBSUB CONNECT (0x0001) -> 0x8001 connID (uiRst == 1 is success)
	corrConn := atomic.AddUint32(&c.corrSeq, 1)
	connFrame := EncodePubsubConnectFrame(corrConn)
	if err := c.setCtrlDeadline(); err != nil {
		_ = c.resetLocked()
		return err
	}
	if _, err := c.ctrlConn.Write(connFrame); err != nil {
		_ = c.resetLocked()
		return fmt.Errorf("dophi_pubsub: write PUBSUB CONNECT failed: %w", err)
	}
	connAckBody, err := c.readDedupAckLocked(SubTypePubsubConnectAck, corrConn)
	if err != nil {
		_ = c.resetLocked()
		return err
	}
	connID, err := DecodePubsubConnectAck(connAckBody)
	if err != nil {
		_ = c.resetLocked()
		return err
	}
	c.connID = connID
	return nil
}

func (c *Client) registerTopicPub(topic string) (TopicPubAck, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.registerTopicPubLocked(topic)
}

func (c *Client) registerTopicPubLocked(topic string) (TopicPubAck, error) {
	corrPub := atomic.AddUint32(&c.corrSeq, 1)
	pubFrame := EncodeTopicPubFrame(corrPub, c.connID, c.cfg.InstanceName, topic, uint32(os.Getpid()))
	if err := c.setCtrlDeadline(); err != nil {
		return TopicPubAck{}, err
	}
	if _, err := c.ctrlConn.Write(pubFrame); err != nil {
		return TopicPubAck{}, fmt.Errorf("dophi_pubsub: write TOPIC_PUB failed: %w", err)
	}
	ackBody, err := c.readDedupAckLocked(SubTypeTopicPubAck, corrPub)
	if err != nil {
		return TopicPubAck{}, err
	}
	return DecodeTopicPubAck(ackBody, c.cfg.ExpectedUserID)
}

func (c *Client) readDedupAckLocked(wantSubType uint16, wantCorrID uint32) ([]byte, error) {
	dedupKey := (uint64(wantSubType) << 32) | uint64(wantCorrID)
	for {
		fr, body, err := csgdlink.ReadFrame(c.ctrlConn)
		if err != nil {
			return nil, fmt.Errorf("dophi_pubsub: read DLNK frame failed: %w", err)
		}
		if fr.Type == csgdlink.MsgTypeNotify {
			continue
		}
		if fr.SubType == wantSubType && (fr.CorrID == wantCorrID || fr.CorrID == 0) {
			if c.seenAcks[dedupKey] {
				continue
			}
			c.seenAcks[dedupKey] = true
			return body, nil
		}
	}
}

func (c *Client) readMQPubRegAckLocked() error {
	head := make([]byte, MQCommHeadLen)
	for {
		if _, err := io.ReadFull(c.mqConn, head); err != nil {
			return fmt.Errorf("dophi_pubsub: read MQ pubRegAck head failed: %w", err)
		}
		if binary.BigEndian.Uint32(head[0:4]) != MQMagic {
			return fmt.Errorf("dophi_pubsub: bad MQ magic 0x%x", binary.BigEndian.Uint32(head[0:4]))
		}
		msgType := binary.BigEndian.Uint32(head[4:8])
		msgLen := binary.BigEndian.Uint32(head[16:20])
		if msgLen > MQMaxFrameBodyLen {
			return fmt.Errorf("dophi_pubsub: MQ frame body too large %d", msgLen)
		}
		body := make([]byte, msgLen)
		if msgLen > 0 {
			if _, err := io.ReadFull(c.mqConn, body); err != nil {
				return fmt.Errorf("dophi_pubsub: read MQ pubRegAck body failed: %w", err)
			}
		}
		// Skip residual DATA_PUBLISH_ACK (type=10) frames on reused MQ connections.
		if msgType == MQMsgTypePubDataAck {
			continue
		}
		full := make([]byte, MQCommHeadLen+len(body))
		copy(full[:MQCommHeadLen], head)
		copy(full[MQCommHeadLen:], body)
		return DecodeMQPubRegAck(full)
	}
}

func (c *Client) ensureMQConnectedLocked(ctx context.Context, addr string) error {
	if c.mqConn != nil {
		return nil
	}
	dialFn := c.cfg.MQDialer
	if dialFn == nil {
		dialFn = func(dCtx context.Context, target string) (net.Conn, error) {
			d := net.Dialer{Timeout: c.cfg.Timeout}
			return d.DialContext(dCtx, "tcp", target)
		}
	}
	conn, err := dialFn(ctx, addr)
	if err != nil {
		return fmt.Errorf("dophi_pubsub: dial MQ %s failed: %w", addr, err)
	}
	c.mqConn = conn
	return nil
}

func (c *Client) setCtrlDeadline() error {
	if c.ctrlConn == nil || c.cfg.Timeout <= 0 {
		return nil
	}
	return c.ctrlConn.SetDeadline(time.Now().Add(c.cfg.Timeout))
}

func (c *Client) setMQDeadline() error {
	if c.mqConn == nil || c.cfg.Timeout <= 0 {
		return nil
	}
	return c.mqConn.SetDeadline(time.Now().Add(c.cfg.Timeout))
}

func (c *Client) resetLocked() error {
	if c.mqConn != nil {
		_ = c.mqConn.Close()
		c.mqConn = nil
	}
	if c.ctrlConn != nil {
		_ = c.ctrlConn.Close()
		c.ctrlConn = nil
	}
	c.connID = 0
	c.seenAcks = make(map[uint64]bool)
	c.pubTopics = make(map[string]TopicPubAck)
	c.mqRegSent = make(map[uint64]bool)
	c.msgSeq = make(map[uint64]uint64)
	return nil
}

func generateFreshTraceID(recordedTraceID uint64) uint64 {
	var b [8]byte
	for i := 0; i < 8; i++ {
		_, _ = rand.Read(b[:])
		v := binary.BigEndian.Uint64(b[:]) & 0x7FFFFFFFFFFFFFFF
		if v != 0 && v != recordedTraceID {
			return v
		}
	}
	if recordedTraceID == 1 {
		return 2
	}
	return recordedTraceID ^ 0x0F0F0F0F0F0F0F0F | 1
}
