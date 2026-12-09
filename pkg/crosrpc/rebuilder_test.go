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

func buildTestRspFrameWithHeadLen(headLen int, msgType uint8, msgNo uint16, statusCode uint64, svcName, opName string, payload []byte) []byte {
	layout, err := LookupRspLayout(headLen)
	if err != nil {
		panic(err)
	}
	totalLen := CommHeadLen + headLen + len(payload)
	buf := make([]byte, totalLen)
	copy(buf[0:7], []byte(MagicPrefix))
	buf[7] = TransportTCP
	binary.BigEndian.PutUint64(buf[8:16], 9001)
	binary.BigEndian.PutUint32(buf[16:20], uint32(headLen)+uint32(len(payload)))
	binary.BigEndian.PutUint16(buf[20:22], uint16(headLen))
	buf[22] = msgType
	buf[23] = 1

	rspSlice := buf[CommHeadLen : CommHeadLen+headLen]
	binary.BigEndian.PutUint16(rspSlice[0:2], 4)
	binary.BigEndian.PutUint16(rspSlice[2:4], uint16(headLen))
	copy(rspSlice[layout.ServiceNameOffset:layout.ServiceNameOffset+ServiceNameMaxLen], svcName)
	copy(rspSlice[layout.OperationOffset:layout.OperationOffset+OperationMaxLen], opName)
	binary.BigEndian.PutUint16(rspSlice[layout.RspMsgNoOffset:layout.RspMsgNoOffset+2], msgNo)
	if layout.StatusCode64Offset > 0 {
		binary.BigEndian.PutUint64(rspSlice[layout.StatusCode64Offset:layout.StatusCode64Offset+8], statusCode)
	} else {
		binary.BigEndian.PutUint32(rspSlice[4:8], uint32(statusCode))
	}
	copy(buf[CommHeadLen+headLen:], payload)
	return buf
}

func TestRebuildRspFrame_And_BuildSynthesizedMockPairFrames(t *testing.T) {
	t.Run("V1V2V3_RebuildStatusAndOverflowCheck", func(t *testing.T) {
		for _, hl := range []int{156, 164, 188} {
			seed := buildTestRspFrameWithHeadLen(hl, MsgTypeRsp, 0, 0, "dophi.stock.Stock", "Deduct", []byte("old"))
			rebuilt, err := RebuildRspFrame(seed, 503, []byte("new-rsp-body"))
			if err != nil {
				t.Fatalf("RebuildRspFrame headLen=%d failed: %v", hl, err)
			}
			parsed, err := ParsePacket(rebuilt)
			if err != nil || parsed.Rsp == nil || parsed.Rsp.StatusCode != 503 {
				t.Fatalf("headLen=%d unexpected rebuilt parsed=%+v err=%v", hl, parsed, err)
			}
			if !bytes.Equal(rebuilt[parsed.PayloadOffset:], []byte("new-rsp-body")) {
				t.Fatalf("headLen=%d payload mismatch", hl)
			}
			// uint32 overflow on V1-V3
			if _, err := RebuildRspFrame(seed, uint64(1)<<33, []byte("ok")); !errors.Is(err, ErrStatusCodeOverflow) {
				t.Fatalf("headLen=%d expected ErrStatusCodeOverflow, got %v", hl, err)
			}
		}
	})

	t.Run("V4_And_MultiSegConvergence_Support64BitStatus", func(t *testing.T) {
		seg1 := buildTestRspFrameWithHeadLen(200, MsgTypeRspSeg, 1, 0, "dophi.stock.Stock", "Deduct", []byte("part1"))
		seg2 := buildTestRspFrameWithHeadLen(200, MsgTypeRsp, 2, 0, "dophi.stock.Stock", "Deduct", []byte("part2"))
		multiSeg := append(seg1, seg2...)

		status64 := uint64(1)<<34 + 99
		rebuilt, err := RebuildRspFrame(multiSeg, status64, []byte("converged-rsp"))
		if err != nil {
			t.Fatalf("RebuildRspFrame V4 multi-seg failed: %v", err)
		}
		parsed, err := ParsePacket(rebuilt)
		if err != nil || parsed.Rsp == nil {
			t.Fatalf("ParsePacket failed: %v", err)
		}
		if parsed.Comm.MsgType != MsgTypeRsp || parsed.Rsp.RspMsgNo != 0 || parsed.Rsp.StatusCode != status64 {
			t.Fatalf("expected MsgTypeRsp RspMsgNo=0 Status=%d, got type=%d no=%d st=%d", status64, parsed.Comm.MsgType, parsed.Rsp.RspMsgNo, parsed.Rsp.StatusCode)
		}
		if !bytes.Equal(rebuilt[parsed.PayloadOffset:], []byte("converged-rsp")) {
			t.Fatalf("converged payload mismatch")
		}
	})

	t.Run("BuildSynthesizedMockPairFrames", func(t *testing.T) {
		reqPkt, rspPkt, err := BuildSynthesizedMockPairFrames("dophi.pay.PayService", "Charge", []byte{0x08, 0x01}, []byte{0x10, 0x02}, 4290000001)
		if err != nil {
			t.Fatalf("BuildSynthesizedMockPairFrames failed: %v", err)
		}
		pReq, err := ParsePacket(reqPkt)
		if err != nil || pReq.Req == nil || pReq.Req.ServiceName != "dophi.pay.PayService" || pReq.Req.Operation != "Charge" || pReq.Comm.TransportProto != TransportTCP {
			t.Fatalf("unexpected synthesized req parsed=%+v err=%v", pReq, err)
		}
		pRsp, err := ParsePacket(rspPkt)
		if err != nil || pRsp.Rsp == nil || pRsp.Rsp.StatusCode != 4290000001 || pRsp.Rsp.ServiceName != "dophi.pay.PayService" {
			t.Fatalf("unexpected synthesized rsp parsed=%+v err=%v", pRsp, err)
		}
	})
}
