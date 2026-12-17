package dophi_pubsub

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"

	"code-contract/pkg/csgdlink"
)

func TestGolden_110BSockaddrUnix_AbstractBrokerNS(t *testing.T) {
	sa := BuildAbstractSockaddrUnix(1006)
	if len(sa) != 110 {
		t.Fatalf("sockaddr_un len = %d, want 110", len(sa))
	}
	if sa[0] != 1 || sa[1] != 0 {
		t.Fatalf("unexpected family bytes: %x", sa[0:2])
	}
	if sa[2] != 0 {
		t.Fatalf("expected abstract leading NUL byte at offset 2")
	}
	wantName := "broker_ns1006"
	if string(sa[3:3+len(wantName)]) != wantName {
		t.Fatalf("socket name = %q, want %q", string(sa[3:3+len(wantName)]), wantName)
	}
	for i := 3 + len(wantName); i < len(sa); i++ {
		if sa[i] != 0 {
			t.Fatalf("expected zero padding at offset %d, got 0x%02x", i, sa[i])
		}
	}
}

func TestGolden_Wiretap_DLNKRegisterConnectAndTopicPub(t *testing.T) {
	// 1. REGISTER 0xFF00 (pid=74115=0x12183) pinned to wiretap sample:
	//    444C4E4B 0000 0020 0010 FF00 00000000 02030000 00000000 <ts>
	//    body: FFFFFFFF 83210100 00012183 00000000
	regFrame := EncodeDLNKRegisterFrame(0, 74115)
	if len(regFrame) != 48 {
		t.Fatalf("DLNK REGISTER frame len = %d, want 48", len(regFrame))
	}
	hdr, err := csgdlink.DecodeHead(regFrame[:32])
	if err != nil {
		t.Fatalf("DecodeHead failed: %v", err)
	}
	if hdr.Magic != csgdlink.DlinkMagic || hdr.Type != csgdlink.MsgTypeRequest ||
		hdr.HeadLen != 32 || hdr.Size != 16 || hdr.SubType != csgdlink.SubTypeRegister ||
		hdr.CorrID != 0 || hdr.LinkID != PubsubLinkID {
		t.Fatalf("unexpected DLNK REGISTER header: %+v", hdr)
	}
	wantRegBody := "ffffffff832101000001218300000000"
	if got := hex.EncodeToString(regFrame[32:]); got != wantRegBody {
		t.Fatalf("DLNK REGISTER body = %s, want %s", got, wantRegBody)
	}

	// 0xFF01 REGISTER_ACK: wiretap body 0000000000000157 -> uiRst == 0 is success, uiRst == 1 MUST fail.
	regAckOK, _ := hex.DecodeString("0000000000000157")
	if err := ValidateDLNKRegisterAck(regAckOK); err != nil {
		t.Fatalf("expected 0xFF01 uiRst=0 to succeed, got %v", err)
	}
	regAckFail, _ := hex.DecodeString("0000000100000157")
	if err := ValidateDLNKRegisterAck(regAckFail); err == nil {
		t.Fatalf("expected 0xFF01 uiRst=1 to fail")
	}

	// 2. PUBSUB CONNECT 0x0001: 40B = 32B DLNK head + 8B all-zero PUBSUB_CONNECT_BROKER_MSG_S
	connFrame := EncodePubsubConnectFrame(1)
	if len(connFrame) != 40 {
		t.Fatalf("PUBSUB CONNECT len = %d, want 40", len(connFrame))
	}
	connHdr, err := csgdlink.DecodeHead(connFrame[:32])
	if err != nil {
		t.Fatalf("DecodeHead connect failed: %v", err)
	}
	if connHdr.SubType != SubTypePubsubConnect || connHdr.Size != 8 || connHdr.LinkID != PubsubLinkID {
		t.Fatalf("unexpected CONNECT header: %+v", connHdr)
	}
	if !bytes.Equal(connFrame[32:], make([]byte, 8)) {
		t.Fatalf("CONNECT body must be 8 zero bytes, got %x", connFrame[32:])
	}
	// 0x8001 ack: uiRst=1, connID=0x53; uiRst=0 MUST fail.
	connAckOK, _ := hex.DecodeString("0000000100000053" + "0000000000000000000000000000000000000000000000000000000000000000")
	gotConnID, err := DecodePubsubConnectAck(connAckOK)
	if err != nil || gotConnID != 0x53 {
		t.Fatalf("DecodePubsubConnectAck = (%d, %v), want (0x53, nil)", gotConnID, err)
	}
	connAckFail, _ := hex.DecodeString("0000000000000053")
	if _, err := DecodePubsubConnectAck(connAckFail); err == nil {
		t.Fatalf("expected 0x8001 uiRst=0 to fail")
	}

	// 3. TOPIC_PUB 0x0003: 156B = 32B DLNK head + 124B PUBSUB_TOPIC_PUB_MSG_S (pack(1))
	pubFrame := EncodeTopicPubFrame(2, 0x53, "cctr_probe_pub", "CCTR_PROBE_T2", 74115)
	if len(pubFrame) != 156 {
		t.Fatalf("TOPIC_PUB frame len = %d, want 156", len(pubFrame))
	}
	pubHdr, err := csgdlink.DecodeHead(pubFrame[:32])
	if err != nil {
		t.Fatalf("DecodeHead pub failed: %v", err)
	}
	if pubHdr.SubType != SubTypeTopicPub || pubHdr.Size != 124 || pubHdr.LinkID != PubsubLinkID {
		t.Fatalf("unexpected TOPIC_PUB header: %+v", pubHdr)
	}
	wantBody := make([]byte, 124)
	binary.BigEndian.PutUint32(wantBody[0:4], 0x53)
	binary.BigEndian.PutUint32(wantBody[4:8], 74115)
	copy(wantBody[8:40], "cctr_probe_pub")
	copy(wantBody[40:104], "CCTR_PROBE_T2")
	binary.BigEndian.PutUint32(wantBody[104:108], 3) // uiProtoType=3 (MQ)
	wantBody[116] = 1                                // ucIsOverUcm=1
	if !bytes.Equal(pubFrame[32:], wantBody) {
		t.Fatalf("TOPIC_PUB body mismatch:\n got: %x\nwant: %x", pubFrame[32:], wantBody)
	}

	// 4. 0x8003 ACK: uiRst=1@0, uiBrokerID@4, ullTopicID(u64)@8=0x100E8, mqPort@22=32506, mqIP@24..28
	ackBody := make([]byte, 32)
	binary.BigEndian.PutUint32(ackBody[0:4], 1)
	binary.BigEndian.PutUint32(ackBody[4:8], 0x00000009) // uiBrokerID (NOT topicId!)
	binary.BigEndian.PutUint64(ackBody[8:16], 0x00000000000100E8)
	binary.BigEndian.PutUint16(ackBody[22:24], 32506)
	copy(ackBody[24:28], []byte{198, 51, 100, 20})

	parsedAck, err := DecodeTopicPubAck(ackBody, 6)
	if err != nil {
		t.Fatalf("DecodeTopicPubAck failed: %v", err)
	}
	if parsedAck.BrokerID != 9 || parsedAck.TopicID != 0x000100E8 || parsedAck.MQPort != 32506 || parsedAck.MQHost != "198.51.100.20" {
		t.Fatalf("unexpected parsed 0x8003 ack: %+v", parsedAck)
	}
	// userId mismatch must fail
	if _, err := DecodeTopicPubAck(ackBody, 7); err == nil {
		t.Fatalf("expected userId port cross-check failure when port=32506 and userId=7")
	}
	// uiRst=0 must fail
	ackFail := append([]byte(nil), ackBody...)
	binary.BigEndian.PutUint32(ackFail[0:4], 0)
	if _, err := DecodeTopicPubAck(ackFail, 6); err == nil {
		t.Fatalf("expected 0x8003 uiRst=0 to fail")
	}
}

func TestGolden_Wiretap_MQCtrlPublish_And_DataPublish96B(t *testing.T) {
	// 1. 16B SCActionResultAvailableMsg + 24B DataWithTrace wiretap bytes:
	//    0a10 303132333435363738393a3b3c3d3e3f 1034 1802 2001
	raw16 := []byte("0123456789:;<=>?")
	dwt := EncodeDataWithTrace(raw16, 0x34, 2, 1)
	wantDWTHex := "0a10303132333435363738393a3b3c3d3e3f103418022001"
	if got := hex.EncodeToString(dwt); got != wantDWTHex {
		t.Fatalf("DataWithTrace wire = %s, want %s", got, wantDWTHex)
	}

	// 2. *MQ* CTRL_PUBLISH (msgType=0, 152B = 32B COMM + 120B PUBSUB_PUB_TOPIC_MSG_S)
	pubReg := EncodeMQPubRegFrame(0x00000000000100E8, "CCTR_PROBE_T2", "cctr_probe_pub")
	if len(pubReg) != 152 {
		t.Fatalf("*MQ* CTRL_PUBLISH len = %d, want 152", len(pubReg))
	}
	wantCtrlCommHex := "2a4d512a00000000000000000000000100000078000000780000000000000000"
	if got := hex.EncodeToString(pubReg[:32]); got != wantCtrlCommHex {
		t.Fatalf("MQ CTRL_PUBLISH COMM = %s, want %s", got, wantCtrlCommHex)
	}
	wantRegBody := make([]byte, 120)
	copy(wantRegBody[0:32], "cctr_probe_pub")
	copy(wantRegBody[32:96], "CCTR_PROBE_T2")
	binary.BigEndian.PutUint64(wantRegBody[96:104], 0x00000000000100E8)
	wantRegBody[109] = 1 // ucPartitionNum = 1
	if !bytes.Equal(pubReg[32:], wantRegBody) {
		t.Fatalf("MQ CTRL_PUBLISH body mismatch:\n got: %x\nwant: %x", pubReg[32:], wantRegBody)
	}

	// 3. *MQ* CTRL_PUBLISH_ACK (48B = 32B COMM + 16B PUBSUB_PUB_TOPIC_ACK_MSG_S)
	ackPkt := EncodeMQFrame(MQMsgTypePubRegAck, 1, 16, func() []byte {
		b := make([]byte, 16)
		binary.BigEndian.PutUint64(b[0:8], 0x000100E8)
		binary.BigEndian.PutUint32(b[8:12], 0) // uiAckResult = 0
		return b
	}())
	if err := DecodeMQPubRegAck(ackPkt); err != nil {
		t.Fatalf("DecodeMQPubRegAck failed on valid 48B ack: %v", err)
	}
	badAck := append([]byte(nil), ackPkt...)
	binary.BigEndian.PutUint32(badAck[40:44], 1)
	if err := DecodeMQPubRegAck(badAck); err == nil {
		t.Fatalf("expected non-zero uiAckResult to fail")
	}

	// 4. *MQ* DATA_PUBLISH (96B = 32B COMM + 40B CACHE + 24B DataWithTrace) pinned byte-for-byte to wiretap
	pubData := EncodeMQPubDataFrame(0x00000000000100E8, 0, dwt)
	wantDataHex := "" +
		"2a4d512a00000008000000000000000000000040000000280000000000000000" +
		"00000000000100e8000000000000000000000018ffffffff00000000000000010000000000000000" +
		"0a10303132333435363738393a3b3c3d3e3f103418022001"
	if got := hex.EncodeToString(pubData); got != wantDataHex {
		t.Fatalf("DATA_PUBLISH 96B wire mismatch:\n got: %s\nwant: %s", got, wantDataHex)
	}
	cacheHdr := ParseMQCacheHeader(pubData)
	if cacheHdr.TopicID != 0x000100E8 || cacheHdr.MsgSeq != 0 || cacheHdr.MsgLen != 24 ||
		cacheHdr.MsgID != MQOneWayMsgID || cacheHdr.MsgNum != 0 || cacheHdr.PartitionNo != 0 || cacheHdr.IsOneway != 1 {
		t.Fatalf("unexpected ParseMQCacheHeader: %+v", cacheHdr)
	}

	// 5. SCActionResultAvailableMsg encode/decode/rewrite at offset 8
	msg16 := EncodeSCActionResultAvailableMsg(0, 1000113, 0)
	_, aid, _, err := DecodeSCActionResultAvailableMsg(msg16)
	if err != nil || aid != 1000113 {
		t.Fatalf("DecodeSCActionResultAvailableMsg got aid=%d err=%v", aid, err)
	}
	rewritten, origID, newID, changed, err := RewriteActionID(msg16, 8, map[int32]int32{1000113: 2000999})
	if err != nil || !changed || origID != 1000113 || newID != 2000999 {
		t.Fatalf("RewriteActionID unexpected: orig=%d new=%d changed=%v err=%v", origID, newID, changed, err)
	}
	_, checkID, _, _ := DecodeSCActionResultAvailableMsg(rewritten)
	if checkID != 2000999 {
		t.Fatalf("rewritten actionId = %d, want 2000999", checkID)
	}
}
