package dophi_pubsub

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"code-contract/pkg/csgdlink"
)

type mockBrokerServer struct {
	t               *testing.T
	mqListener      net.Listener
	userID          uint32
	expectedTopic   string
	receivedMQData  [][]byte
	receivedPubRegs int
	nextTopicID     uint64
	dlinkClosed     atomic.Bool
	mqClosed        atomic.Bool
	mu              sync.Mutex
}

func startMockBroker(t *testing.T, userID uint32, topic string) *mockBrokerServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock MQ failed: %v", err)
	}
	mb := &mockBrokerServer{
		t:             t,
		mqListener:    ln,
		userID:        userID,
		expectedTopic: topic,
	}
	go mb.serveMQ()
	return mb
}

func (mb *mockBrokerServer) close() {
	_ = mb.mqListener.Close()
}

func (mb *mockBrokerServer) mqPort() uint16 {
	return uint16(mb.mqListener.Addr().(*net.TCPAddr).Port)
}

func (mb *mockBrokerServer) serveControl(conn net.Conn) {
	defer func() {
		mb.dlinkClosed.Store(true)
		_ = conn.Close()
	}()
	for {
		fr, body, err := csgdlink.ReadFrame(conn)
		if err != nil {
			return
		}
		if fr.LinkID != PubsubLinkID {
			mb.t.Errorf("DLNK LinkID = 0x%08x, want 0x%08x", fr.LinkID, PubsubLinkID)
		}
		switch fr.SubType {
		case csgdlink.SubTypeRegister:
			if len(body) != 16 || binary.BigEndian.Uint32(body[0:4]) != 0xFFFFFFFF {
				mb.t.Errorf("unexpected REGISTER body len=%d", len(body))
			}
			ack := make([]byte, 8)
			binary.BigEndian.PutUint32(ack[0:4], DLNKRegisterResultOK) // 0xFF01 uiRst=0=success
			binary.BigEndian.PutUint32(ack[4:8], 0x157)
			ackHdr := csgdlink.Frame{
				Type:    csgdlink.MsgTypeReply,
				SubType: csgdlink.SubTypeRegisterAck,
				CorrID:  fr.CorrID,
				LinkID:  fr.LinkID,
			}
			// Simulate Broker sending every ack twice
			_ = csgdlink.WriteFrame(conn, ackHdr, ack)
			_ = csgdlink.WriteFrame(conn, ackHdr, ack)
		case SubTypePubsubConnect:
			if len(body) != 8 {
				mb.t.Errorf("unexpected CONNECT body len=%d, want 8", len(body))
			}
			ack := make([]byte, 40)
			binary.BigEndian.PutUint32(ack[0:4], PubsubResultOK) // 0x8001 uiRst=1=success
			binary.BigEndian.PutUint32(ack[4:8], 0x53)
			ackHdr := csgdlink.Frame{
				Type:    csgdlink.MsgTypeReply,
				SubType: SubTypePubsubConnectAck,
				CorrID:  fr.CorrID,
				LinkID:  fr.LinkID,
			}
			_ = csgdlink.WriteFrame(conn, ackHdr, ack)
			_ = csgdlink.WriteFrame(conn, ackHdr, ack)
		case SubTypeTopicPub:
			if len(body) != 124 {
				mb.t.Errorf("unexpected TOPIC_PUB body len=%d, want 124", len(body))
			} else {
				mb.mu.Lock()
				wantTopic := mb.expectedTopic
				mb.mu.Unlock()
				if wantTopic != "" && csgdlink.CString(body[40:104]) != wantTopic {
					mb.t.Errorf("unexpected topic in TOPIC_PUB: %q, want %q", csgdlink.CString(body[40:104]), wantTopic)
				}
				if binary.BigEndian.Uint32(body[104:108]) != 3 || body[116] != 1 {
					mb.t.Errorf("TOPIC_PUB missing uiProtoType=3 or ucIsOverUcm=1")
				}
			}
			ack := make([]byte, 32)
			binary.BigEndian.PutUint32(ack[0:4], PubsubResultOK) // uiRst=1=success
			binary.BigEndian.PutUint32(ack[4:8], 9)              // uiBrokerID
			mb.mu.Lock()
			tid := uint64(0x000100E8) + mb.nextTopicID
			mb.nextTopicID++
			mb.mu.Unlock()
			binary.BigEndian.PutUint64(ack[8:16], tid)
			binary.BigEndian.PutUint16(ack[22:24], mb.mqPort())
			copy(ack[24:28], []byte{127, 0, 0, 1})
			ackHdr := csgdlink.Frame{
				Type:    csgdlink.MsgTypeReply,
				SubType: SubTypeTopicPubAck,
				CorrID:  fr.CorrID,
				LinkID:  fr.LinkID,
			}
			_ = csgdlink.WriteFrame(conn, ackHdr, ack)
			_ = csgdlink.WriteFrame(conn, ackHdr, ack)
		}
	}
}

func (mb *mockBrokerServer) serveMQ() {
	for {
		conn, err := mb.mqListener.Accept()
		if err != nil {
			return
		}
		go func(c net.Conn) {
			defer func() {
				mb.mqClosed.Store(true)
				_ = c.Close()
			}()
			head := make([]byte, MQCommHeadLen)
			for {
				if _, err := io.ReadFull(c, head); err != nil {
					return
				}
				if binary.BigEndian.Uint32(head[0:4]) != MQMagic {
					return
				}
				msgType := binary.BigEndian.Uint32(head[4:8])
				bodyLen := binary.BigEndian.Uint32(head[16:20])
				body := make([]byte, bodyLen)
				if bodyLen > 0 {
					if _, err := io.ReadFull(c, body); err != nil {
						return
					}
				}
				full := append(append([]byte(nil), head...), body...)
				if msgType == MQMsgTypePubReg {
					mb.mu.Lock()
					mb.receivedPubRegs++
					mb.mu.Unlock()
					ackBody := make([]byte, MQPubRegAckBodyLen)
					binary.BigEndian.PutUint64(ackBody[0:8], 0x000100E8)
					binary.BigEndian.PutUint32(ackBody[8:12], 0) // uiAckResult = 0
					_, _ = c.Write(EncodeMQFrame(MQMsgTypePubRegAck, 1, MQPubRegAckBodyLen, ackBody))
				} else if msgType == MQMsgTypePubData {
					mb.mu.Lock()
					mb.receivedMQData = append(mb.receivedMQData, full)
					mb.mu.Unlock()
					// Echo DATA_PUBLISH_ACK (type=10, 68B body) like real Broker
					_, _ = c.Write(EncodeMQFrame(MQMsgTypePubDataAck, 0, MQCacheHeadLen, make([]byte, 68)))
				}
			}
		}(conn)
	}
}

func TestClient_SevenStepPublish_FreshTraceID_AndDedup(t *testing.T) {
	mb := startMockBroker(t, 6, "MSC_PARA_EVENT")
	defer mb.close()

	ctrlLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock control failed: %v", err)
	}
	defer ctrlLn.Close()
	go func() {
		conn, aErr := ctrlLn.Accept()
		if aErr != nil {
			return
		}
		mb.serveControl(conn)
	}()

	cli := NewClient(Config{
		UID:               1006,
		InstanceName:      "cctr_test",
		Timeout:           2 * time.Second,
		SkipPortBaseCheck: true,
		ControlDialer: func(ctx context.Context, uid uint32, netnsPath string) (net.Conn, error) {
			return net.DialTimeout("tcp", ctrlLn.Addr().String(), 2*time.Second)
		},
	})

	msg16 := EncodeSCActionResultAvailableMsg(0, 1000113, 0)
	recordedTraceID := uint64(0x34)
	res, err := cli.PublishOneWay(context.Background(), "MSC_PARA_EVENT", msg16, recordedTraceID)
	if err != nil {
		t.Fatalf("PublishOneWay failed: %v", err)
	}
	if res.ReplayTraceID == 0 || res.ReplayTraceID == recordedTraceID {
		t.Fatalf("expected fresh non-zero replay_trace_id != recordedTraceID (%d), got %d", recordedTraceID, res.ReplayTraceID)
	}
	if res.TopicID != 0x000100E8 {
		t.Fatalf("TopicID = 0x%x, want 0x000100E8", res.TopicID)
	}

	// Publish a second message on same topic -> increments ullMsgSeq to 1
	if _, err := cli.PublishOneWay(context.Background(), "MSC_PARA_EVENT", msg16, recordedTraceID); err != nil {
		t.Fatalf("second PublishOneWay failed: %v", err)
	}

	// Publish to a second topic on the SAME reused MQ connection -> must skip residual type=10 DATA_PUBLISH_ACK frames before reading CTRL_PUBLISH_ACK (type=1)
	mb.mu.Lock()
	mb.expectedTopic = "ESC_PARA_EVENT"
	mb.mu.Unlock()
	if _, err := cli.PublishOneWay(context.Background(), "ESC_PARA_EVENT", msg16, recordedTraceID); err != nil {
		t.Fatalf("third PublishOneWay (second topic after type=10 acks) failed: %v", err)
	}

	// Verify 2 pubReg + 3 pubData with fresh trace_id and monotonic ullMsgSeq (0, 1)
	time.Sleep(30 * time.Millisecond)
	mb.mu.Lock()
	pubRegs := mb.receivedPubRegs
	dataCount := len(mb.receivedMQData)
	var pkt0, pkt1 []byte
	if dataCount >= 2 {
		pkt0 = mb.receivedMQData[0]
		pkt1 = mb.receivedMQData[1]
	}
	mb.mu.Unlock()

	if pubRegs != 2 || dataCount != 3 {
		t.Fatalf("expected 2 pubReg and 3 pubData, got reg=%d data=%d", pubRegs, dataCount)
	}
	if hdr0 := ParseMQCacheHeader(pkt0); hdr0.MsgSeq != 0 || hdr0.TopicID != 0x000100E8 || hdr0.IsOneway != 1 {
		t.Fatalf("unexpected first CACHE header: %+v", hdr0)
	}
	if hdr1 := ParseMQCacheHeader(pkt1); hdr1.MsgSeq != 1 {
		t.Fatalf("expected second MsgSeq=1, got %d", hdr1.MsgSeq)
	}
	decoded, err := DecodeDataWithTrace(pkt0[MQDataHeaderLen:])
	if err != nil {
		t.Fatalf("DecodeDataWithTrace failed: %v", err)
	}
	if decoded.TraceID != res.ReplayTraceID {
		t.Fatalf("wire traceId = %d, want %d", decoded.TraceID, res.ReplayTraceID)
	}

	// Idempotent close
	if err := cli.Close(); err != nil {
		t.Fatalf("first Close failed: %v", err)
	}
	if err := cli.Close(); err != nil {
		t.Fatalf("second Close must be idempotent: %v", err)
	}
}

func TestClient_SelfCheck_ZeroDataPublished(t *testing.T) {
	mb := startMockBroker(t, 6, "")
	defer mb.close()

	ctrlLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock control failed: %v", err)
	}
	defer ctrlLn.Close()
	go func() {
		conn, aErr := ctrlLn.Accept()
		if aErr != nil {
			return
		}
		mb.serveControl(conn)
	}()

	cli := NewClient(Config{
		UID:               1006,
		Timeout:           2 * time.Second,
		SkipPortBaseCheck: true,
		ControlDialer: func(ctx context.Context, uid uint32, netnsPath string) (net.Conn, error) {
			return net.DialTimeout("tcp", ctrlLn.Addr().String(), 2*time.Second)
		},
	})

	detail, err := cli.SelfCheck(context.Background(), 1006, "")
	if err != nil {
		t.Fatalf("SelfCheck failed: %v", err)
	}
	if detail == "" {
		t.Fatalf("expected non-empty SelfCheck detail")
	}
	mb.mu.Lock()
	defer mb.mu.Unlock()
	if mb.receivedPubRegs != 0 || len(mb.receivedMQData) != 0 {
		t.Fatalf("SelfCheck must NEVER publish data or touch MQ, got reg=%d data=%d", mb.receivedPubRegs, len(mb.receivedMQData))
	}
}

func TestClient_DefaultDisablesPortBaseCheck_AndExplicitEnables(t *testing.T) {
	mb := startMockBroker(t, 1, "")
	defer mb.close()

	ctrlLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock control failed: %v", err)
	}
	defer ctrlLn.Close()
	go func() {
		for {
			conn, aErr := ctrlLn.Accept()
			if aErr != nil {
				return
			}
			go mb.serveControl(conn)
		}
	}()

	dialer := func(ctx context.Context, uid uint32, netnsPath string) (net.Conn, error) {
		return net.DialTimeout("tcp", ctrlLn.Addr().String(), 2*time.Second)
	}

	// 默认不传 SkipPortBaseCheck / ExpectedUserID 时，即使动态端口 != 32501 也应放行并返回真实端口
	cliDefault := NewClient(Config{
		UID:           1001,
		InstanceName:  "cctr_test",
		Timeout:       2 * time.Second,
		ControlDialer: dialer,
	})
	defer cliDefault.Close()

	ack, detail, err := cliDefault.ProbeEndpoint(context.Background(), 1001, "")
	if err != nil {
		t.Fatalf("ProbeEndpoint with default config failed: %v", err)
	}
	if ack.MQPort != mb.mqPort() || detail == "" {
		t.Fatalf("ProbeEndpoint ack.MQPort = %d, want %d (detail=%q)", ack.MQPort, mb.mqPort(), detail)
	}
	mb.mu.Lock()
	mb.expectedTopic = "MSC_PARA_EVENT"
	mb.mu.Unlock()
	res, err := cliDefault.PublishOneWay(context.Background(), "MSC_PARA_EVENT", EncodeSCActionResultAvailableMsg(0, 1, 0), 10)
	if err != nil {
		t.Fatalf("PublishOneWay with default config failed: %v", err)
	}
	if res.MQAddr == "" {
		t.Fatalf("expected non-empty MQAddr")
	}

	// 显式传入正整数 ExpectedUserID 时，启用交叉校验，端口不匹配 (mb.mqPort() != 32501) 必须报错
	mb.mu.Lock()
	mb.expectedTopic = ""
	mb.mu.Unlock()
	cliStrict := NewClient(Config{
		UID:            1001,
		ExpectedUserID: 1,
		Timeout:        2 * time.Second,
		ControlDialer:  dialer,
	})
	defer cliStrict.Close()
	if _, _, err := cliStrict.ProbeEndpoint(context.Background(), 1001, ""); err == nil {
		t.Fatalf("expected explicit ExpectedUserID=1 to fail port cross-check when mqPort=%d", mb.mqPort())
	}
}
