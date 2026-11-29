// Package dbonthego is a small relational database: SQL and a Go API on top of
// a log-structured key-value store with pluggable in-memory indexes.
package dbonthego

import (
	"dbonthego/internal/engine"
	"dbonthego/internal/sql"
	"dbonthego/internal/storage"
	"dbonthego/internal/types"
)

// DB is an open database. Its KV field gives access to the key-value layer.
type DB = engine.DB

// SQLResult is the outcome of a statement: affected row count, or header and rows for a SELECT.
type SQLResult = engine.SQLResult

// Schema describes a table: its columns, primary key and secondary indexes.
type Schema = engine.Schema

// Index is a single-column secondary index.
type Index = engine.Index

// Row is one table row, one Cell per column.
type Row = engine.Row

// Cell is a typed value (int64 or string).
type Cell = types.Cell

// CellType is the type of a Cell.
type CellType = types.CellType

// Column is a named, typed table column.
type Column = types.Column

// Cond is a comparison between a column and a value, used in WHERE clauses.
type Cond = types.Cond

// CmpOp is a comparison operator.
type CmpOp = types.CmpOp

// NamedCell is a column assignment (SET column = value) for UpdateRow.
type NamedCell = sql.NamedCell

// Store is the in-memory index of the key-value layer.
type Store = storage.Store

// KV is the log-structured key-value layer under a DB.
type KV = storage.KV

// Op is one mutation of an atomic KV batch.
type Op = storage.Op

// Cell types.
const (
	TypeI64 = types.TypeI64 // 64-bit integer
	TypeStr = types.TypeStr // byte string
)

// Comparison operators.
const (
	OpEq = types.OpEq // =
	OpLt = types.OpLt // <
	OpLe = types.OpLe // <=
	OpGt = types.OpGt // >
	OpGe = types.OpGe // >=
)

// Open opens or creates the database stored in fileName, using the B+tree store.
func Open(fileName string) (*DB, error) { return engine.Open(fileName) }

// OpenWithStore is like Open with a chosen store implementation.
func OpenWithStore(fileName string, newStore func() Store) (*DB, error) {
	return engine.OpenWithStore(fileName, newStore)
}

// NewNamedCell builds a SET assignment for UpdateRow.
func NewNamedCell(column string, value Cell) NamedCell { return engine.NewNamedCell(column, value) }

// NewBTreeStore returns an empty B+tree store.
func NewBTreeStore() Store { return storage.NewBTreeStore() }

// NewHashStore returns an empty hash store.
func NewHashStore() Store { return storage.NewHashStore() }

// NewSortedSliceStore returns an empty sorted-slice store.
func NewSortedSliceStore() Store { return storage.NewSortedSliceStore() }
