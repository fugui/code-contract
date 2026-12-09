package crosrpc

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
)

func buildTestReqFrame(version uint16, reqHeadLen uint16, sno uint64, serviceName, operation string, reqType uint8, extendHeads [][]byte, payload []byte) []byte {
	extTotal := 0
	for _, eh := range extendHeads {
		extTotal += len(eh)
	}
	headLen := reqHeadLen + uint16(extTotal)
	totalLen := CommHeadLen + int(headLen) + len(payload)
	buf := make([]byte, totalLen)

	copy(buf[0:7], []byte(MagicPrefix))
	buf[7] = TransportTCP
	binary.BigEndian.PutUint64(buf[8:16], sno)
	binary.BigEndian.PutUint32(buf[16:20], uint32(headLen)+uint32(len(payload)))
	binary.BigEndian.PutUint16(buf[20:22], headLen)
	buf[22] = MsgTypeReq
	buf[23] = 1

	reqSlice := buf[CommHeadLen : CommHeadLen+int(reqHeadLen)]
	binary.BigEndian.PutUint16(reqSlice[0:2], version)
	binary.BigEndian.PutUint16(reqSlice[2:4], reqHeadLen)
	copy(reqSlice[8:72], serviceName)
	copy(reqSlice[72:136], operation)
	reqSlice[136] = reqType
	if reqHeadLen >= 256 {
		binary.BigEndian.PutUint64(reqSlice[248:256], 1700000000123)
	}

	off := CommHeadLen + int(reqHeadLen)
	for _, eh := range extendHeads {
		copy(buf[off:off+len(eh)], eh)
		off += len(eh)
	}
	copy(buf[off:], payload)
	return buf
}

func buildTestTraceExtendHead(traceID, spanID, fatherSpanID uint64) []byte {
	// 4B ExtendCommHead + 32B content (8-byte aligned)
	buf := make([]byte, ExtendCommHeadLen+32)
	binary.BigEndian.PutUint16(buf[0:2], 32)
	buf[2] = ExtTypeTraceKey
	buf[3] = 0
	binary.BigEndian.PutUint64(buf[4:12], traceID)
	binary.BigEndian.PutUint64(buf[12:20], spanID)
	binary.BigEndian.PutUint64(buf[20:28], fatherSpanID)
	buf[28] = 1
	return buf
}

func TestRebuildReqFrame_V1V5_ExtendHeads_AndRejects(t *testing.T) {
	t.Run("V1_PreservesHeadAndUpdatesLengthAndSNO", func(t *testing.T) {
		seed := buildTestReqFrame(1, 160, 1001, "dophi.order.v1.OrderService", "CreateOrder", ReqTypeSync, nil, []byte("old-payload"))
		newPayload := []byte("new-longer-mutated-payload-123456")

		rebuilt, err := RebuildReqFrame(seed, newPayload, 2002, false)
		if err != nil {
			t.Fatalf("RebuildReqFrame failed: %v", err)
		}
		parsed, err := ParsePacket(rebuilt)
		if err != nil {
			t.Fatalf("ParsePacket(rebuilt) failed: %v", err)
		}
		if parsed.IsTruncated {
			t.Fatalf("expected rebuilt packet not truncated")
		}
		if parsed.Comm.SNO != 2002 {
			t.Fatalf("expected SNO=2002, got %d", parsed.Comm.SNO)
		}
		if parsed.Comm.Length != uint32(160+len(newPayload)) {
			t.Fatalf("expected Length=%d, got %d", 160+len(newPayload), parsed.Comm.Length)
		}
		if parsed.Req.ServiceName != "dophi.order.v1.OrderService" || parsed.Req.Operation != "CreateOrder" {
			t.Fatalf("unexpected req meta: %+v", parsed.Req)
		}
		if !bytes.Equal(rebuilt[parsed.PayloadOffset:], newPayload) {
			t.Fatalf("payload mismatch: got %q, want %q", rebuilt[parsed.PayloadOffset:], newPayload)
		}
	})

	t.Run("V5_PreservesExtendHeads_AndRefreshesSendTime", func(t *testing.T) {
		ext := buildTestTraceExtendHead(111, 222, 333)
		seed := buildTestReqFrame(5, 256, 3003, "dophi.pay.v1.PayService", "Pay", ReqTypeSync, [][]byte{ext}, []byte("abc"))
		newPayload := []byte{0x08, 0x96, 0x01}

		rebuilt, err := RebuildReqFrame(seed, newPayload, 0, true)
		if err != nil {
			t.Fatalf("RebuildReqFrame V5 failed: %v", err)
		}
		parsed, err := ParsePacket(rebuilt)
		if err != nil {
			t.Fatalf("ParsePacket V5 failed: %v", err)
		}
		if parsed.Comm.SNO != 3003 {
			t.Fatalf("expected original SNO preserved when newSNO=0, got %d", parsed.Comm.SNO)
		}
		if parsed.Trace == nil || parsed.Trace.TraceID != 111 || parsed.Trace.SpanID != 222 || parsed.Trace.FatherSpanID != 333 {
			t.Fatalf("expected Trace ExtendHead preserved, got %+v", parsed.Trace)
		}
		if parsed.Req.SendTimeStamp == nil || *parsed.Req.SendTimeStamp == 1700000000123 {
			t.Fatalf("expected V05 SendTimeStamp refreshed, got %v", parsed.Req.SendTimeStamp)
		}
		if !bytes.Equal(rebuilt[parsed.PayloadOffset:], newPayload) {
			t.Fatalf("payload mismatch")
		}
	})

	t.Run("Rejects_Truncated_NonReq_AndOversize", func(t *testing.T) {
		seed := buildTestReqFrame(1, 160, 1001, "svc", "op", ReqTypeSync, nil, []byte("1234567890"))
		truncated := seed[:len(seed)-3]
		if _, err := RebuildReqFrame(truncated, []byte("ok"), 0, false); !errors.Is(err, ErrSeedFrameTruncated) {
			t.Fatalf("expected ErrSeedFrameTruncated, got %v", err)
		}

		rspFrame := make([]byte, CommHeadLen+156)
		copy(rspFrame[0:7], []byte(MagicPrefix))
		rspFrame[7] = TransportTCP
		binary.BigEndian.PutUint32(rspFrame[16:20], 156)
		binary.BigEndian.PutUint16(rspFrame[20:22], 156)
		rspFrame[22] = MsgTypeRsp
		binary.BigEndian.PutUint16(rspFrame[CommHeadLen+2:CommHeadLen+4], 156)
		if _, err := RebuildReqFrame(rspFrame, []byte("ok"), 0, false); !errors.Is(err, ErrUnsupportedMsgType) {
			t.Fatalf("expected ErrUnsupportedMsgType, got %v", err)
		}

		oversize := make([]byte, MaxPayloadLen+1)
		if _, err := RebuildReqFrame(seed, oversize, 0, false); !errors.Is(err, ErrLengthTooLarge) {
			t.Fatalf("expected ErrLengthTooLarge, got %v", err)
		}
	})
}
