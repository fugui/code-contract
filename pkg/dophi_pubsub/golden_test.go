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
	// AF_UNIX = 1 (LE)
	if sa[0] != 1 || sa[1] != 0 {
		t.Fatalf("unexpected family bytes: %x", sa[0:2])
	}
	// abstract socket: sun_path[0] == 0, followed by "broker_ns1006", rest zero-padded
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

func TestGolden_DLNKRegisterAndTopicPubFrames(t *testing.T) {
	regFrame := EncodeDLNKRegisterFrame(1, 77177)
	if len(regFrame) != 48 {
		t.Fatalf("DLNK REGISTER frame len = %d, want 48", len(regFrame))
	}
	hdr, err := csgdlink.DecodeHead(regFrame[:32])
	if err != nil {
		t.Fatalf("DecodeHead failed: %v", err)
	}
	if hdr.Magic != csgdlink.DlinkMagic || hdr.Type != csgdlink.MsgTypeRequest || hdr.HeadLen != 32 || hdr.Size != 16 || hdr.SubType != csgdlink.SubTypeRegister {
		t.Fatalf("unexpected DLNK REGISTER header: %+v", hdr)
	}

	// uiRst == 1 为成功，uiRst == 0 为失败
	ackOK := make([]byte, 8)
	binary.BigEndian.PutUint32(ackOK[0:4], 1)
	if err := ValidateDLNKRegisterAck(ackOK); err != nil {
		t.Fatalf("expected uiRst=1 to succeed, got %v", err)
	}
	ackFail := make([]byte, 8)
	binary.BigEndian.PutUint32(ackFail[0:4], 0)
	if err := ValidateDLNKRegisterAck(ackFail); err == nil {
		t.Fatalf("expected uiRst=0 to fail")
	}

	// TOPIC_PUB (0x0003): 156B 总长 (32B 头 + 124B 体: 16B 实例名 + 64B topic 名 + 44B 元数据)
	pubFrame := EncodeTopicPubFrame(2, 0x1234, "cctr_inj_77177", "MSC_PARA_EVENT", 77177)
	if len(pubFrame) != 156 {
		t.Fatalf("TOPIC_PUB frame len = %d, want 156", len(pubFrame))
	}
	pubHdr, err := csgdlink.DecodeHead(pubFrame[:32])
	if err != nil {
		t.Fatalf("DecodeHead pub failed: %v", err)
	}
	if pubHdr.SubType != SubTypeTopicPub || pubHdr.Size != 124 {
		t.Fatalf("unexpected TOPIC_PUB header: %+v", pubHdr)
	}
	if csgdlink.CString(pubFrame[32:48]) != "cctr_inj_77177" {
		t.Fatalf("instance name mismatch: %q", csgdlink.CString(pubFrame[32:48]))
	}
	if csgdlink.CString(pubFrame[48:112]) != "MSC_PARA_EVENT" {
		t.Fatalf("topic name mismatch: %q", csgdlink.CString(pubFrame[48:112]))
	}

	// 0x8003 ACK: offset 22 为 2B BE 端口, offset 24..28 为 IPv4, 交叉校验 32500 + userId
	ackBody := make([]byte, 32)
	binary.BigEndian.PutUint32(ackBody[0:4], 1)
	binary.BigEndian.PutUint32(ackBody[4:8], 0x000100E8)
	binary.BigEndian.PutUint16(ackBody[22:24], 32506)
	copy(ackBody[24:28], []byte{198, 51, 100, 20})

	parsedAck, err := DecodeTopicPubAck(ackBody, 6)
	if err != nil {
		t.Fatalf("DecodeTopicPubAck failed: %v", err)
	}
	if parsedAck.TopicID != 0x000100E8 || parsedAck.MQPort != 32506 || parsedAck.MQHost != "198.51.100.20" {
		t.Fatalf("unexpected parsed 0x8003 ack: %+v", parsedAck)
	}
	// userId 不匹配时必须报错
	if _, err := DecodeTopicPubAck(ackBody, 7); err == nil {
		t.Fatalf("expected userId port cross-check failure when port=32506 and userId=7")
	}
}

func TestGolden_MQFramesAndDataWithTraceAnd16BPayload(t *testing.T) {
	// 1. 16B SCActionResultAvailableMsg 编码与改写
	msg16 := EncodeSCActionResultAvailableMsg(0, 1000113, 0)
	if len(msg16) != 16 {
		t.Fatalf("SCActionResultAvailableMsg len = %d, want 16", len(msg16))
	}
	_, aid, _, err := DecodeSCActionResultAvailableMsg(msg16)
	if err != nil || aid != 1000113 {
		t.Fatalf("DecodeSCActionResultAvailableMsg got aid=%d err=%v", aid, err)
	}

	// 2. DataWithTrace 精确匹配 ADR-42 A.3 spike 字节: 0A 10 <16B> 10 34 18 02 20 01
	dwt := EncodeDataWithTrace(msg16, 0x34, 2, 1)
	if len(dwt) != 24 {
		t.Fatalf("DataWithTrace len = %d, want 24", len(dwt))
	}
	wantPrefix := "0a10" + hex.EncodeToString(msg16) + "103418022001"
	if hex.EncodeToString(dwt) != wantPrefix {
		t.Fatalf("DataWithTrace wire = %s, want %s", hex.EncodeToString(dwt), wantPrefix)
	}

	// 3. *MQ* msgType=0 (152B)
	pubReg := EncodeMQPubRegFrame(0x000100E8, "MSC_PARA_EVENT", "cctr_inj_77177")
	if len(pubReg) != MQPubRegFrameLen {
		t.Fatalf("*MQ* msgType=0 len = %d, want %d", len(pubReg), MQPubRegFrameLen)
	}
	if binary.BigEndian.Uint32(pubReg[0:4]) != MQMagic {
		t.Fatalf("bad MQ magic: 0x%x", binary.BigEndian.Uint32(pubReg[0:4]))
	}
	if binary.BigEndian.Uint32(pubReg[8:12]) != MQMsgTypePubReg {
		t.Fatalf("bad MQ msgType=0: %d", binary.BigEndian.Uint32(pubReg[8:12]))
	}

	// 4. *MQ* msgType=8 (96B for 24B DataWithTrace), CACHE 头严格对齐 uiMsgNum=0, ucPartitionNo=0, ucIsOneway=1, msgId=0xFFFFFFFF
	pubData := EncodeMQPubDataFrame(0x000100E8, dwt)
	if len(pubData) != 96 {
		t.Fatalf("*MQ* msgType=8 len = %d, want 96", len(pubData))
	}
	if binary.BigEndian.Uint32(pubData[0:4]) != MQMagic {
		t.Fatalf("bad MQ magic in pubData")
	}
	if binary.BigEndian.Uint32(pubData[8:12]) != MQMsgTypePubData {
		t.Fatalf("bad MQ msgType in pubData: %d", binary.BigEndian.Uint32(pubData[8:12]))
	}
	cacheHdr := ParseMQCacheHeader(pubData)
	if cacheHdr.MsgNum != 0 || cacheHdr.PartitionNo != 0 || cacheHdr.IsOneway != 1 {
		t.Fatalf("CACHE header MUST be uiMsgNum=0/ucPartitionNo=0/ucIsOneway=1, got %+v", cacheHdr)
	}
	if cacheHdr.TopicID != 0x000100E8 || cacheHdr.MsgID != MQOneWayMsgID {
		t.Fatalf("unexpected topicId/msgId: %+v", cacheHdr)
	}
	if !bytes.Equal(pubData[72:], dwt) {
		t.Fatalf("DataWithTrace payload mismatch in pubData frame")
	}

	// 5. RewriteActionID at offset 8
	rewritten, origID, newID, changed, err := RewriteActionID(msg16, 8, map[int32]int32{1000113: 2000999})
	if err != nil || !changed || origID != 1000113 || newID != 2000999 {
		t.Fatalf("RewriteActionID unexpected: orig=%d new=%d changed=%v err=%v", origID, newID, changed, err)
	}
	_, checkID, _, _ := DecodeSCActionResultAvailableMsg(rewritten)
	if checkID != 2000999 {
		t.Fatalf("rewritten actionId = %d, want 2000999", checkID)
	}
}
