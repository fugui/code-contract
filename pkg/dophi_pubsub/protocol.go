// Package dophi_pubsub implements the pure Go stdlib DophiServer pubsub
// control-plane (DLNK @broker_ns<uid>) and data-plane (*MQ*) event publisher
// per ADR-42 D2. Topic deletion frames are strictly prohibited by design.
package dophi_pubsub

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"

	"code-contract/pkg/csgdlink"
)

// Control-plane DLNK constants for DophiServer pubsub Broker (ADR-42 D2 & Appendix A.3).
const (
	// RegisterResultOK: DophiServer pubsub Broker returns uiRst=1 on REGISTER/PUBSUB acks.
	RegisterResultOK uint32 = 1

	// Pubsub LinkID and request/reply subtypes (pubsub_broker.c / wiretap A.3).
	SubTypePubsubConnect    uint16 = 0x0001
	SubTypePubsubConnectAck uint16 = 0x8001
	SubTypeTopicPub         uint16 = 0x0003
	SubTypeTopicPubAck      uint16 = 0x8003

	RegisterBodyLen = 16  // 32B DLNK head + 16B body = 48B total frame
	InstNameLen     = 16  // publisher instance name field length
	TopicNameLen    = 64  // pubsub topic name field length
	TopicPubBodyLen = 124 // 32B DLNK head + 124B body = 156B total frame

	TopicPubAckPortOffset = 22    // 2B BE MQ port in 0x8003 ack payload
	TopicPubAckIPv4Offset = 24    // 4B IPv4 address in 0x8003 ack payload
	MQPortBase            = 32500 // MQ data-plane port = 32500 + userId
)

// Data-plane *MQ* protocol constants (ADR-42 D2.2 & Appendix A.3).
const (
	MQMagic uint32 = 0x2a4d512a // "*MQ*"

	MQMsgTypePubReg    uint32 = 0
	MQMsgTypePubRegAck uint32 = 1
	MQMsgTypePubData   uint32 = 8

	MQPubRegFrameLen  = 152
	MQDataHeaderLen   = 72 // COMM(32) + CACHE(32) + topicId(4) + msgId(4) = 72B; + 24B DataWithTrace = 96B
	MQOneWayMsgID     = uint32(0xFFFFFFFF)
	MQCacheMsgNum     = uint32(0)
	MQCachePartition  = uint8(0)
	MQCacheIsOneway   = uint8(1)
	ActionResultMsgSz = 16
)

// TopicPubAck holds the Broker-assigned topicId and MQ data-plane endpoint from 0x8003.
type TopicPubAck struct {
	Result  uint32
	TopicID uint32
	MQHost  string
	MQPort  uint16
}

// MQCacheHeader represents the critical CACHE fields in a *MQ* msgType=8 frame.
type MQCacheHeader struct {
	MsgNum      uint32
	PartitionNo uint8
	IsOneway    uint8
	TopicID     uint32
	MsgID       uint32
}

// EncodeDLNKRegisterFrame builds the 48B DLNK REGISTER (0xFF00) request frame.
func EncodeDLNKRegisterFrame(corrID uint32, pid uint32) []byte {
	body := make([]byte, RegisterBodyLen)
	binary.BigEndian.PutUint32(body[0:4], 0xFFFFFFFF)
	binary.BigEndian.PutUint32(body[4:8], pid)
	hdr := csgdlink.NewRequestFrame(csgdlink.SubTypeRegister, body, corrID)
	return append(csgdlink.MarshalHead(hdr), body...)
}

// ValidateDLNKRegisterAck validates the pubsub Broker REGISTER_ACK (0xFF01) where uiRst == 1 means OK.
func ValidateDLNKRegisterAck(body []byte) error {
	if len(body) < 4 {
		return fmt.Errorf("dophi_pubsub: short REGISTER_ACK body %d", len(body))
	}
	rst := binary.BigEndian.Uint32(body[0:4])
	if rst != RegisterResultOK {
		return fmt.Errorf("dophi_pubsub: REGISTER failed uiRst=%d (want %d)", rst, RegisterResultOK)
	}
	return nil
}

// EncodePubsubConnectFrame builds the PUBSUB CONNECT (0x0001) DLNK frame.
func EncodePubsubConnectFrame(corrID uint32, pid uint32, instName string) []byte {
	body := make([]byte, 32)
	binary.BigEndian.PutUint32(body[0:4], pid)
	copy(body[4:20], csgdlink.PaddedString(instName, InstNameLen))
	hdr := csgdlink.NewRequestFrame(SubTypePubsubConnect, body, corrID)
	return append(csgdlink.MarshalHead(hdr), body...)
}

// DecodePubsubConnectAck parses the 0x8001 PUBSUB CONNECT reply.
func DecodePubsubConnectAck(body []byte) (uint32, error) {
	if len(body) < 8 {
		return 0, fmt.Errorf("dophi_pubsub: short 0x8001 ack body %d", len(body))
	}
	rst := binary.BigEndian.Uint32(body[0:4])
	if rst != RegisterResultOK && rst != 0 {
		return 0, fmt.Errorf("dophi_pubsub: PUBSUB CONNECT uiRst=%d", rst)
	}
	return binary.BigEndian.Uint32(body[4:8]), nil
}

// EncodeTopicPubFrame builds the 156B TOPIC_PUB (0x0003) frame (32B DLNK head + 124B body).
func EncodeTopicPubFrame(corrID uint32, connID uint32, instName, topic string, pid uint32) []byte {
	body := make([]byte, TopicPubBodyLen)
	copy(body[0:InstNameLen], csgdlink.PaddedString(instName, InstNameLen))
	copy(body[InstNameLen:InstNameLen+TopicNameLen], csgdlink.PaddedString(topic, TopicNameLen))
	binary.BigEndian.PutUint32(body[80:84], connID)
	binary.BigEndian.PutUint32(body[84:88], pid)
	hdr := csgdlink.NewRequestFrame(SubTypeTopicPub, body, corrID)
	return append(csgdlink.MarshalHead(hdr), body...)
}

// DecodeTopicPubAck extracts topicId and MQ IP/Port from 0x8003 at offsets 22..24 and 24..28.
// When expectedUserID > 0, cross-checks mqPort == 32500 + expectedUserID per ADR-42 D2.2.
func DecodeTopicPubAck(body []byte, expectedUserID int) (TopicPubAck, error) {
	if len(body) < TopicPubAckIPv4Offset+4 {
		return TopicPubAck{}, fmt.Errorf("dophi_pubsub: short 0x8003 ack body %d", len(body))
	}
	rst := binary.BigEndian.Uint32(body[0:4])
	if rst != RegisterResultOK && rst != 0 {
		return TopicPubAck{}, fmt.Errorf("dophi_pubsub: TOPIC_PUB uiRst=%d", rst)
	}
	topicID := binary.BigEndian.Uint32(body[4:8])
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
		Result:  rst,
		TopicID: topicID,
		MQHost:  mqHost,
		MQPort:  mqPort,
	}, nil
}

// EncodeMQPubRegFrame builds the 152B *MQ* msgType=0 publisher registration frame.
func EncodeMQPubRegFrame(topicID uint32, topic, instName string) []byte {
	pkt := make([]byte, MQPubRegFrameLen)
	binary.BigEndian.PutUint32(pkt[0:4], MQMagic)
	binary.BigEndian.PutUint32(pkt[4:8], MQPubRegFrameLen)
	binary.BigEndian.PutUint32(pkt[8:12], MQMsgTypePubReg)
	binary.BigEndian.PutUint32(pkt[32:36], topicID)
	copy(pkt[36:36+TopicNameLen], csgdlink.PaddedString(topic, TopicNameLen))
	copy(pkt[100:100+InstNameLen], csgdlink.PaddedString(instName, InstNameLen))
	return pkt
}

// DecodeMQPubRegAck checks *MQ* msgType=1 ackResult == 0.
func DecodeMQPubRegAck(pkt []byte) error {
	if len(pkt) < 16 {
		return fmt.Errorf("dophi_pubsub: short MQ pubRegAck len %d", len(pkt))
	}
	if binary.BigEndian.Uint32(pkt[0:4]) != MQMagic {
		return errors.New("dophi_pubsub: bad MQ magic in pubRegAck")
	}
	if binary.BigEndian.Uint32(pkt[8:12]) != MQMsgTypePubRegAck {
		return fmt.Errorf("dophi_pubsub: unexpected MQ msgType %d, want %d", binary.BigEndian.Uint32(pkt[8:12]), MQMsgTypePubRegAck)
	}
	if ackRes := binary.BigEndian.Uint32(pkt[12:16]); ackRes != 0 {
		return fmt.Errorf("dophi_pubsub: MQ pubRegAck ackResult=%d", ackRes)
	}
	return nil
}

// EncodeMQPubDataFrame builds the *MQ* msgType=8 publish frame (96B for 24B DataWithTrace).
// CACHE header strictly aligns with C baseline: uiMsgNum=0, ucPartitionNo=0, ucIsOneway=1, msgId=0xFFFFFFFF.
func EncodeMQPubDataFrame(topicID uint32, dataWithTrace []byte) []byte {
	totalLen := MQDataHeaderLen + len(dataWithTrace)
	pkt := make([]byte, totalLen)
	// COMM header (0..31)
	binary.BigEndian.PutUint32(pkt[0:4], MQMagic)
	binary.BigEndian.PutUint32(pkt[4:8], uint32(totalLen))
	binary.BigEndian.PutUint32(pkt[8:12], MQMsgTypePubData)
	binary.BigEndian.PutUint32(pkt[12:16], uint32(len(dataWithTrace)))
	// CACHE header (32..63): uiMsgNum=0 @32..36, ucPartitionNo=0 @36, ucIsOneway=1 @37
	binary.BigEndian.PutUint32(pkt[32:36], MQCacheMsgNum)
	pkt[36] = MQCachePartition
	pkt[37] = MQCacheIsOneway
	// topicId @64..68, msgId=0xFFFFFFFF @68..72
	binary.BigEndian.PutUint32(pkt[64:68], topicID)
	binary.BigEndian.PutUint32(pkt[68:72], MQOneWayMsgID)
	copy(pkt[MQDataHeaderLen:], dataWithTrace)
	return pkt
}

// ParseMQCacheHeader extracts the CACHE and topicId/msgId fields from an *MQ* msgType=8 frame.
func ParseMQCacheHeader(pkt []byte) MQCacheHeader {
	if len(pkt) < MQDataHeaderLen {
		return MQCacheHeader{}
	}
	return MQCacheHeader{
		MsgNum:      binary.BigEndian.Uint32(pkt[32:36]),
		PartitionNo: pkt[36],
		IsOneway:    pkt[37],
		TopicID:     binary.BigEndian.Uint32(pkt[64:68]),
		MsgID:       binary.BigEndian.Uint32(pkt[68:72]),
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
