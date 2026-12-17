package dophi_pubsub

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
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
	ExpectedUserID    int // >= 0 enables mqPort == 32500 + ExpectedUserID cross-check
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
	TopicID       uint32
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
	mqRegSent map[uint32]bool
}

// NewClient creates a pure Go pubsub Broker client.
func NewClient(cfg Config) *Client {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 3 * time.Second
	}
	if cfg.InstanceName == "" {
		cfg.InstanceName = fmt.Sprintf("cctr_inj_%d", os.Getpid())
	}
	if cfg.SkipPortBaseCheck {
		cfg.ExpectedUserID = -1
	} else if cfg.ExpectedUserID == 0 && cfg.UID >= 1000 {
		cfg.ExpectedUserID = int(cfg.UID - 1000)
	}
	return &Client{
		cfg:       cfg,
		seenAcks:  make(map[uint64]bool),
		pubTopics: make(map[string]TopicPubAck),
		mqRegSent: make(map[uint32]bool),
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
	c.mqRegSent = make(map[uint32]bool)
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

// SelfCheck executes non-invasive Steps 1..4 on an isolated topic (CCTR_SELFTEST_<pid>),
// verifying topicId and MQ address validity without publishing data or touching business topics.
func (c *Client) SelfCheck(ctx context.Context, uid uint32, netnsPath string) (string, error) {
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
		return "", err
	}
	topic := fmt.Sprintf("CCTR_SELFTEST_%d", os.Getpid())
	ack, err := tempCli.registerTopicPub(topic)
	if err != nil {
		return "", err
	}
	if ack.TopicID == 0 || ack.MQPort == 0 {
		return "", fmt.Errorf("dophi_pubsub: invalid self-check ack %+v", ack)
	}
	return fmt.Sprintf("broker_ns%d ready (topicId=0x%x, mq=%s:%d)", uid, ack.TopicID, ack.MQHost, ack.MQPort), nil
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
		ackBuf := make([]byte, 64)
		n, err := c.mqConn.Read(ackBuf)
		if err != nil {
			_ = c.resetLocked()
			return PublishResult{}, fmt.Errorf("dophi_pubsub: read MQ pubRegAck failed: %w", err)
		}
		if err := DecodeMQPubRegAck(ackBuf[:n]); err != nil {
			_ = c.resetLocked()
			return PublishResult{}, err
		}
		c.mqRegSent[ack.TopicID] = true
	}

	replayTraceID := generateFreshTraceID(recordedTraceID)
	dwt := EncodeDataWithTrace(rawPayload, replayTraceID, 2, 1)
	dataPkt := EncodeMQPubDataFrame(ack.TopicID, dwt)

	if err := c.setMQDeadline(); err != nil {
		_ = c.resetLocked()
		return PublishResult{}, err
	}
	if _, err := c.mqConn.Write(dataPkt); err != nil {
		_ = c.resetLocked()
		return PublishResult{}, fmt.Errorf("dophi_pubsub: write MQ pubData failed: %w", err)
	}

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

	// STEP 2: DLNK REGISTER (0xFF00), uiRst == 1 is success
	corrReg := atomic.AddUint32(&c.corrSeq, 1)
	regFrame := EncodeDLNKRegisterFrame(corrReg, uint32(os.Getpid()))
	if err := c.setCtrlDeadline(); err != nil {
		_ = c.resetLocked()
		return err
	}
	if _, err := c.ctrlConn.Write(regFrame); err != nil {
		_ = c.resetLocked()
		return fmt.Errorf("dophi_pubsub: write REGISTER failed: %w", err)
	}
	regAckBody, err := c.readDedupAckLocked(csgdlink.SubTypeRegisterAck, corrReg)
	if err != nil {
		_ = c.resetLocked()
		return err
	}
	if err := ValidateDLNKRegisterAck(regAckBody); err != nil {
		_ = c.resetLocked()
		return err
	}

	// STEP 3: PUBSUB CONNECT (0x0001) -> 0x8001 connID
	corrConn := atomic.AddUint32(&c.corrSeq, 1)
	connFrame := EncodePubsubConnectFrame(corrConn, uint32(os.Getpid()), c.cfg.InstanceName)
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
	for {
		fr, body, err := csgdlink.ReadFrame(c.ctrlConn)
		if err != nil {
			return nil, fmt.Errorf("dophi_pubsub: read DLNK frame failed: %w", err)
		}
		if fr.Type == csgdlink.MsgTypeNotify {
			continue
		}
		dedupKey := (uint64(fr.SubType) << 32) | uint64(fr.CorrID)
		if c.seenAcks[dedupKey] {
			continue
		}
		if fr.SubType == wantSubType && (fr.CorrID == 0 || fr.CorrID == wantCorrID) {
			c.seenAcks[dedupKey] = true
			return body, nil
		}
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
	c.mqRegSent = make(map[uint32]bool)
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
