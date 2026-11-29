package engine

import (
	"bytes"
	"errors"
	"slices"

	"dbonthego/internal/types"
)

// Schema describes a table: its columns, primary key and secondary indexes.
type Schema struct {
	Table string
	Cols  []types.Column
	PKey  []int // indexes of primary key columns

	Indexes []Index
}

// Index is a single-column secondary index.
type Index struct {
	Name string
	Col  int // column index in Schema.Cols
}

// Row is one table row, one Cell per column.
type Row []types.Cell

// NewRow returns a zeroed row with one cell per column.
func (schema *Schema) NewRow() Row {
	return make(Row, len(schema.Cols))
}

func rowPrefix(table string) []byte {
	p := append([]byte{0x01}, table...)
	return append(p, 0x00)
}

func indexPrefix(table, index string) []byte {
	p := append([]byte{0x02}, table...)
	p = append(p, 0x00)
	p = append(p, index...)
	return append(p, 0x00)
}

// prefixEnd returns the smallest key greater than every key starting with p,
// or nil if there is no such bound.
func prefixEnd(p []byte) []byte {
	end := slices.Clone(p)
	for len(end) > 0 && end[len(end)-1] == 0xFF {
		end = end[:len(end)-1]
	}
	if len(end) == 0 {
		return nil
	}
	end[len(end)-1]++
	return end
}

// EncodeKey returns the KV key of the row: the table prefix followed by the
// key encoding of the primary key cells.
func (row Row) EncodeKey(schema *Schema) (key []byte) {
	key = rowPrefix(schema.Table)
	check(len(row) == len(schema.Cols))
	for idx, value := range row {
		if slices.Contains(schema.PKey, idx) {
			check(value.Type == schema.Cols[idx].Type)
			key = row[idx].EncodeKey(key)
		}
	}

	return key
}

// EncodeVal returns the KV value of the row: the encoding of the non-primary-key cells.
func (row Row) EncodeVal(schema *Schema) (val []byte) {
	check(len(row) == len(schema.Cols))
	for idx, value := range row {
		check(value.Type == schema.Cols[idx].Type)
		if !slices.Contains(schema.PKey, idx) {
			val = row[idx].Encode(val)
		}
	}
	return val
}

// DecodeKey fills the primary key cells of row from a key made by EncodeKey.
func (row Row) DecodeKey(schema *Schema, key []byte) (err error) {
	check(len(row) == len(schema.Cols))

	prefix := rowPrefix(schema.Table)
	if !bytes.HasPrefix(key, prefix) {
		return errors.New("bad key")
	}
	key = key[len(prefix):]

	for idx, col := range schema.Cols {
		if !slices.Contains(schema.PKey, idx) {
			continue
		}
		row[idx] = types.Cell{Type: col.Type}
		if key, err = row[idx].DecodeKey(key); err != nil {
			return err
		}
	}

	if len(key) != 0 {
		return errors.New("trailing garbage")
	}

	return nil
}

// DecodeVal fills the non-primary-key cells of row from a value made by EncodeVal.
func (row Row) DecodeVal(schema *Schema, val []byte) (err error) {
	check(len(row) == len(schema.Cols))

	for idx, col := range schema.Cols {
		if slices.Contains(schema.PKey, idx) {
			continue
		}

		row[idx] = types.Cell{Type: col.Type}
		if val, err = row[idx].Decode(val); err != nil {
			return err
		}
	}

	if len(val) != 0 {
		return errors.New("trailing garbage")
	}

	return nil
}
