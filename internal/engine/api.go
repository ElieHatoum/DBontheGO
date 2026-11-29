package engine

import (
	"errors"
	"fmt"
	"slices"

	"dbonthego/internal/sql"
	"dbonthego/internal/types"
)

// The wrappers below build the same statements the SQL parser produces and
// run them through ExecStmt. They validate what the parser would otherwise
// guarantee (identifiers, column types, comparison operators).

// NewNamedCell builds a SET assignment for UpdateRow.
func NewNamedCell(column string, value types.Cell) sql.NamedCell {
	return sql.NamedCell{Column: column, Value: value}
}

// CreateTable creates a table; pkey names the primary key columns.
func (db *DB) CreateTable(name string, cols []types.Column, pkey []string) error {
	if err := checkName(name); err != nil {
		return err
	}
	for _, c := range cols {
		if err := checkName(c.Name); err != nil {
			return err
		}
		if c.Type != types.TypeI64 && c.Type != types.TypeStr {
			return fmt.Errorf("invalid type for column %q", c.Name)
		}
	}
	for _, n := range pkey {
		if err := checkName(n); err != nil {
			return err
		}
	}
	_, err := db.ExecStmt(&sql.StmtCreateTable{
		Table: name,
		Cols:  slices.Clone(cols),
		PKey:  slices.Clone(pkey),
	})
	return err
}

// InsertRow inserts one row and reports whether it was inserted (false if the
// primary key already exists).
func (db *DB) InsertRow(table string, values []types.Cell) (bool, error) {
	if err := checkName(table); err != nil {
		return false, err
	}
	r, err := db.ExecStmt(&sql.StmtInsert{Table: table, Rows: [][]types.Cell{cloneCells(values)}})
	return r.Updated == 1, err
}

// SelectValues returns the matching rows; cols == nil selects all columns.
func (db *DB) SelectValues(table string, cols []string, conds []types.Cond) ([]Row, error) {
	if err := checkName(table); err != nil {
		return nil, err
	}
	if len(cols) == 0 {
		cols = nil
	}
	for _, n := range cols {
		if err := checkName(n); err != nil {
			return nil, err
		}
	}
	if err := checkOps(conds); err != nil {
		return nil, err
	}
	r, err := db.ExecStmt(&sql.StmtSelect{Table: table, Cols: slices.Clone(cols), Conds: cloneConds(conds)})
	return r.Values, err
}

// CreateIndex creates a single-column secondary index on table.
func (db *DB) CreateIndex(name, table, col string) error {
	for _, n := range []string{name, table, col} {
		if err := checkName(n); err != nil {
			return err
		}
	}
	_, err := db.ExecStmt(&sql.StmtCreateIndex{Name: name, Table: table, Col: col})
	return err
}

// UpdateRow applies the SET assignments to the row whose primary key equals
// pkey and reports whether a row was changed.
func (db *DB) UpdateRow(table string, pkey []types.Cond, set []sql.NamedCell) (bool, error) {
	if err := checkName(table); err != nil {
		return false, err
	}
	if err := sql.CheckEqOnly(pkey); err != nil {
		return false, err
	}
	if len(set) == 0 {
		return false, errors.New("empty SET list")
	}
	value := slices.Clone(set)
	for i := range value {
		if err := checkName(value[i].Column); err != nil {
			return false, err
		}
		value[i].Value = cloneCell(value[i].Value)
	}
	r, err := db.ExecStmt(&sql.StmtUpdate{Table: table, Keys: cloneConds(pkey), Value: value})
	return r.Updated == 1, err
}

// DeleteRow deletes the row whose primary key equals pkey and reports whether
// a row was deleted.
func (db *DB) DeleteRow(table string, pkey []types.Cond) (bool, error) {
	if err := checkName(table); err != nil {
		return false, err
	}
	if err := sql.CheckEqOnly(pkey); err != nil {
		return false, err
	}
	r, err := db.ExecStmt(&sql.StmtDelete{Table: table, Keys: cloneConds(pkey)})
	return r.Updated == 1, err
}

func checkName(s string) error {
	if s == "" || !sql.IsNameStart(s[0]) {
		return fmt.Errorf("invalid name %q", s)
	}
	for i := 1; i < len(s); i++ {
		if !sql.IsNameContinue(s[i]) {
			return fmt.Errorf("invalid name %q", s)
		}
	}
	return nil
}

func checkOps(conds []types.Cond) error {
	for _, c := range conds {
		switch c.Op {
		case types.OpEq, types.OpLt, types.OpLe, types.OpGt, types.OpGe:
		default:
			return fmt.Errorf("invalid comparison operator %d", c.Op)
		}
	}
	return nil
}

func cloneCell(c types.Cell) types.Cell {
	c.Str = slices.Clone(c.Str)
	return c
}

func cloneCells(cells []types.Cell) []types.Cell {
	out := make([]types.Cell, len(cells))
	for i, c := range cells {
		out[i] = cloneCell(c)
	}
	return out
}

func cloneConds(conds []types.Cond) []types.Cond {
	if conds == nil {
		return nil
	}
	out := slices.Clone(conds)
	for i := range out {
		out[i].Value = cloneCell(out[i].Value)
	}
	return out
}
