package engine

import (
	"bytes"
	"errors"
	"slices"

	"dbonthego/internal/sql"
	"dbonthego/internal/types"
)

// indexKey builds the index entry key:
// indexPrefix + keyenc(indexed col) + keyenc(pk cols in schema order).
func indexKey(schema *Schema, idx Index, row Row) []byte {
	key := indexPrefix(schema.Table, idx.Name)
	key = row[idx.Col].EncodeKey(key)
	for i, cell := range row {
		if slices.Contains(schema.PKey, i) {
			key = cell.EncodeKey(key)
		}
	}
	return key
}

// cmpCell compares two cells of the same type: ints numerically, strings bytewise.
func cmpCell(a, b types.Cell) int {
	if a.Type == types.TypeI64 {
		switch {
		case a.I64 < b.I64:
			return -1
		case a.I64 > b.I64:
			return 1
		}
		return 0
	}
	return bytes.Compare(a.Str, b.Str)
}

func holds(op types.CmpOp, c int) bool {
	switch op {
	case types.OpEq:
		return c == 0
	case types.OpLt:
		return c < 0
	case types.OpLe:
		return c <= 0
	case types.OpGt:
		return c > 0
	case types.OpGe:
		return c >= 0
	}
	return false
}

// plan is an access path chosen by planSelect.
type plan struct {
	kind       string // "point", "index", "pk-range", "full-scan"
	index      string
	col        int    // indexed column (kind "index")
	start, end []byte // scan range [start, end); end == nil is unbounded
	key        []byte // row key (kind "point")
}

func (p plan) String() string {
	if p.kind == "index" {
		return "index:" + p.index
	}
	return p.kind
}

func fullScanPlan(schema *Schema) plan {
	p := rowPrefix(schema.Table)
	return plan{kind: "full-scan", start: p, end: prefixEnd(p)}
}

// condRange returns the scan range [start, end) of one condition, where P is
// the prefix of the keyspace and the cell encoding follows it.
func condRange(P []byte, c types.Cond) (start, end []byte) {
	E := c.Value.EncodeKey(slices.Clone(P))
	switch c.Op {
	case types.OpEq:
		return E, prefixEnd(E)
	case types.OpGt:
		return prefixEnd(E), prefixEnd(P)
	case types.OpGe:
		return E, prefixEnd(P)
	case types.OpLt:
		return P, E
	default: // types.OpLe
		return P, prefixEnd(E)
	}
}

// colRange intersects the ranges of all conditions on column col.
func colRange(P []byte, col string, conds []types.Cond) (start, end []byte) {
	start, end = P, prefixEnd(P)
	for _, c := range conds {
		if c.Column != col {
			continue
		}
		s, e := condRange(P, c)
		if bytes.Compare(s, start) > 0 {
			start = s
		}
		if end == nil || (e != nil && bytes.Compare(e, end) < 0) {
			end = e
		}
	}
	return
}

func hasCond(conds []types.Cond, col string, eqOnly bool) bool {
	return slices.ContainsFunc(conds, func(c types.Cond) bool {
		return c.Column == col && (!eqOnly || c.Op == types.OpEq)
	})
}

// planSelect picks the access path (rule based: point lookup, secondary index, primary key range, full scan).
// The conditions must already be validated.
func planSelect(schema *Schema, conds []types.Cond) plan {
	// 1. equality on every pk column
	row := schema.NewRow()
	all := true
	for _, i := range schema.PKey {
		j := slices.IndexFunc(conds, func(c types.Cond) bool {
			return c.Column == schema.Cols[i].Name && c.Op == types.OpEq
		})
		if j < 0 {
			all = false
			break
		}
		row[i] = conds[j].Value
	}
	if all {
		return plan{kind: "point", key: row.EncodeKey(schema)}
	}
	// 2. equality on an indexed column, 3. range on an indexed column
	for _, eqOnly := range []bool{true, false} {
		for _, idx := range schema.Indexes {
			name := schema.Cols[idx.Col].Name
			if hasCond(conds, name, eqOnly) {
				s, e := colRange(indexPrefix(schema.Table, idx.Name), name, conds)
				return plan{kind: "index", index: idx.Name, col: idx.Col, start: s, end: e}
			}
		}
	}
	// 4. condition on the first pk column
	first := slices.Min(schema.PKey)
	name := schema.Cols[first].Name
	if hasCond(conds, name, false) {
		s, e := colRange(rowPrefix(schema.Table), name, conds)
		return plan{kind: "pk-range", start: s, end: e}
	}
	// 5. full scan
	return fullScanPlan(schema)
}

// checkConds validates conditions against the schema.
func checkConds(schema *Schema, conds []types.Cond) error {
	for _, c := range conds {
		i := slices.IndexFunc(schema.Cols, func(col types.Column) bool { return col.Name == c.Column })
		if i < 0 {
			return errors.New("column is not found")
		}
		if schema.Cols[i].Type != c.Value.Type {
			return errors.New("type mismatch for column " + c.Column)
		}
	}
	return nil
}

func (db *DB) explainSelect(stmt *sql.StmtSelect) (plan, error) {
	schema, err := db.GetSchema(stmt.Table)
	if err != nil {
		return plan{}, err
	}
	if _, err = lookupColumns(schema.Cols, stmt.Cols); err != nil {
		return plan{}, err
	}
	if err = checkConds(&schema, stmt.Conds); err != nil {
		return plan{}, err
	}
	return planSelect(&schema, stmt.Conds), nil
}

// Explain returns the access path chosen for a SELECT statement:
// "point", "index:<name>", "pk-range" or "full-scan".
func (db *DB) Explain(query string) (string, error) {
	p := sql.NewParser(query)
	stmt, err := p.ParseStmt()
	if err != nil {
		return "", err
	}
	if !p.IsEnd() {
		return "", errors.New("trailing garbage")
	}
	sel, ok := stmt.(*sql.StmtSelect)
	if !ok {
		return "", errors.New("not a SELECT statement")
	}
	pl, err := db.explainSelect(sel)
	if err != nil {
		return "", err
	}
	return pl.String(), nil
}

func (db *DB) execSelect(stmt *sql.StmtSelect) (header []string, out []Row, err error) {
	schema, err := db.GetSchema(stmt.Table)
	if err != nil {
		return nil, nil, err
	}
	header = stmt.Cols
	if header == nil {
		for _, c := range schema.Cols {
			header = append(header, c.Name)
		}
	}
	indices, err := lookupColumns(schema.Cols, header)
	if err != nil {
		return nil, nil, err
	}
	rows, err := db.selectRows(&schema, stmt.Conds, nil)
	if err != nil {
		return nil, nil, err
	}
	for _, row := range rows {
		out = append(out, subsetRow(row, indices))
	}
	return header, out, nil
}

// selectRows returns the full rows matching all conds, in access-path order.
// If forced is not nil it is used instead of the planner (tests use
// fullScanPlan to force a full scan).
func (db *DB) selectRows(schema *Schema, conds []types.Cond, forced *plan) ([]Row, error) {
	if err := checkConds(schema, conds); err != nil {
		return nil, err
	}
	var pl plan
	if forced != nil {
		pl = *forced
	} else {
		pl = planSelect(schema, conds)
	}
	cols := make([]int, len(conds))
	for i, c := range conds {
		cols[i] = slices.IndexFunc(schema.Cols, func(col types.Column) bool { return col.Name == c.Column })
	}
	var out []Row
	emit := func(row Row) {
		for i, c := range conds {
			if !holds(c.Op, cmpCell(row[cols[i]], c.Value)) {
				return
			}
		}
		out = append(out, row)
	}
	decode := func(key, val []byte) (Row, error) {
		row := schema.NewRow()
		if err := row.DecodeKey(schema, key); err != nil {
			return nil, err
		}
		if err := row.DecodeVal(schema, val); err != nil {
			return nil, err
		}
		return row, nil
	}

	if pl.kind == "point" {
		val, ok, err := db.KV.Get(pl.key)
		if err != nil || !ok {
			return nil, err
		}
		row, err := decode(pl.key, val)
		if err != nil {
			return nil, err
		}
		emit(row)
		return out, nil
	}

	var scanErr error
	prefix := rowPrefix(schema.Table)
	var ipre []byte
	if pl.kind == "index" {
		ipre = indexPrefix(schema.Table, pl.index)
	}
	db.KV.Scan(pl.start, pl.end, func(key, val []byte) bool {
		if pl.kind == "index" {
			cell := types.Cell{Type: schema.Cols[pl.col].Type}
			var rest []byte
			if rest, scanErr = cell.DecodeKey(key[len(ipre):]); scanErr != nil {
				return false
			}
			rowKey := append(slices.Clone(prefix), rest...)
			var ok bool
			if val, ok, scanErr = db.KV.Get(rowKey); scanErr != nil {
				return false
			} else if !ok {
				scanErr = errors.New("index entry without row")
				return false
			}
			key = rowKey
		}
		var row Row
		if row, scanErr = decode(key, val); scanErr != nil {
			return false
		}
		emit(row)
		return true
	})
	return out, scanErr
}
