package sql

import (
	"reflect"
	"testing"

	"dbonthego/internal/types"
)

func i64(v int64) types.Cell  { return types.Cell{Type: types.TypeI64, I64: v} }
func str(s string) types.Cell { return types.Cell{Type: types.TypeStr, Str: []byte(s)} }

func parseOne(sql string) (interface{}, error) {
	p := NewParser(sql)
	stmt, err := p.ParseStmt()
	if err == nil && !p.IsEnd() {
		return nil, errTrailing
	}
	return stmt, err
}

type trailingErr struct{}

func (trailingErr) Error() string { return "trailing garbage" }

var errTrailing = trailingErr{}

func TestParseOK(t *testing.T) {
	tests := []struct {
		sql  string
		want interface{}
	}{
		{"SELECT * FROM t;", &StmtSelect{Table: "t"}},
		{"select a, b from t;", &StmtSelect{Table: "t", Cols: []string{"a", "b"}}},
		{"SELECT a FROM t WHERE a = 1;", &StmtSelect{Table: "t", Cols: []string{"a"}, Conds: []types.Cond{{Column: "a", Op: types.OpEq, Value: i64(1)}}}},
		{"SELECT a FROM t WHERE a < 1;", &StmtSelect{Table: "t", Cols: []string{"a"}, Conds: []types.Cond{{Column: "a", Op: types.OpLt, Value: i64(1)}}}},
		{"SELECT a FROM t WHERE a<=3;", &StmtSelect{Table: "t", Cols: []string{"a"}, Conds: []types.Cond{{Column: "a", Op: types.OpLe, Value: i64(3)}}}},
		{"SELECT a FROM t WHERE a>2;", &StmtSelect{Table: "t", Cols: []string{"a"}, Conds: []types.Cond{{Column: "a", Op: types.OpGt, Value: i64(2)}}}},
		{"SELECT a FROM t WHERE a>=-5;", &StmtSelect{Table: "t", Cols: []string{"a"}, Conds: []types.Cond{{Column: "a", Op: types.OpGe, Value: i64(-5)}}}},
		{"SELECT a FROM t WHERE a<'x';", &StmtSelect{Table: "t", Cols: []string{"a"}, Conds: []types.Cond{{Column: "a", Op: types.OpLt, Value: str("x")}}}},
		{"select * from t where a >= 1 and b < 'z' AND c = \"q\";", &StmtSelect{Table: "t", Conds: []types.Cond{
			{Column: "a", Op: types.OpGe, Value: i64(1)}, {Column: "b", Op: types.OpLt, Value: str("z")}, {Column: "c", Op: types.OpEq, Value: str("q")}}}},
		{"INSERT INTO t VALUES (1, 'a');", &StmtInsert{Table: "t", Rows: [][]types.Cell{{i64(1), str("a")}}}},
		{"insert into t values (1,'a'), (-2,'b'), (3, \"c\");", &StmtInsert{Table: "t", Rows: [][]types.Cell{
			{i64(1), str("a")}, {i64(-2), str("b")}, {i64(3), str("c")}}}},
		{"CREATE INDEX idx_age ON t (age);", &StmtCreateIndex{Name: "idx_age", Table: "t", Col: "age"}},
		{"create index i on t(a);", &StmtCreateIndex{Name: "i", Table: "t", Col: "a"}},
		{"CREATE TABLE t (id int64, name string, PRIMARY KEY (id));", &StmtCreateTable{
			Table: "t", Cols: []types.Column{{Name: "id", Type: types.TypeI64}, {Name: "name", Type: types.TypeStr}}, PKey: []string{"id"}}},
		{"EXPLAIN SELECT name FROM t WHERE age = 30;", &StmtExplain{Sel: &StmtSelect{
			Table: "t", Cols: []string{"name"}, Conds: []types.Cond{{Column: "age", Op: types.OpEq, Value: i64(30)}}}}},
		{"UPDATE t SET a = 1, b = 'x' WHERE id = 1;", &StmtUpdate{Table: "t",
			Keys:  []types.Cond{{Column: "id", Op: types.OpEq, Value: i64(1)}},
			Value: []NamedCell{{"a", i64(1)}, {"b", str("x")}}}},
		{"DELETE FROM t WHERE id = 1 AND k = 'z';", &StmtDelete{Table: "t",
			Keys: []types.Cond{{Column: "id", Op: types.OpEq, Value: i64(1)}, {Column: "k", Op: types.OpEq, Value: str("z")}}}},
	}
	for _, tc := range tests {
		got, err := parseOne(tc.sql)
		if err != nil {
			t.Errorf("%q: unexpected error %v", tc.sql, err)
			continue
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%q:\n got  %#v\n want %#v", tc.sql, got, tc.want)
		}
	}
}

func TestParseErrors(t *testing.T) {
	for _, sql := range []string{
		"UPDATE t SET a = 1 WHERE id < 1;",
		"DELETE FROM t WHERE id >= 1;",
		"DELETE FROM t;",
		"SELECT FROM t;",
		"SELECT * , a FROM t;",
		"SELECT a, * FROM t;",
		"SELECT a FROM t WHERE ;",
		"CREATE INDEX i ON t (a, b);",
		"EXPLAIN INSERT INTO t VALUES (1);",
		"SELECT a FROM t",
		"SELECT a FROM t WHERE a = 1",
		"INSERT INTO t VALUES (1)",
		"INSERT INTO t VALUES (1),;",
		"SELECT a FROM t WHERE a ! 1;",
		"SELECT a FROM t; garbage",
	} {
		if _, err := parseOne(sql); err == nil {
			t.Errorf("%q: expected error", sql)
		}
	}
}
