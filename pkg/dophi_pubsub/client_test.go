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
		switch fr.SubType {
		case csgdlink.SubTypeRegister:
			ack := make([]byte, 8)
			binary.BigEndian.PutUint32(ack[0:4], 1) // uiRst=1 成功
			binary.BigEndian.PutUint32(ack[4:8], 0x11223344)
			ackHdr := csgdlink.Frame{
				Type:    csgdlink.MsgTypeReply,
				SubType: csgdlink.SubTypeRegisterAck,
				CorrID:  fr.CorrID,
				LinkID:  fr.LinkID,
			}
			// 模拟 Broker 双发 ACK
			_ = csgdlink.WriteFrame(conn, ackHdr, ack)
			_ = csgdlink.WriteFrame(conn, ackHdr, ack)
		case SubTypePubsubConnect:
			ack := make([]byte, 16)
			binary.BigEndian.PutUint32(ack[0:4], 1)
			binary.BigEndian.PutUint32(ack[4:8], 0x55667788)
			ackHdr := csgdlink.Frame{
				Type:    csgdlink.MsgTypeReply,
				SubType: SubTypePubsubConnectAck,
				CorrID:  fr.CorrID,
				LinkID:  fr.LinkID,
			}
			_ = csgdlink.WriteFrame(conn, ackHdr, ack)
			_ = csgdlink.WriteFrame(conn, ackHdr, ack)
		case SubTypeTopicPub:
			if len(body) >= 80 && csgdlink.CString(body[16:80]) != mb.expectedTopic {
				mb.t.Errorf("unexpected topic in TOPIC_PUB: %q", csgdlink.CString(body[16:80]))
			}
			ack := make([]byte, 32)
			binary.BigEndian.PutUint32(ack[0:4], 1)
			binary.BigEndian.PutUint32(ack[4:8], 0x000100E8)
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
			buf := make([]byte, 4096)
			for {
				n, err := c.Read(buf)
				if err != nil {
					if err != io.EOF {
						return
					}
					return
				}
				pkt := make([]byte, n)
				copy(pkt, buf[:n])
				if len(pkt) < 12 || binary.BigEndian.Uint32(pkt[0:4]) != MQMagic {
					continue
				}
				msgType := binary.BigEndian.Uint32(pkt[8:12])
				if msgType == MQMsgTypePubReg {
					mb.mu.Lock()
					mb.receivedPubRegs++
					mb.mu.Unlock()
					ack := make([]byte, 20)
					binary.BigEndian.PutUint32(ack[0:4], MQMagic)
					binary.BigEndian.PutUint32(ack[4:8], 20)
					binary.BigEndian.PutUint32(ack[8:12], MQMsgTypePubRegAck)
					binary.BigEndian.PutUint32(ack[12:16], 0) // ackResult = 0
					_, _ = c.Write(ack)
				} else if msgType == MQMsgTypePubData {
					mb.mu.Lock()
					mb.receivedMQData = append(mb.receivedMQData, pkt)
					mb.mu.Unlock()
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

	// 验证数据面收到 96B *MQ* msgType=8 且包含新 trace_id
	time.Sleep(30 * time.Millisecond)
	mb.mu.Lock()
	pubRegs := mb.receivedPubRegs
	dataCount := len(mb.receivedMQData)
	var pkt []byte
	if dataCount > 0 {
		pkt = mb.receivedMQData[0]
	}
	mb.mu.Unlock()

	if pubRegs != 1 || dataCount != 1 {
		t.Fatalf("expected 1 pubReg and 1 pubData, got reg=%d data=%d", pubRegs, dataCount)
	}
	decoded, err := DecodeDataWithTrace(pkt[72:])
	if err != nil {
		t.Fatalf("DecodeDataWithTrace failed: %v", err)
	}
	if decoded.TraceID != res.ReplayTraceID {
		t.Fatalf("wire traceId = %d, want %d", decoded.TraceID, res.ReplayTraceID)
	}

	// 幂等关闭触发 Broker 断连自愈清理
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

	cli := NewClient(Config{
		UID:               1006,
		Timeout:           2 * time.Second,
		SkipPortBaseCheck: true,
		ControlDialer: func(ctx context.Context, uid uint32, netnsPath string) (net.Conn, error) {
			c1, c2 := net.Pipe()
			go func() {
				// 允许任意 CCTR_SELFTEST_* 隔离 topic
				mb.mu.Lock()
				mb.expectedTopic = ""
				mb.mu.Unlock()
				defer c2.Close()
				for {
					fr, _, err := csgdlink.ReadFrame(c2)
					if err != nil {
						return
					}
					switch fr.SubType {
					case csgdlink.SubTypeRegister:
						ack := make([]byte, 8)
						binary.BigEndian.PutUint32(ack[0:4], 1)
						_ = csgdlink.WriteFrame(c2, csgdlink.Frame{Type: csgdlink.MsgTypeReply, SubType: csgdlink.SubTypeRegisterAck, CorrID: fr.CorrID}, ack)
					case SubTypePubsubConnect:
						ack := make([]byte, 16)
						binary.BigEndian.PutUint32(ack[0:4], 1)
						binary.BigEndian.PutUint32(ack[4:8], 1)
						_ = csgdlink.WriteFrame(c2, csgdlink.Frame{Type: csgdlink.MsgTypeReply, SubType: SubTypePubsubConnectAck, CorrID: fr.CorrID}, ack)
					case SubTypeTopicPub:
						ack := make([]byte, 32)
						binary.BigEndian.PutUint32(ack[0:4], 1)
						binary.BigEndian.PutUint32(ack[4:8], 0x99)
						binary.BigEndian.PutUint16(ack[22:24], mb.mqPort())
						copy(ack[24:28], []byte{127, 0, 0, 1})
						_ = csgdlink.WriteFrame(c2, csgdlink.Frame{Type: csgdlink.MsgTypeReply, SubType: SubTypeTopicPubAck, CorrID: fr.CorrID}, ack)
					}
				}
			}()
			return c1, nil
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
