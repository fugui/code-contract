package crosrpc

import (
	"encoding/binary"
	"errors"
	"fmt"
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
