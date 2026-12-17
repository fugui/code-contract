// Package dophi_pubsub implements the pure Go stdlib DophiServer pubsub
// control-plane (DLNK @broker_ns<uid>) and data-plane (*MQ*) event publisher
// per ADR-42 D2 and docs/07-references/04-dophi-pubsub-protocol-reference.md.
// Topic removal frames are strictly prohibited by design.
package dophi_pubsub

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"time"

	"code-contract/pkg/csgdlink"
)

// Control-plane DLNK constants for DophiServer pubsub Broker (ADR-42 & wiretap baseline).
const (
	// PubsubLinkID is observed on DophiServer pubsub Broker (distinct from CSG 0x020A0000).
	PubsubLinkID uint32 = 0x02030000

	// DLNKRegisterResultOK: 0xFF01 REGISTER_ACK uses uiRst == 0 for success.
	DLNKRegisterResultOK uint32 = 0
	// PubsubResultOK: 0x8001/0x8003 pubsub Broker acks use uiRst == 1 for success.
	PubsubResultOK uint32 = 1

	// Pubsub control-plane request/reply subtypes (pubsub_base.ph).
	SubTypePubsubConnect    uint16 = 0x0001
	SubTypePubsubConnectAck uint16 = 0x8001
	SubTypeTopicPub         uint16 = 0x0003
	SubTypeTopicPubAck      uint16 = 0x8003

	RegisterBodyLen     = 16  // 32B DLNK head + 16B body = 48B total frame
	ConnectBodyLen      = 8   // PUBSUB_CONNECT_BROKER_MSG_S: ullResv=0 (8B)
	InstNameLen         = 32  // PUBSUB_PUBLISHER_NAME_MAX_LEN = 32 (pubsub_base.ph:153)
	TopicNameLen        = 64  // pubsub topic name field length
	TopicPubBodyLen     = 124 // PUBSUB_TOPIC_PUB_MSG_S (pack(1)): 32B DLNK head + 124B body = 156B
	TopicPubProtoTypeMQ = uint32(3)
	TopicPubIsOverUcm   = uint8(1)

	TopicPubAckMinLen        = 28    // PUBSUB_TOPIC_PUB_ACK_MSG_S minimum bytes needed (through IPv4@24..28)
	TopicPubAckTopicIDOffset = 8     // 8B BE ullTopicID @8..16
	TopicPubAckPortOffset    = 22    // 2B BE MQ port @22..24
	TopicPubAckIPv4Offset    = 24    // 4B IPv4 address @24..28
	MQPortBase               = 32500 // MQ data-plane port = 32500 + userId
)

// Data-plane *MQ* protocol constants (pubsub_mq_base.ph:486, pubsub_mq_data.ph:59,77,238).
const (
	MQMagic uint32 = 0x2a4d512a // "*MQ*"

	MQMsgTypePubReg     uint32 = 0
	MQMsgTypePubRegAck  uint32 = 1
	MQMsgTypePubData    uint32 = 8
	MQMsgTypePubDataAck uint32 = 10

	MQCommHeadLen       = 32
	MQPubRegBodyLen     = 120 // PUBSUB_PUB_TOPIC_MSG_S
	MQPubRegFrameLen    = 152 // 32 + 120
	MQPubRegAckBodyLen  = 16  // PUBSUB_PUB_TOPIC_ACK_MSG_S
	MQPubRegAckFrameLen = 48  // 32 + 16
	MQCacheHeadLen      = 40  // PUBSUB_CACHE_DATA_MSG_S
	MQDataHeaderLen     = 72  // COMM(32) + CACHE(40) = 72B; + 24B DataWithTrace = 96B

	MQMaxFrameBodyLen    = 16 * 1024 * 1024
	MQOneWayMsgID        = uint32(0xFFFFFFFF)
	MQCacheMsgNum        = uint32(0)
	MQCachePartition     = uint8(0)
	MQCacheIsOneway      = uint8(1)
	MQPubRegPartitionNum = uint8(1)
	ActionResultMsgSz    = 16
)

// TopicPubAck holds the Broker-assigned ullTopicID and MQ data-plane endpoint from 0x8003.
type TopicPubAck struct {
	Result   uint32
	BrokerID uint32
	TopicID  uint64
	MQHost   string
	MQPort   uint16
}

// MQCacheHeader represents PUBSUB_CACHE_DATA_MSG_S (40B) in a *MQ* msgType=8 frame.
type MQCacheHeader struct {
	TopicID         uint64
	MsgSeq          uint64
	MsgLen          uint32
	MsgID           uint32
	MsgNum          uint32
	IsAsync         uint8
	IsActiveConsume uint8
	PartitionNo     uint8
	IsOneway        uint8
}

func newPubsubDLNKFrame(subType uint16, body []byte, corrID uint32) []byte {
	hdr := csgdlink.Frame{
		Magic:     csgdlink.DlinkMagic,
		Type:      csgdlink.MsgTypeRequest,
		HeadLen:   csgdlink.DlinkHeadLen,
		Size:      uint16(len(body)),
		SubType:   subType,
		CorrID:    corrID,
		LinkID:    PubsubLinkID,
		TimeStamp: uint64(time.Now().UnixNano()),
	}
	out := make([]byte, csgdlink.DlinkHeadLen+len(body))
	copy(out[:csgdlink.DlinkHeadLen], csgdlink.MarshalHead(hdr))
	copy(out[csgdlink.DlinkHeadLen:], body)
	return out
}

// EncodeDLNKRegisterFrame builds the 48B DLNK REGISTER (0xFF00) request frame:
// body 16B: 0xFFFFFFFF (BE) + pid (LE) + pid (BE) + 0.
func EncodeDLNKRegisterFrame(corrID uint32, pid uint32) []byte {
	body := make([]byte, RegisterBodyLen)
	binary.BigEndian.PutUint32(body[0:4], 0xFFFFFFFF)
	binary.LittleEndian.PutUint32(body[4:8], pid)
	binary.BigEndian.PutUint32(body[8:12], pid)
	return newPubsubDLNKFrame(csgdlink.SubTypeRegister, body, corrID)
}

// ValidateDLNKRegisterAck validates the pubsub Broker REGISTER_ACK (0xFF01) where uiRst == 0 means OK.
func ValidateDLNKRegisterAck(body []byte) error {
	if len(body) < 8 {
		return fmt.Errorf("dophi_pubsub: short REGISTER_ACK body %d", len(body))
	}
	rst := binary.BigEndian.Uint32(body[0:4])
	if rst != DLNKRegisterResultOK {
		return fmt.Errorf("dophi_pubsub: REGISTER failed uiRst=%d (want %d)", rst, DLNKRegisterResultOK)
	}
	return nil
}

// EncodePubsubConnectFrame builds the 40B PUBSUB CONNECT (0x0001) DLNK frame (32B head + 8B ullResv=0).
func EncodePubsubConnectFrame(corrID uint32) []byte {
	body := make([]byte, ConnectBodyLen)
	return newPubsubDLNKFrame(SubTypePubsubConnect, body, corrID)
}

// DecodePubsubConnectAck parses the 0x8001 PUBSUB CONNECT reply (uiRst == 1 required).
func DecodePubsubConnectAck(body []byte) (uint32, error) {
	if len(body) < 8 {
		return 0, fmt.Errorf("dophi_pubsub: short 0x8001 ack body %d", len(body))
	}
	rst := binary.BigEndian.Uint32(body[0:4])
	if rst != PubsubResultOK {
		return 0, fmt.Errorf("dophi_pubsub: PUBSUB CONNECT uiRst=%d (want %d)", rst, PubsubResultOK)
	}
	return binary.BigEndian.Uint32(body[4:8]), nil
}

// EncodeTopicPubFrame builds the 156B TOPIC_PUB (0x0003) frame (32B DLNK head + 124B PUBSUB_TOPIC_PUB_MSG_S).
func EncodeTopicPubFrame(corrID uint32, connID uint32, instName, topic string, pid uint32) []byte {
	body := make([]byte, TopicPubBodyLen)
	binary.BigEndian.PutUint32(body[0:4], connID)
	binary.BigEndian.PutUint32(body[4:8], pid)
	copy(body[8:8+InstNameLen], csgdlink.PaddedString(instName, InstNameLen))
	copy(body[40:40+TopicNameLen], csgdlink.PaddedString(topic, TopicNameLen))
	binary.BigEndian.PutUint32(body[104:108], TopicPubProtoTypeMQ)
	body[116] = TopicPubIsOverUcm
	return newPubsubDLNKFrame(SubTypeTopicPub, body, corrID)
}

// DecodeTopicPubAck parses PUBSUB_TOPIC_PUB_ACK_MSG_S (0x8003):
// uiRst==1 @0, uiBrokerID @4, ullTopicID u64 @8, mqPort @22, mqIP @24..28.
func DecodeTopicPubAck(body []byte, expectedUserID int) (TopicPubAck, error) {
	if len(body) < TopicPubAckMinLen {
		return TopicPubAck{}, fmt.Errorf("dophi_pubsub: short 0x8003 ack body %d", len(body))
	}
	rst := binary.BigEndian.Uint32(body[0:4])
	if rst != PubsubResultOK {
		return TopicPubAck{}, fmt.Errorf("dophi_pubsub: TOPIC_PUB uiRst=%d (want %d)", rst, PubsubResultOK)
	}
	brokerID := binary.BigEndian.Uint32(body[4:8])
	topicID := binary.BigEndian.Uint64(body[TopicPubAckTopicIDOffset : TopicPubAckTopicIDOffset+8])
	mqPort := binary.BigEndian.Uint16(body[TopicPubAckPortOffset : TopicPubAckPortOffset+2])
	ipBytes := body[TopicPubAckIPv4Offset : TopicPubAckIPv4Offset+4]
	mqHost := net.IPv4(ipBytes[0], ipBytes[1], ipBytes[2], ipBytes[3]).String()
	if expectedUserID >= 0 {
		wantPort := uint16(MQPortBase + expectedUserID)
		if mqPort != wantPort {
			return TopicPubAck{}, fmt.Errorf("dophi_pubsub: 0x8003 MQ port %d != expected 32500+%d (%d)", mqPort, expectedUserID, wantPort)
		}
	}
	return TopicPubAck{
		Result:   rst,
		BrokerID: brokerID,
		TopicID:  topicID,
		MQHost:   mqHost,
		MQPort:   mqPort,
	}, nil
}

// EncodeMQFrame wraps body with the 32B PUBSUB_COMM_MSG_HEAD_S header.
func EncodeMQFrame(msgType uint32, sno uint64, headLen uint32, body []byte) []byte {
	pkt := make([]byte, MQCommHeadLen+len(body))
	binary.BigEndian.PutUint32(pkt[0:4], MQMagic)
	binary.BigEndian.PutUint32(pkt[4:8], msgType)
	binary.BigEndian.PutUint64(pkt[8:16], sno)
	binary.BigEndian.PutUint32(pkt[16:20], uint32(len(body)))
	binary.BigEndian.PutUint32(pkt[20:24], headLen)
	copy(pkt[MQCommHeadLen:], body)
	return pkt
}

// EncodeMQPubRegFrame builds the 152B *MQ* CTRL_PUBLISH (msgType=0) frame:
// 32B COMM + 120B PUBSUB_PUB_TOPIC_MSG_S.
func EncodeMQPubRegFrame(topicID uint64, topic, instName string) []byte {
	body := make([]byte, MQPubRegBodyLen)
	copy(body[0:InstNameLen], csgdlink.PaddedString(instName, InstNameLen))
	copy(body[32:32+TopicNameLen], csgdlink.PaddedString(topic, TopicNameLen))
	binary.BigEndian.PutUint64(body[96:104], topicID)
	body[109] = MQPubRegPartitionNum
	return EncodeMQFrame(MQMsgTypePubReg, 1, MQPubRegBodyLen, body)
}

// DecodeMQPubRegAck validates a complete *MQ* CTRL_PUBLISH_ACK (msgType=1) frame (48B: 32B COMM + 16B body).
func DecodeMQPubRegAck(pkt []byte) error {
	if len(pkt) < MQPubRegAckFrameLen {
		return fmt.Errorf("dophi_pubsub: short MQ pubRegAck len %d", len(pkt))
	}
	if binary.BigEndian.Uint32(pkt[0:4]) != MQMagic {
		return errors.New("dophi_pubsub: bad MQ magic in pubRegAck")
	}
	msgType := binary.BigEndian.Uint32(pkt[4:8])
	if msgType != MQMsgTypePubRegAck {
		return fmt.Errorf("dophi_pubsub: unexpected MQ msgType %d, want %d", msgType, MQMsgTypePubRegAck)
	}
	msgLen := binary.BigEndian.Uint32(pkt[16:20])
	if msgLen < 12 || len(pkt) < MQCommHeadLen+int(msgLen) {
		return fmt.Errorf("dophi_pubsub: invalid MQ pubRegAck body len %d (frame %d)", msgLen, len(pkt))
	}
	if ackRes := binary.BigEndian.Uint32(pkt[MQCommHeadLen+8 : MQCommHeadLen+12]); ackRes != 0 {
		return fmt.Errorf("dophi_pubsub: MQ pubRegAck ackResult=%d", ackRes)
	}
	return nil
}

// EncodeMQPubDataFrame builds the *MQ* DATA_PUBLISH (msgType=8) frame (96B for 24B DataWithTrace):
// 32B PUBSUB_COMM_MSG_HEAD_S + 40B PUBSUB_CACHE_DATA_MSG_S + payload.
func EncodeMQPubDataFrame(topicID uint64, msgSeq uint64, dataWithTrace []byte) []byte {
	body := make([]byte, MQCacheHeadLen+len(dataWithTrace))
	binary.BigEndian.PutUint64(body[0:8], topicID)
	binary.BigEndian.PutUint64(body[8:16], msgSeq)
	binary.BigEndian.PutUint32(body[16:20], uint32(len(dataWithTrace)))
	binary.BigEndian.PutUint32(body[20:24], MQOneWayMsgID)
	binary.BigEndian.PutUint32(body[24:28], MQCacheMsgNum)
	body[30] = MQCachePartition
	body[31] = MQCacheIsOneway
	copy(body[MQCacheHeadLen:], dataWithTrace)
	return EncodeMQFrame(MQMsgTypePubData, 0, MQCacheHeadLen, body)
}

// ParseMQCacheHeader extracts the 40B PUBSUB_CACHE_DATA_MSG_S fields from an *MQ* msgType=8 frame.
func ParseMQCacheHeader(pkt []byte) MQCacheHeader {
	if len(pkt) < MQDataHeaderLen {
		return MQCacheHeader{}
	}
	c := pkt[MQCommHeadLen:MQDataHeaderLen]
	return MQCacheHeader{
		TopicID:         binary.BigEndian.Uint64(c[0:8]),
		MsgSeq:          binary.BigEndian.Uint64(c[8:16]),
		MsgLen:          binary.BigEndian.Uint32(c[16:20]),
		MsgID:           binary.BigEndian.Uint32(c[20:24]),
		MsgNum:          binary.BigEndian.Uint32(c[24:28]),
		IsAsync:         c[28],
		IsActiveConsume: c[29],
		PartitionNo:     c[30],
		IsOneway:        c[31],
	}
}

// EncodeDataWithTrace encodes SWP DataWithTrace protobuf wire format (zero dynamicpb):
// field 1: rawData (bytes), field 2: traceId (uint64), field 3: spanId (uint64), field 4: fatherSpanID (uint64).
func EncodeDataWithTrace(rawData []byte, traceID, spanID, fatherSpanID uint64) []byte {
	out := make([]byte, 0, len(rawData)+32)
	out = append(out, 0x0a)
	out = binary.AppendUvarint(out, uint64(len(rawData)))
	out = append(out, rawData...)

	out = append(out, 0x10)
	out = binary.AppendUvarint(out, traceID)

	out = append(out, 0x18)
	out = binary.AppendUvarint(out, spanID)

	out = append(out, 0x20)
	out = binary.AppendUvarint(out, fatherSpanID)
	return out
}

// DataWithTraceDecoded holds decoded SWP DataWithTrace fields.
type DataWithTraceDecoded struct {
	RawData      []byte
	TraceID      uint64
	SpanID       uint64
	FatherSpanID uint64
}

// DecodeDataWithTrace decodes SWP DataWithTrace wire bytes in pure Go.
func DecodeDataWithTrace(wire []byte) (DataWithTraceDecoded, error) {
	if len(wire) == 0 {
		return DataWithTraceDecoded{}, errors.New("dophi_pubsub: empty DataWithTrace wire")
	}
	var out DataWithTraceDecoded
	pos := 0
	for pos < len(wire) {
		tag, n := binary.Uvarint(wire[pos:])
		if n <= 0 {
			return DataWithTraceDecoded{}, errors.New("dophi_pubsub: invalid DataWithTrace varint tag")
		}
		pos += n
		fieldNum := tag >> 3
		wireType := tag & 0x7
		switch wireType {
		case 0:
			val, vn := binary.Uvarint(wire[pos:])
			if vn <= 0 {
				return DataWithTraceDecoded{}, errors.New("dophi_pubsub: truncated varint value")
			}
			pos += vn
			switch fieldNum {
			case 2:
				out.TraceID = val
			case 3:
				out.SpanID = val
			case 4:
				out.FatherSpanID = val
			}
		case 2:
			l, ln := binary.Uvarint(wire[pos:])
			if ln <= 0 || pos+ln+int(l) > len(wire) {
				return DataWithTraceDecoded{}, errors.New("dophi_pubsub: truncated bytes field")
			}
			pos += ln
			if fieldNum == 1 {
				out.RawData = make([]byte, int(l))
				copy(out.RawData, wire[pos:pos+int(l)])
			}
			pos += int(l)
		case 1:
			if pos+8 > len(wire) {
				return DataWithTraceDecoded{}, errors.New("dophi_pubsub: truncated fixed64")
			}
			pos += 8
		case 5:
			if pos+4 > len(wire) {
				return DataWithTraceDecoded{}, errors.New("dophi_pubsub: truncated fixed32")
			}
			pos += 4
		default:
			return DataWithTraceDecoded{}, fmt.Errorf("dophi_pubsub: unsupported wire type %d", wireType)
		}
	}
	return out, nil
}

// EncodeSCActionResultAvailableMsg encodes the 16B SCActionResultAvailableMsg payload.
func EncodeSCActionResultAvailableMsg(errorCode uint64, actionID int32, isCancelled int32) []byte {
	buf := make([]byte, ActionResultMsgSz)
	binary.LittleEndian.PutUint64(buf[0:8], errorCode)
	binary.LittleEndian.PutUint32(buf[8:12], uint32(actionID))
	binary.LittleEndian.PutUint32(buf[12:16], uint32(isCancelled))
	return buf
}

// DecodeSCActionResultAvailableMsg decodes the 16B SCActionResultAvailableMsg payload.
func DecodeSCActionResultAvailableMsg(raw []byte) (errorCode uint64, actionID int32, isCancelled int32, err error) {
	if len(raw) != ActionResultMsgSz {
		return 0, 0, 0, fmt.Errorf("dophi_pubsub: SCActionResultAvailableMsg len=%d, want %d", len(raw), ActionResultMsgSz)
	}
	return binary.LittleEndian.Uint64(raw[0:8]), int32(binary.LittleEndian.Uint32(raw[8:12])), int32(binary.LittleEndian.Uint32(raw[12:16])), nil
}

// RewriteActionID returns a copy of payload with the 4B LE signed int32 at offset rewritten according to rewriteMap.
func RewriteActionID(payload []byte, offset int, rewriteMap map[int32]int32) ([]byte, int32, int32, bool, error) {
	if offset < 0 || offset+4 > len(payload) {
		return nil, 0, 0, false, fmt.Errorf("dophi_pubsub: payload len %d too short for offset %d", len(payload), offset)
	}
	origID := int32(binary.LittleEndian.Uint32(payload[offset : offset+4]))
	out := make([]byte, len(payload))
	copy(out, payload)
	if len(rewriteMap) == 0 {
		return out, origID, origID, false, nil
	}
	mapped, ok := rewriteMap[origID]
	if !ok || mapped == origID {
		return out, origID, origID, false, nil
	}
	binary.LittleEndian.PutUint32(out[offset:offset+4], uint32(mapped))
	return out, origID, mapped, true, nil
}
