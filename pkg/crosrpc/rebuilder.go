package crosrpc

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"time"
)

var (
	// ErrSeedFrameTruncated 源请求或应答帧为截断帧，禁止重封包
	ErrSeedFrameTruncated = errors.New("crosrpc: seed frame is truncated")
	// ErrUnsupportedMsgType 源帧消息类型不支持重封包
	ErrUnsupportedMsgType = errors.New("crosrpc: unsupported message type for rebuild")
	// ErrStatusCodeOverflow V1~V3 应答头仅支持 32 位状态码，传入值超出 uint32 上界
	ErrStatusCodeOverflow = errors.New("crosrpc: status code exceeds uint32 range for V1-V3 response head")
)

// RebuildReqFrame 基于已有入站请求 CROS RPC 帧无损替换 Protobuf 载荷并重算长度/可选 SNO/发送时间戳 (ADR-39 D2)
// 注意：RPC_COMM_HEAD_S (24B) 不含校验和字段，仅需精确维护 CommHead.Length 与可选 SNO/SendTimeStamp。
func RebuildReqFrame(seedRawReq []byte, newPayload []byte, newSNO uint64, refreshSendTime bool) ([]byte, error) {
	parsed, err := ParsePacket(seedRawReq)
	if err != nil {
		return nil, err
	}
	if parsed.IsTruncated {
		return nil, ErrSeedFrameTruncated
	}
	if parsed.Comm.MsgType != MsgTypeReq || parsed.Req == nil {
		return nil, fmt.Errorf("%w: got msg_type=%d", ErrUnsupportedMsgType, parsed.Comm.MsgType)
	}
	if uint64(len(newPayload)) > uint64(MaxPayloadLen) {
		return nil, ErrLengthTooLarge
	}

	headerLen := CommHeadLen + int(parsed.Comm.HeadLen)
	if len(seedRawReq) < headerLen {
		return nil, ErrBufferTooShort
	}

	out := make([]byte, headerLen+len(newPayload))
	copy(out[:headerLen], seedRawReq[:headerLen])
	copy(out[headerLen:], newPayload)

	// 覆写 CommHead.Length (偏移 16:20 大端) = HeadLen + len(newPayload)
	newTotalPayload := uint32(parsed.Comm.HeadLen) + uint32(len(newPayload))
	binary.BigEndian.PutUint32(out[16:20], newTotalPayload)

	// 可选覆写 SNO (偏移 8:16 大端)
	if newSNO > 0 {
		binary.BigEndian.PutUint64(out[8:16], newSNO)
	}

	// 可选刷新 V05+ ReqHead.SendTimeStamp (偏移 24+248 : 24+256)
	if refreshSendTime && parsed.Req.ReqHeadLen >= 256 && headerLen >= CommHeadLen+256 {
		nowUs := uint64(time.Now().UnixMicro())
		binary.BigEndian.PutUint64(out[CommHeadLen+248:CommHeadLen+256], nowUs)
	}

	// 出厂自检：必须通过 ParsePacket + ValidateCommHead
	reParsed, err := ParsePacket(out)
	if err != nil {
		return nil, fmt.Errorf("crosrpc: rebuilt frame self-check failed: %w", err)
	}
	if reParsed.IsTruncated {
		return nil, fmt.Errorf("crosrpc: rebuilt frame unexpectedly truncated")
	}
	return out, nil
}

// RebuildRspFrame 基于已有下游应答 CROS RPC 帧（支持多段 RspSeg 收敛为单帧）无损替换 StatusCode 与载荷 (ADR-39 D2/D4)
func RebuildRspFrame(seedRawRsp []byte, newStatusCode uint64, newPayload []byte) ([]byte, error) {
	if len(seedRawRsp) < CommHeadLen {
		return nil, ErrBufferTooShort
	}
	if uint64(len(newPayload)) > uint64(MaxPayloadLen) {
		return nil, ErrLengthTooLarge
	}

	templateFrame := seedRawRsp
	if frames, splitErr := SplitFrames(seedRawRsp); splitErr == nil && len(frames) > 0 {
		templateFrame = frames[len(frames)-1]
		for _, fr := range frames {
			if len(fr) > 22 && fr[22] == MsgTypeRsp {
				templateFrame = fr
			}
		}
	}

	parsed, err := ParsePacket(templateFrame)
	if err != nil {
		return nil, err
	}
	if parsed.IsTruncated {
		return nil, ErrSeedFrameTruncated
	}
	if (parsed.Comm.MsgType != MsgTypeRsp && parsed.Comm.MsgType != MsgTypeRspSeg) || parsed.Rsp == nil {
		return nil, fmt.Errorf("%w: got msg_type=%d", ErrUnsupportedMsgType, parsed.Comm.MsgType)
	}

	rspSessionLen := int(parsed.Rsp.RspHeadLen)
	layout, lErr := LookupRspLayout(rspSessionLen)
	if lErr != nil {
		layout, lErr = LookupRspLayout(int(parsed.Comm.HeadLen))
		if lErr != nil {
			return nil, lErr
		}
	}

	if layout.StatusCode64Offset == 0 && newStatusCode > math.MaxUint32 {
		return nil, fmt.Errorf("%w: status=%d (version=%s)", ErrStatusCodeOverflow, newStatusCode, layout.Version)
	}

	headerLen := CommHeadLen + int(parsed.Comm.HeadLen)
	if len(templateFrame) < headerLen {
		return nil, ErrBufferTooShort
	}

	out := make([]byte, headerLen+len(newPayload))
	copy(out[:headerLen], templateFrame[:headerLen])
	copy(out[headerLen:], newPayload)

	// 单帧收敛：置为 MsgTypeRsp (3)，清空 RspMsgNo，更新 CommHead.Length
	out[22] = MsgTypeRsp
	binary.BigEndian.PutUint16(out[CommHeadLen+layout.RspMsgNoOffset:CommHeadLen+layout.RspMsgNoOffset+2], 0)
	if layout.StatusCode64Offset > 0 {
		binary.BigEndian.PutUint64(out[CommHeadLen+layout.StatusCode64Offset:CommHeadLen+layout.StatusCode64Offset+8], newStatusCode)
	} else {
		binary.BigEndian.PutUint32(out[CommHeadLen+4:CommHeadLen+8], uint32(newStatusCode))
	}

	newTotalPayload := uint32(parsed.Comm.HeadLen) + uint32(len(newPayload))
	binary.BigEndian.PutUint32(out[16:20], newTotalPayload)

	reParsed, err := ParsePacket(out)
	if err != nil {
		return nil, fmt.Errorf("crosrpc: rebuilt rsp frame self-check failed: %w", err)
	}
	if reParsed.IsTruncated {
		return nil, fmt.Errorf("crosrpc: rebuilt rsp frame unexpectedly truncated")
	}
	return out, nil
}

// BuildSynthesizedMockPairFrames 合成最小合法 ReqHead V1 (160B) + RspHead V4 (200B) 成对字节帧 (ADR-39 D2/D4)
func BuildSynthesizedMockPairFrames(serviceName, operation string, reqPayload, rspPayload []byte, statusCode uint64) ([]byte, []byte, error) {
	if serviceName == "" || operation == "" {
		return nil, nil, fmt.Errorf("crosrpc: service_name and operation are required for synthesized mock pair")
	}
	if uint64(len(reqPayload)) > uint64(MaxPayloadLen) || uint64(len(rspPayload)) > uint64(MaxPayloadLen) {
		return nil, nil, ErrLengthTooLarge
	}

	sno := uint64(time.Now().UnixNano())
	if sno == 0 {
		sno = 1
	}

	// 1. 构建 CommHead(24B) + ReqHead V1(160B) + reqPayload
	reqHeaderLen := CommHeadLen + ReqHeadMinLen
	reqFrame := make([]byte, reqHeaderLen+len(reqPayload))
	copy(reqFrame[0:7], []byte(MagicPrefix))
	reqFrame[7] = TransportTCP
	binary.BigEndian.PutUint64(reqFrame[8:16], sno)
	binary.BigEndian.PutUint32(reqFrame[16:20], uint32(ReqHeadMinLen)+uint32(len(reqPayload)))
	binary.BigEndian.PutUint16(reqFrame[20:22], uint16(ReqHeadMinLen))
	reqFrame[22] = MsgTypeReq
	reqFrame[23] = 1

	reqSlice := reqFrame[CommHeadLen:reqHeaderLen]
	binary.BigEndian.PutUint16(reqSlice[0:2], 1)
	binary.BigEndian.PutUint16(reqSlice[2:4], uint16(ReqHeadMinLen))
	copyTruncatedCStr(reqSlice[8:72], serviceName)
	copyTruncatedCStr(reqSlice[72:136], operation)
	reqSlice[136] = ReqTypeSync
	copy(reqFrame[reqHeaderLen:], reqPayload)

	// 2. 构建 CommHead(24B) + RspHead V4(200B) + rspPayload (支持 64 位 statusCode)
	rspHeadLen := 200
	layout, err := LookupRspLayout(rspHeadLen)
	if err != nil {
		return nil, nil, err
	}
	rspHeaderLen := CommHeadLen + rspHeadLen
	rspFrame := make([]byte, rspHeaderLen+len(rspPayload))
	copy(rspFrame[0:7], []byte(MagicPrefix))
	rspFrame[7] = TransportTCP
	binary.BigEndian.PutUint64(rspFrame[8:16], sno)
	binary.BigEndian.PutUint32(rspFrame[16:20], uint32(rspHeadLen)+uint32(len(rspPayload)))
	binary.BigEndian.PutUint16(rspFrame[20:22], uint16(rspHeadLen))
	rspFrame[22] = MsgTypeRsp
	rspFrame[23] = 1

	rspSlice := rspFrame[CommHeadLen:rspHeaderLen]
	binary.BigEndian.PutUint16(rspSlice[0:2], 4)
	binary.BigEndian.PutUint16(rspSlice[2:4], uint16(rspHeadLen))
	copyTruncatedCStr(rspSlice[layout.ServiceNameOffset:layout.ServiceNameOffset+ServiceNameMaxLen], serviceName)
	copyTruncatedCStr(rspSlice[layout.OperationOffset:layout.OperationOffset+OperationMaxLen], operation)
	binary.BigEndian.PutUint64(rspSlice[layout.StatusCode64Offset:layout.StatusCode64Offset+8], statusCode)
	copy(rspFrame[rspHeaderLen:], rspPayload)

	if _, err := ParsePacket(reqFrame); err != nil {
		return nil, nil, fmt.Errorf("crosrpc: synthesized req self-check failed: %w", err)
	}
	if _, err := ParsePacket(rspFrame); err != nil {
		return nil, nil, fmt.Errorf("crosrpc: synthesized rsp self-check failed: %w", err)
	}
	return reqFrame, rspFrame, nil
}

func copyTruncatedCStr(dst []byte, s string) {
	if len(dst) == 0 {
		return
	}
	n := len(dst) - 1
	if len(s) < n {
		n = len(s)
	}
	copy(dst[:n], s[:n])
}
