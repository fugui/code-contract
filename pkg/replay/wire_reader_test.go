package replay

import (
	"encoding/binary"
	"testing"
)

func TestWireReader_ExtractActionID_PureGo(t *testing.T) {
	// Field 1 = actionId (varint 1000113)
	var b1 []byte
	b1 = append(b1, 0x08) // field 1, wire type 0
	b1 = binary.AppendUvarint(b1, 1000113)

	got, ok, err := ReadInt32Field(b1, 1)
	if err != nil || !ok || got != 1000113 {
		t.Fatalf("ReadInt32Field field 1 = (%d, %v, %v), want (1000113, true, nil)", got, ok, err)
	}

	// Field 2 = actionId, with Field 1 = string header
	var b2 []byte
	b2 = append(b2, 0x0a, 0x03, 'a', 'b', 'c') // field 1 len-delimited
	b2 = append(b2, 0x10)                      // field 2, wire type 0
	b2 = binary.AppendUvarint(b2, 2000222)
	got2, ok2, err2 := ReadInt32Field(b2, 2)
	if err2 != nil || !ok2 || got2 != 2000222 {
		t.Fatalf("ReadInt32Field field 2 = (%d, %v, %v), want (2000222, true, nil)", got2, ok2, err2)
	}

	// Signed negative int32 two's complement (e.g. -5 as uint64)
	var bNeg []byte
	bNeg = append(bNeg, 0x08)
	negVal := int64(-5)
	bNeg = binary.AppendUvarint(bNeg, uint64(negVal))
	gotNeg, okNeg, errNeg := ReadInt32Field(bNeg, 1)
	if errNeg != nil || !okNeg || gotNeg != -5 {
		t.Fatalf("ReadInt32Field negative = (%d, %v, %v), want (-5, true, nil)", gotNeg, okNeg, errNeg)
	}

	// 缺省字段号 (fieldNum=0): 按候选 field 1 / 2 启发读取
	gotAuto, okAuto, errAuto := ReadActionIDFromRequest(b2, 0)
	if errAuto != nil || !okAuto || gotAuto != 2000222 {
		t.Fatalf("ReadActionIDFromRequest auto = (%d, %v, %v), want (2000222, true, nil)", gotAuto, okAuto, errAuto)
	}

	// 畸形截断帧安全报错且不 panic
	if _, _, err := ReadInt32Field([]byte{0x0a, 0x10, 0x01, 0x02}, 1); err == nil {
		t.Fatalf("expected error on truncated length-delimited field")
	}
}
