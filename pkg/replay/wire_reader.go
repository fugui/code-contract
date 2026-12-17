package replay

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// ReadInt32Field extracts a varint int32 field from protobuf wire bytes without dynamicpb.
func ReadInt32Field(wire []byte, targetFieldNum uint32) (int32, bool, error) {
	if targetFieldNum == 0 {
		return 0, false, errors.New("replay: targetFieldNum must be > 0")
	}
	pos := 0
	for pos < len(wire) {
		tag, n := binary.Uvarint(wire[pos:])
		if n <= 0 {
			return 0, false, errors.New("replay: invalid protobuf varint tag")
		}
		pos += n
		fieldNum := uint32(tag >> 3)
		wireType := tag & 0x7
		switch wireType {
		case 0: // varint
			val, vn := binary.Uvarint(wire[pos:])
			if vn <= 0 {
				return 0, false, errors.New("replay: truncated protobuf varint value")
			}
			pos += vn
			if fieldNum == targetFieldNum {
				return int32(val), true, nil
			}
		case 1: // 64-bit
			if pos+8 > len(wire) {
				return 0, false, errors.New("replay: truncated protobuf fixed64")
			}
			pos += 8
		case 2: // length-delimited
			l, ln := binary.Uvarint(wire[pos:])
			if ln <= 0 || pos+ln+int(l) > len(wire) {
				return 0, false, errors.New("replay: truncated protobuf length-delimited field")
			}
			pos += ln + int(l)
		case 5: // 32-bit
			if pos+4 > len(wire) {
				return 0, false, errors.New("replay: truncated protobuf fixed32")
			}
			pos += 4
		default:
			return 0, false, fmt.Errorf("replay: unsupported protobuf wire type %d", wireType)
		}
	}
	return 0, false, nil
}

// ReadActionIDFromRequest reads actionId from SCGetActionResultA request payload using explicit fieldNum
// or checking candidate varint fields (1, 2, 3) when fieldNum == 0.
func ReadActionIDFromRequest(wire []byte, fieldNum uint32) (int32, bool, error) {
	if fieldNum > 0 {
		return ReadInt32Field(wire, fieldNum)
	}
	for _, cand := range []uint32{1, 2, 3} {
		val, ok, err := ReadInt32Field(wire, cand)
		if err != nil {
			return 0, false, err
		}
		if ok {
			return val, true, nil
		}
	}
	return 0, false, nil
}
