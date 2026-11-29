package storage

import (
	"encoding/binary"
	"errors"
	"hash/crc32"
)

// Op is one mutation of a batch. For a deleted op, Val is ignored.
type Op struct {
	Key, Val []byte
	Deleted  bool
}

// ErrBadSum is returned when a log record fails its checksum.
var ErrBadSum = errors.New("bad checksum")

var errBadRecord = errors.New("malformed record")

const (
	recHeaderLen = 4 + 4 // crc32 + payload_len
	opHeaderLen  = 4 + 4 + 1
)

// encodeRecord encodes a batch as one log record:
//
//	[crc32 u32][payload_len u32][n_ops u32]{[klen u32][vlen u32][deleted u8][key][val]}*
//
// The CRC (IEEE, little-endian) covers payload_len and the payload.
func encodeRecord(ops []Op) []byte {
	size := recHeaderLen + 4
	for _, op := range ops {
		size += opHeaderLen + len(op.Key)
		if !op.Deleted {
			size += len(op.Val)
		}
	}
	data := make([]byte, size)
	binary.LittleEndian.PutUint32(data[4:8], uint32(size-recHeaderLen))
	binary.LittleEndian.PutUint32(data[8:12], uint32(len(ops)))
	pos := recHeaderLen + 4
	for _, op := range ops {
		binary.LittleEndian.PutUint32(data[pos:], uint32(len(op.Key)))
		if op.Deleted {
			data[pos+8] = 1
		} else {
			binary.LittleEndian.PutUint32(data[pos+4:], uint32(len(op.Val)))
		}
		pos += opHeaderLen
		pos += copy(data[pos:], op.Key)
		if !op.Deleted {
			pos += copy(data[pos:], op.Val)
		}
	}
	binary.LittleEndian.PutUint32(data[0:4], crc32.ChecksumIEEE(data[4:]))
	return data
}

// checkRecord verifies the CRC of a record given its header and payload.
func checkRecord(header [recHeaderLen]byte, payload []byte) error {
	sum := crc32.Update(crc32.ChecksumIEEE(header[4:]), crc32.IEEETable, payload)
	if sum != binary.LittleEndian.Uint32(header[0:4]) {
		return ErrBadSum
	}
	return nil
}

// decodePayload parses a payload; it must be consumed exactly.
// Returned keys and values alias payload.
func decodePayload(payload []byte) ([]Op, error) {
	if len(payload) < 4 {
		return nil, errBadRecord
	}
	n := uint64(binary.LittleEndian.Uint32(payload))
	rest := payload[4:]
	if n*opHeaderLen > uint64(len(rest)) {
		return nil, errBadRecord
	}
	ops := make([]Op, 0, n)
	for i := uint64(0); i < n; i++ {
		if len(rest) < opHeaderLen {
			return nil, errBadRecord
		}
		klen := uint64(binary.LittleEndian.Uint32(rest[0:4]))
		vlen := uint64(binary.LittleEndian.Uint32(rest[4:8]))
		deleted := rest[8]
		if deleted > 1 || (deleted == 1 && vlen != 0) {
			return nil, errBadRecord
		}
		rest = rest[opHeaderLen:]
		if klen+vlen > uint64(len(rest)) {
			return nil, errBadRecord
		}
		op := Op{Key: rest[:klen], Deleted: deleted == 1}
		if !op.Deleted {
			op.Val = rest[klen : klen+vlen]
		}
		ops = append(ops, op)
		rest = rest[klen+vlen:]
	}
	if len(rest) != 0 {
		return nil, errBadRecord
	}
	return ops, nil
}
