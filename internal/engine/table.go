// Package engine implements tables, secondary indexes, the query planner and
// statement execution on top of the key-value layer.
package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"

	"dbonthego/internal/sql"
	"dbonthego/internal/storage"
	"dbonthego/internal/types"
)

// DB is an open database. KV gives access to the key-value layer.
type DB struct {
	KV     storage.KV
	tables map[string]Schema
}

// Open opens the underlying KV and resets the schema cache.
func (db *DB) Open() error {
	db.tables = map[string]Schema{}
	return db.KV.Open()
}

// OpenWithStore opens a DB backed by the given store implementation
// (for benchmarks and tests).
func OpenWithStore(fileName string, newStore func() storage.Store) (*DB, error) {
	db := &DB{KV: storage.NewKV(fileName, newStore)}
	if err := db.Open(); err != nil {
		return nil, err
	}
	return db, nil
}

// Open opens or creates the database stored in fileName, using the B+tree store.
func Open(fileName string) (*DB, error) {
	db := &DB{KV: storage.NewKV(fileName, nil)}
	if err := db.Open(); err != nil {
		return nil, err
	}
	return db, nil
}

// Exec parses and runs one SQL statement.
func (db *DB) Exec(query string) (SQLResult, error) {
	p := sql.NewParser(query)
	stmt, err := p.ParseStmt()
	if err != nil {
		return SQLResult{}, err
	}
	if !p.IsEnd() {
		return SQLResult{}, errors.New("trailing garbage")
	}
	return db.ExecStmt(stmt)
}

// Close closes the database.
func (db *DB) Close() error { return db.KV.Close() }

// Select fills the non-primary-key cells of row from the stored row with the
// same primary key, and reports whether it exists.
func (db *DB) Select(schema *Schema, row Row) (ok bool, err error) {
	key := row.EncodeKey(schema)
	val, ok, err := db.KV.Get(key)

	if err != nil || !ok {
		return ok, err
	}

	if err = row.DecodeVal(schema, val); err != nil {
		return false, err
	}

	return true, nil
}

// Delete removes the row with the same primary key as row, together with its
// index entries, and reports whether it existed.
func (db *DB) Delete(schema *Schema, row Row) (deleted bool, err error) {
	old := schema.NewRow()
	copy(old, row)
	ok, err := db.Select(schema, old)
	if err != nil || !ok {
		return false, err
	}
	return true, db.KV.Apply(deleteOps(schema, old))
}

// SQLResult is the outcome of a statement: Updated is the affected row count;
// Header and Values are set for SELECT and EXPLAIN.
type SQLResult struct {
	Updated int
	Header  []string
	Values  []Row
}

// ExecStmt runs a statement produced by the SQL parser.
func (db *DB) ExecStmt(stmt interface{}) (r SQLResult, err error) {
	switch ptr := stmt.(type) {
	case *sql.StmtCreateTable:
		err = db.execCreateTable(ptr)
	case *sql.StmtSelect:
		r.Header, r.Values, err = db.execSelect(ptr)
	case *sql.StmtInsert:
		r.Updated, err = db.execInsert(ptr)
	case *sql.StmtUpdate:
		r.Updated, err = db.execUpdate(ptr)
	case *sql.StmtDelete:
		r.Updated, err = db.execDelete(ptr)
	case *sql.StmtCreateIndex:
		err = db.execCreateIndex(ptr)
	case *sql.StmtExplain:
		var p plan
		if p, err = db.explainSelect(ptr.Sel); err == nil {
			r.Header = []string{"plan"}
			r.Values = []Row{{{Type: types.TypeStr, Str: []byte(p.String())}}}
		}
	default:
		panic("unreachable")
	}
	return
}

func (db *DB) execCreateTable(stmt *sql.StmtCreateTable) (err error) {
	if _, err := db.GetSchema(stmt.Table); err == nil {
		return errors.New("duplicate table name")
	}

	schema := Schema{
		Table: stmt.Table,
		Cols:  stmt.Cols,
	}
	if schema.PKey, err = lookupColumns(stmt.Cols, stmt.PKey); err != nil {
		return err
	}

	val, err := json.Marshal(schema)
	check(err == nil)
	if _, err = db.KV.Set([]byte("@schema_"+stmt.Table), val); err != nil {
		return err
	}

	db.tables[schema.Table] = schema
	return nil
}

// GetSchema returns the schema of table, loading it from the KV if needed.
func (db *DB) GetSchema(table string) (Schema, error) {
	schema, ok := db.tables[table]
	if !ok {
		val, ok, err := db.KV.Get([]byte("@schema_" + table))
		if err == nil && ok {
			err = json.Unmarshal(val, &schema)
		}
		if err != nil {
			return Schema{}, err
		}
		if !ok {
			return Schema{}, errors.New("table is not found")
		}
		db.tables[table] = schema
	}
	return schema, nil
}

func lookupColumns(cols []types.Column, names []string) (indices []int, err error) {
	for _, name := range names {
		idx := slices.IndexFunc(cols, func(col types.Column) bool {
			return col.Name == name
		})
		if idx < 0 {
			return nil, errors.New("column is not found")
		}
		indices = append(indices, idx)
	}
	return
}

func makePKey(schema *Schema, pkey []types.Cond) (Row, error) {
	if len(schema.PKey) != len(pkey) {
		return nil, errors.New("not primary key")
	}
	row := schema.NewRow()
	for _, idx1 := range schema.PKey {
		col := schema.Cols[idx1]
		idx2 := slices.IndexFunc(pkey, func(expr types.Cond) bool {
			return expr.Column == col.Name && expr.Value.Type == col.Type
		})
		if idx2 < 0 {
			return nil, errors.New("not primary key")
		}
		row[idx1] = pkey[idx2].Value
	}
	return row, nil
}

func subsetRow(row Row, indices []int) (out Row) {
	for _, idx := range indices {
		out = append(out, row[idx])
	}
	return
}

func (db *DB) execInsert(stmt *sql.StmtInsert) (int, error) {
	schema, err := db.GetSchema(stmt.Table)
	if err != nil {
		return 0, err
	}
	rows := make([]Row, len(stmt.Rows))
	for i, values := range stmt.Rows {
		rows[i] = values
	}
	return db.insertRows(&schema, rows)
}

// insertRows validates every row, skips rows whose pk already exists (in the
// store or earlier in the same call) and writes the rest in one batch.
func (db *DB) insertRows(schema *Schema, rows []Row) (int, error) {
	for _, values := range rows {
		if len(schema.Cols) != len(values) {
			return 0, errors.New("schema mismatch")
		}
		for i := range schema.Cols {
			if schema.Cols[i].Type != values[i].Type {
				return 0, errors.New("schema mismatch")
			}
		}
	}
	var ops []storage.Op
	seen := map[string]bool{}
	count := 0
	for _, row := range rows {
		key := row.EncodeKey(schema)
		if seen[string(key)] {
			continue
		}
		seen[string(key)] = true
		if _, ok, err := db.KV.Get(key); err != nil {
			return 0, err
		} else if ok {
			continue
		}
		ops = append(ops, storage.Op{Key: key, Val: row.EncodeVal(schema)})
		for _, idx := range schema.Indexes {
			ops = append(ops, storage.Op{Key: indexKey(schema, idx, row), Val: []byte{}})
		}
		count++
	}
	if err := db.KV.Apply(ops); err != nil {
		return 0, err
	}
	return count, nil
}

// updateRow writes newRow over oldRow (same pk) and fixes the index entries,
// in one batch. It writes nothing if the encoded value is unchanged.
func (db *DB) updateRow(schema *Schema, oldRow, newRow Row) (bool, error) {
	val := newRow.EncodeVal(schema)
	if bytes.Equal(val, oldRow.EncodeVal(schema)) {
		return false, nil
	}
	var ops []storage.Op
	for _, idx := range schema.Indexes {
		if cmpCell(oldRow[idx.Col], newRow[idx.Col]) != 0 {
			ops = append(ops,
				storage.Op{Key: indexKey(schema, idx, oldRow), Deleted: true},
				storage.Op{Key: indexKey(schema, idx, newRow), Val: []byte{}})
		}
	}
	ops = append(ops, storage.Op{Key: newRow.EncodeKey(schema), Val: val})
	return true, db.KV.Apply(ops)
}

func deleteOps(schema *Schema, old Row) []storage.Op {
	ops := []storage.Op{{Key: old.EncodeKey(schema), Deleted: true}}
	for _, idx := range schema.Indexes {
		ops = append(ops, storage.Op{Key: indexKey(schema, idx, old), Deleted: true})
	}
	return ops
}

func fillNonPKey(schema *Schema, updates []sql.NamedCell, out Row) error {
	for _, expr := range updates {
		idx := slices.IndexFunc(schema.Cols, func(col types.Column) bool {
			return col.Name == expr.Column && col.Type == expr.Value.Type
		})
		if idx < 0 || slices.Contains(schema.PKey, idx) {
			return errors.New("cannot update column")
		}
		out[idx] = expr.Value
	}
	return nil
}

func (db *DB) execUpdate(stmt *sql.StmtUpdate) (count int, err error) {
	schema, err := db.GetSchema(stmt.Table)
	if err != nil {
		return 0, err
	}

	row, err := makePKey(&schema, stmt.Keys)
	if err != nil {
		return 0, err
	}
	if ok, err := db.Select(&schema, row); err != nil || !ok {
		return 0, err
	}

	// SET replaces whole cells, so a shallow copy is enough.
	old := slices.Clone(row)
	if err = fillNonPKey(&schema, stmt.Value, row); err != nil {
		return 0, err
	}
	updated, err := db.updateRow(&schema, old, row)
	if err != nil {
		return 0, err
	}
	if updated {
		count++
	}
	return count, nil
}

func (db *DB) execDelete(stmt *sql.StmtDelete) (count int, err error) {
	schema, err := db.GetSchema(stmt.Table)
	if err != nil {
		return 0, err
	}

	row, err := makePKey(&schema, stmt.Keys)
	if err != nil {
		return 0, err
	}

	deleted, err := db.Delete(&schema, row)
	if err != nil {
		return 0, err
	}
	if deleted {
		count++
	}
	return count, nil
}

func (db *DB) execCreateIndex(stmt *sql.StmtCreateIndex) error {
	schema, err := db.GetSchema(stmt.Table)
	if err != nil {
		return err
	}
	col := slices.IndexFunc(schema.Cols, func(c types.Column) bool { return c.Name == stmt.Col })
	if col < 0 {
		return errors.New("column is not found")
	}
	if slices.ContainsFunc(schema.Indexes, func(i Index) bool { return i.Name == stmt.Name }) {
		return errors.New("duplicate index name")
	}
	idx := Index{Name: stmt.Name, Col: col}
	newSchema := schema
	newSchema.Indexes = append(slices.Clone(schema.Indexes), idx)

	var ops []storage.Op
	var scanErr error
	prefix := rowPrefix(schema.Table)
	db.KV.Scan(prefix, prefixEnd(prefix), func(key, val []byte) bool {
		row := schema.NewRow()
		if scanErr = row.DecodeKey(&schema, key); scanErr != nil {
			return false
		}
		if scanErr = row.DecodeVal(&schema, val); scanErr != nil {
			return false
		}
		ops = append(ops, storage.Op{Key: indexKey(&newSchema, idx, row), Val: []byte{}})
		return true
	})
	if scanErr != nil {
		return scanErr
	}
	js, err := json.Marshal(newSchema)
	check(err == nil)
	ops = append(ops, storage.Op{Key: []byte("@schema_" + schema.Table), Val: js})
	if err := db.KV.Apply(ops); err != nil {
		return err
	}
	db.tables[schema.Table] = newSchema
	return nil
}
