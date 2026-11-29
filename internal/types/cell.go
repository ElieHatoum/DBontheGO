// Package types defines the cell, column and comparison types shared by the
// SQL parser and the engine, and the cell encodings used on disk.
package types

import (
	"encoding/binary"
	"errors"
	"slices"
)

// CellType is the type of a Cell.
type CellType uint8

// Cell types.
const (
	TypeI64 CellType = 1 // 64-bit integer
	TypeStr CellType = 2 // byte string
)

// Column is a named, typed table column.
type Column struct {
	Name string
	Type CellType
}

// Cell is a typed value: I64 is used for TypeI64, Str for TypeStr.
type Cell struct {
	Type CellType
	I64  int64
	Str  []byte
}

// Encode appends the value encoding of the cell (little-endian, strings
// length-prefixed).
func (cell *Cell) Encode(toAppend []byte) []byte {
	switch cell.Type {
	case TypeI64:
		return binary.LittleEndian.AppendUint64(toAppend, uint64(cell.I64))
	case TypeStr:
		toAppend = binary.LittleEndian.AppendUint32(toAppend, uint32(len(cell.Str)))
		return append(toAppend, cell.Str...)
	default:
		panic("unreachable")
	}
}

// Decode decodes a cell encoded with Encode and returns the remaining data.
// cell.Type must be preset.
func (cell *Cell) Decode(data []byte) (rest []byte, err error) {
	switch cell.Type {
	case TypeI64:
		if len(data) < 8 {
			return data, errors.New("expect more data")
		}
		cell.I64 = int64(binary.LittleEndian.Uint64(data[0:8]))
		return data[8:], nil
	case TypeStr:
		if len(data) < 4 {
			return data, errors.New("expect more data")
		}
		size := int(binary.LittleEndian.Uint32(data[0:4]))
		if len(data) < 4+size {
			return data, errors.New("expect more data")
		}
		cell.Str = slices.Clone(data[4 : 4+size])
		return data[4+size:], nil
	default:
		panic("unreachable")
	}
}

// EncodeKey appends the order-preserving, prefix-free key encoding of the cell.
func (cell *Cell) EncodeKey(toAppend []byte) []byte {
	switch cell.Type {
	case TypeI64:
		return binary.BigEndian.AppendUint64(toAppend, uint64(cell.I64)^(1<<63))
	case TypeStr:
		for _, b := range cell.Str {
			switch b {
			case 0x00:
				toAppend = append(toAppend, 0x01, 0x01)
			case 0x01:
				toAppend = append(toAppend, 0x01, 0x02)
			default:
				toAppend = append(toAppend, b)
			}
		}
		return append(toAppend, 0x00)
	default:
		panic("unreachable")
	}
}

// DecodeKey decodes a cell encoded with EncodeKey. cell.Type must be preset.
func (cell *Cell) DecodeKey(data []byte) (rest []byte, err error) {
	switch cell.Type {
	case TypeI64:
		if len(data) < 8 {
			return data, errors.New("expect more data")
		}
		cell.I64 = int64(binary.BigEndian.Uint64(data[0:8]) ^ (1 << 63))
		return data[8:], nil
	case TypeStr:
		out := []byte{}
		for i := 0; i < len(data); i++ {
			switch data[i] {
			case 0x00:
				cell.Str = out
				return data[i+1:], nil
			case 0x01:
				i++
				if i >= len(data) {
					return data, errors.New("expect more data")
				}
				switch data[i] {
				case 0x01:
					out = append(out, 0x00)
				case 0x02:
					out = append(out, 0x01)
				default:
					return data, errors.New("bad string escape")
				}
			default:
				out = append(out, data[i])
			}
		}
		return data, errors.New("missing string terminator")
	default:
		panic("unreachable")
	}
}

// CmpOp is a comparison operator.
type CmpOp uint8

// Comparison operators.
const (
	OpEq CmpOp = iota + 1
	OpLt
	OpLe
	OpGt
	OpGe
)

// String returns the SQL spelling of the operator.
func (op CmpOp) String() string {
	switch op {
	case OpEq:
		return "="
	case OpLt:
		return "<"
	case OpLe:
		return "<="
	case OpGt:
		return ">"
	case OpGe:
		return ">="
	}
	return "?"
}

// Cond is a comparison between a column and a value, used in WHERE clauses.
type Cond struct {
	Column string
	Op     CmpOp
	Value  Cell
}
