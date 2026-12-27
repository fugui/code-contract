package recorder

import (
	"encoding/binary"
	"encoding/json"
	"testing"

	"code-contract/internal/server/decoder"
	"code-contract/models"
	"code-contract/pkg/crosrpc"
)

func TestBuildPacketAnatomy_EmptySlicesSerializeAsJSONArray(t *testing.T) {
	t.Run("normal packet without extend heads serializes items as [] instead of null", func(t *testing.T) {
		rspRaw := buildTestV04RspPacket(201, 0, 0, 0, nil, "demo.OrderSvc", "Create")
		rec := &models.RpcRecord{
			ID:           101,
			SessionID:    10,
			Direction:    models.RpcDirIngress,
			ExchangeType: models.ExchangeUnary,
			RawRspPacket: rspRaw,
			IsReplayable: true,
		}

		dto, err := BuildPacketAnatomy(rec, nil)
		if err != nil {
			t.Fatalf("BuildPacketAnatomy failed: %v", err)
		}
		if dto.RspSide == nil {
			t.Fatalf("expected non-nil RspSide")
		}
		if dto.RspSide.ExtendHead.Items == nil {
			t.Fatalf("expected non-nil ExtendHead.Items slice")
		}

		rawJSON, err := json.Marshal(dto)
		if err != nil {
			t.Fatalf("json.Marshal failed: %v", err)
		}

		var decoded map[string]any
		if err := json.Unmarshal(rawJSON, &decoded); err != nil {
			t.Fatalf("json.Unmarshal failed: %v", err)
		}
		rspSide, ok := decoded["rspSide"].(map[string]any)
		if !ok {
			t.Fatalf("expected rspSide object, got %T", decoded["rspSide"])
		}
		extHead, ok := rspSide["extendHead"].(map[string]any)
		if !ok {
			t.Fatalf("expected extendHead object, got %T", rspSide["extendHead"])
		}
		items, ok := extHead["items"].([]any)
		if !ok || len(items) != 0 {
			t.Fatalf("expected extendHead.items to be empty JSON array [], got %#v", extHead["items"])
		}
	})

	t.Run("packet with 24B comm head and empty session fields serializes all slices as []", func(t *testing.T) {
		comm := crosrpc.CommHead{
			TransportProto: crosrpc.TransportTCP,
			SNO:            202,
			Length:         0,
			HeadLen:        0,
			MsgType:        250, // 未知类型，不解析 Req/Rsp 会话头
			IsPacked:       0,
		}
		copy(comm.Magic[:], []byte(crosrpc.MagicPrefix))
		raw := comm.Marshal()

		side, err := BuildSingleFrameSideForProduct(0, raw, false, false, false, 1, nil)
		if err != nil {
			t.Fatalf("BuildSingleFrameSide failed: %v", err)
		}

		rawJSON, err := json.Marshal(side)
		if err != nil {
			t.Fatalf("json.Marshal failed: %v", err)
		}

		var decoded map[string]any
		if err := json.Unmarshal(rawJSON, &decoded); err != nil {
			t.Fatalf("json.Unmarshal failed: %v", err)
		}

		commHead := decoded["commHead"].(map[string]any)
		if _, ok := commHead["segments"].([]any); !ok {
			t.Fatalf("expected commHead.segments to be JSON array, got %#v", commHead["segments"])
		}
		sessHead := decoded["sessionHead"].(map[string]any)
		if fields, ok := sessHead["fields"].([]any); !ok || len(fields) != 0 {
			t.Fatalf("expected sessionHead.fields to be empty JSON array [], got %#v", sessHead["fields"])
		}
		extHead := decoded["extendHead"].(map[string]any)
		if items, ok := extHead["items"].([]any); !ok || len(items) != 0 {
			t.Fatalf("expected extendHead.items to be empty JSON array [], got %#v", extHead["items"])
		}
		payload := decoded["payload"].(map[string]any)
		if _, ok := payload["rawFrameHexLines"].([]any); !ok {
			t.Fatalf("expected payload.rawFrameHexLines to be JSON array, got %#v", payload["rawFrameHexLines"])
		}
	})

	t.Run("short comm head (<24B) and empty raw bytes still serialize segments and hex lines as []", func(t *testing.T) {
		side, err := BuildSingleFrameSideForProduct(0, []byte{1, 2, 3}, false, false, false, 1, nil)
		if err == nil && side != nil {
			rawJSON, marshalErr := json.Marshal(side)
			if marshalErr != nil {
				t.Fatalf("json.Marshal failed: %v", marshalErr)
			}
			var decoded map[string]any
			if err := json.Unmarshal(rawJSON, &decoded); err != nil {
				t.Fatalf("json.Unmarshal failed: %v", err)
			}
			commHead := decoded["commHead"].(map[string]any)
			if _, ok := commHead["segments"].([]any); !ok {
				t.Fatalf("expected commHead.segments to be JSON array, got %#v", commHead["segments"])
			}
		}

		lines := build16BAlignedHexLines(nil, 0, 0)
		if lines == nil {
			t.Fatalf("expected non-nil slice from build16BAlignedHexLines(nil)")
		}
		b, err := json.Marshal(lines)
		if err != nil {
			t.Fatalf("json.Marshal(lines) failed: %v", err)
		}
		if string(b) != "[]" {
			t.Fatalf("expected JSON \"[]\", got %s", string(b))
		}
	})
}

func TestBuildPacketAnatomy_MngHandshakeAndControlFrames(t *testing.T) {
	t.Run("RPC_MNG_HEAD_S 112B handshake frame sets MNG headKind and MNG_RAW status", func(t *testing.T) {
		mngSess := make([]byte, 88)
		binary.BigEndian.PutUint16(mngSess[0:2], crosrpc.MngRoleServer)
		binary.BigEndian.PutUint16(mngSess[2:4], crosrpc.MngAuthorizeConn)
		binary.BigEndian.PutUint32(mngSess[4:8], 0) // bRspResult = false
		copy(mngSess[8:72], []byte("WALST\x00"))
		binary.BigEndian.PutUint32(mngSess[72:76], 0)
		binary.BigEndian.PutUint32(mngSess[76:80], 1)
		mngSess[80] = 1
		mngSess[81] = 2
		mngSess[82] = 3

		comm := crosrpc.CommHead{
			TransportProto: crosrpc.TransportTCP,
			SNO:            0,
			Length:         88,
			HeadLen:        88,
			MsgType:        crosrpc.MsgTypeMng,
			IsPacked:       0,
		}
		copy(comm.Magic[:], []byte(crosrpc.MagicPrefix))
		rawMng := append(comm.Marshal(), mngSess...)

		rec := &models.RpcRecord{
			ID:           278,
			SessionID:    26,
			Direction:    models.RpcDirIngress,
			ExchangeType: models.ExchangeMng,
			RawReqPacket: rawMng,
		}
		dto, err := BuildPacketAnatomy(rec, nil)
		if err != nil {
			t.Fatalf("BuildPacketAnatomy failed: %v", err)
		}
		if dto.ReqSide == nil || dto.RspSide != nil {
			t.Fatalf("expected ReqSide non-nil and RspSide nil, got req=%v rsp=%v", dto.ReqSide != nil, dto.RspSide != nil)
		}
		if dto.ReqSide.CommHead.MsgTypeName != "RPC_MSG_TYPE_MNG" {
			t.Fatalf("expected MsgTypeName=RPC_MSG_TYPE_MNG, got %q", dto.ReqSide.CommHead.MsgTypeName)
		}
		sh := dto.ReqSide.SessionHead
		if sh.HeadKind != "MNG" {
			t.Fatalf("expected HeadKind=MNG, got %q", sh.HeadKind)
		}
		if sh.DetectedVersion != "RPC_MNG_HEAD_S (88B)" {
			t.Fatalf("expected DetectedVersion=RPC_MNG_HEAD_S (88B), got %q", sh.DetectedVersion)
		}
		if sh.ServiceName != "" || sh.Operation != "" {
			t.Fatalf("expected empty ServiceName/Operation for MNG, got %q/%q", sh.ServiceName, sh.Operation)
		}
		if sh.Mng == nil || sh.Mng.RoleName != "CROS_ROLE_SERVER" || sh.Mng.TypeName != "CROS_AUTHORIZE_CONN" || sh.Mng.ProcName != "WALST" || sh.Mng.RspResult {
			t.Fatalf("unexpected Mng summary: %+v", sh.Mng)
		}
		if len(sh.Fields) != 9 {
			t.Fatalf("expected 9 MNG fields, got %d", len(sh.Fields))
		}
		if sh.Fields[3].Name != "acProcName" || sh.Fields[3].OffsetRange != "32..95" || sh.Fields[3].Value != "WALST" {
			t.Fatalf("unexpected acProcName field: %+v", sh.Fields[3])
		}
		if dto.ReqSide.Payload.DecodeStatus != decoder.DecodeStatusMngRaw {
			t.Fatalf("expected DecodeStatus=%s, got %q", decoder.DecodeStatusMngRaw, dto.ReqSide.Payload.DecodeStatus)
		}
		if dto.ReqSide.Payload.PayloadLength != 0 {
			t.Fatalf("expected PayloadLength=0, got %d", dto.ReqSide.Payload.PayloadLength)
		}
	})

	t.Run("non-88B control frame MsgTypeDirectChanConnReq(13) sets MNG and MNG_RAW", func(t *testing.T) {
		comm := crosrpc.CommHead{
			TransportProto: crosrpc.TransportTCP,
			SNO:            55,
			Length:         32,
			HeadLen:        32,
			MsgType:        crosrpc.MsgTypeDirectChanConnReq,
			IsPacked:       0,
		}
		copy(comm.Magic[:], []byte(crosrpc.MagicPrefix))
		raw := append(comm.Marshal(), make([]byte, 32)...)

		side, err := BuildSingleFrameSideForProduct(0, raw, false, false, false, 1, nil)
		if err != nil {
			t.Fatalf("BuildSingleFrameSide failed: %v", err)
		}
		if side.CommHead.MsgTypeName != "RPC_MSG_TYPE_DIRECT_CHAN_CONN_REQ" {
			t.Fatalf("unexpected MsgTypeName: %q", side.CommHead.MsgTypeName)
		}
		if side.SessionHead.HeadKind != "MNG" {
			t.Fatalf("expected HeadKind=MNG, got %q", side.SessionHead.HeadKind)
		}
		if side.Payload.DecodeStatus != decoder.DecodeStatusMngRaw {
			t.Fatalf("expected DecodeStatus=%s, got %q", decoder.DecodeStatusMngRaw, side.Payload.DecodeStatus)
		}
	})
}
