package recorder

import (
	"encoding/json"
	"testing"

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

		side, err := BuildSingleFrameSide(raw, false, false, false, 1, nil)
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
		side, err := BuildSingleFrameSide([]byte{1, 2, 3}, false, false, false, 1, nil)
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
