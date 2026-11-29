package engine

import (
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"dbonthego/internal/storage"
	"dbonthego/internal/types"
)

var storeImpls = []struct {
	name string
	new  func() storage.Store
}{
	{"hash", func() storage.Store { return storage.NewHashStore() }},
	{"slice", func() storage.Store { return storage.NewSortedSliceStore() }},
	{"btree", func() storage.Store { return storage.NewBTreeStore() }},
}

func mustExec(t *testing.T, db *DB, sql string) SQLResult {
	t.Helper()
	r, err := db.Exec(sql)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return r
}

func openTest(t *testing.T) (*DB, string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "test.db")
	db, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	return db, file
}

func rowStr(row Row) string {
	var sb strings.Builder
	for _, c := range row {
		if c.Type == types.TypeI64 {
			fmt.Fprintf(&sb, "%d|", c.I64)
		} else {
			fmt.Fprintf(&sb, "%q|", c.Str)
		}
	}
	return sb.String()
}

func rowSet(rows []Row) []string {
	out := []string{}
	for _, r := range rows {
		out = append(out, rowStr(r))
	}
	sort.Strings(out)
	return out
}

func rowList(rows []Row) []string {
	out := []string{}
	for _, r := range rows {
		out = append(out, rowStr(r))
	}
	return out
}

func TestSelectBasic(t *testing.T) {
	db, _ := openTest(t)
	defer db.Close()
	mustExec(t, db, "create table t (id int64, name string, age int64, primary key (id));")
	mustExec(t, db, "insert into t values (3,'cy',20), (1,'bob',30), (2,'al',30), (-5,'zed',-1);")

	r := mustExec(t, db, "select * from t;")
	if !slices.Equal(r.Header, []string{"id", "name", "age"}) {
		t.Fatal(r.Header)
	}
	if got := rowList(r.Values); !slices.Equal(got, []string{
		`-5|"zed"|-1|`, `1|"bob"|30|`, `2|"al"|30|`, `3|"cy"|20|`}) {
		t.Fatal(got)
	}

	r = mustExec(t, db, "select name from t where age = 30;")
	if !slices.Equal(r.Header, []string{"name"}) || !slices.Equal(rowSet(r.Values), []string{`"al"|`, `"bob"|`}) {
		t.Fatal(r)
	}
	r = mustExec(t, db, "select id from t where id = 99;")
	if len(r.Values) != 0 || !slices.Equal(r.Header, []string{"id"}) {
		t.Fatal(r)
	}

	cases := []struct {
		sql  string
		want []string
	}{
		{"select id from t where id < 2;", []string{"-5|", "1|"}},
		{"select id from t where id <= 2;", []string{"-5|", "1|", "2|"}},
		{"select id from t where id > 1;", []string{"2|", "3|"}},
		{"select id from t where id >= 1;", []string{"1|", "2|", "3|"}},
		{"select id from t where age > 20 and age <= 30;", []string{"1|", "2|"}},
		{"select id from t where age >= 20 and id > 1 and name < 'd';", []string{"2|", "3|"}},
		{"select id from t where name > 'bob';", []string{"-5|", "3|"}},
		{"select id from t where name >= 'bob' and name <= 'cy';", []string{"1|", "3|"}},
		{"select id from t where name < 'bob';", []string{"2|"}},
		{"select id from t where name = 'al' and age = 31;", []string{}},
	}
	for _, c := range cases {
		r := mustExec(t, db, c.sql)
		if got := rowList(r.Values); !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v want %v", c.sql, got, c.want)
		}
	}

	for _, sql := range []string{
		"select nope from t;",
		"select id from t where nope = 1;",
		"select id from t where age = 'x';",
		"select id from t where name = 1;",
		"select id from nope;",
	} {
		if _, err := db.Exec(sql); err == nil {
			t.Errorf("%s: expected error", sql)
		}
	}
	if _, err := db.Exec("select id from t where age = 'x';"); err == nil || !strings.Contains(err.Error(), "type mismatch for column age") {
		t.Fatal(err)
	}
}

func TestExplainPlans(t *testing.T) {
	db, _ := openTest(t)
	defer db.Close()
	mustExec(t, db, "create table t (id int64, a int64, b int64, s string, primary key (id));")
	mustExec(t, db, "create table c (x int64, y int64, z string, primary key (z, y));")
	mustExec(t, db, "create table u (a int64, b string, c int64, d int64, primary key (d, b));")
	mustExec(t, db, "create index ia on t (a);")
	mustExec(t, db, "create index ib on t (b);")
	mustExec(t, db, "create index ic on u (c);")

	cases := []struct{ sql, want string }{
		{"select * from t where id = 1;", "point"},
		{"select * from t where id = 1 and a = 2;", "point"}, // rule 1 beats 2
		{"select * from t where a = 1;", "index:ia"},
		{"select * from t where b = 1 and a = 2;", "index:ia"},
		{"select * from t where a > 1 and b = 2;", "index:ib"}, // rule 2 beats 3
		{"select * from t where b > 1 and a < 2;", "index:ia"}, // first index in order
		{"select * from t where a >= 1;", "index:ia"},
		{"select * from t where id >= 1;", "pk-range"},
		{"select * from t where id > 1 and id < 9 and s = 'x';", "pk-range"},
		{"select * from t where s = 'x';", "full-scan"},
		{"select * from t;", "full-scan"},
		{"select * from t where id > 1 and a = 3;", "index:ia"}, // index beats pk-range
		// composite pk (z, y): first pk column in schema order is y
		{"select * from c where y > 3;", "pk-range"},
		{"select * from c where z > 'a';", "full-scan"},
		{"select * from c where y = 1 and z = 'a';", "point"},
		{"select * from c where y = 1;", "pk-range"},
		// u: pk (d, b); first pk column in schema order is b (column 1)
		{"select * from u where b > 'a';", "pk-range"},
		{"select * from u where d > 1;", "full-scan"},
		{"select * from u where c = 1;", "index:ic"},
		{"select * from u where d = 1 and b = 'a';", "point"},
	}
	for _, c := range cases {
		got, err := db.Explain(c.sql)
		if err != nil || got != c.want {
			t.Errorf("%s: got %q (%v) want %q", c.sql, got, err, c.want)
		}
		r := mustExec(t, db, "explain "+c.sql)
		if len(r.Header) != 1 || r.Header[0] != "plan" || string(r.Values[0][0].Str) != c.want {
			t.Errorf("explain %s: %v", c.sql, r)
		}
	}
	if _, err := db.Explain("delete from t where id = 1;"); err == nil {
		t.Error("expected error for non-select")
	}
	if _, err := db.Explain("select * from t where nope = 1;"); err == nil {
		t.Error("expected error")
	}
}

func TestCreateIndexErrors(t *testing.T) {
	db, _ := openTest(t)
	defer db.Close()
	mustExec(t, db, "create table t (id int64, a int64, primary key (id));")
	mustExec(t, db, "create index ia on t (a);")
	for _, sql := range []string{
		"create index i2 on nope (a);",
		"create index i2 on t (nope);",
		"create index ia on t (id);",
	} {
		if _, err := db.Exec(sql); err == nil {
			t.Errorf("%s: expected error", sql)
		}
	}
	if _, err := db.Exec("create index ia on t (id);"); err == nil || !strings.Contains(err.Error(), "duplicate index name") {
		t.Fatal(err)
	}
	s, _ := db.GetSchema("t")
	if len(s.Indexes) != 1 {
		t.Fatal(s.Indexes)
	}
}

func countRecords(t *testing.T, file string) int {
	t.Helper()
	l := storage.Log{FileName: file}
	if err := l.Open(); err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	n := 0
	if err := l.Replay(func(ops []storage.Op) { n++ }); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestBatchedWrites(t *testing.T) {
	db, file := openTest(t)
	defer db.Close()
	mustExec(t, db, "create table t (id int64, a int64, s string, primary key (id));")
	mustExec(t, db, "create index ia on t (a);")
	mustExec(t, db, "create index is on t (s);")

	step := func(sql string, wantRecords int, wantCount int) {
		t.Helper()
		before := countRecords(t, file)
		r, err := db.Exec(sql)
		if wantRecords < 0 {
			if err == nil {
				t.Fatalf("%s: expected error", sql)
			}
			wantRecords = 0
		} else if err != nil || r.Updated != wantCount {
			t.Fatalf("%s: %v %v", sql, r, err)
		}
		if got := countRecords(t, file) - before; got != wantRecords {
			t.Fatalf("%s: %d records, want %d", sql, got, wantRecords)
		}
	}
	step("insert into t values (1,10,'a'), (2,20,'b'), (3,30,'c');", 1, 3)
	step("insert into t values (4,1,'a'), (5,'x','y');", -1, 0)
	step("insert into t values (1,10,'a'), (2,20,'b');", 0, 0)
	step("insert into t values (1,99,'z'), (6,60,'d'), (6,61,'e');", 1, 1)
	step("update t set a = 11, s = 'q' where id = 1;", 1, 1)
	step("update t set a = 11, s = 'q' where id = 1;", 0, 0)
	step("delete from t where id = 2;", 1, 1)
	step("delete from t where id = 2;", 0, 0)
	step("create index ia2 on t (a);", 1, 0)
	if r := mustExec(t, db, "select s from t where id = 6;"); rowStr(r.Values[0]) != `"d"|` {
		t.Fatal(r)
	}
}

// ---------- randomized equivalence ----------

type tspec struct {
	name    string
	cols    []string
	types   []types.CellType
	pkNames []string // declaration order
	pkCols  []int    // column indexes, schema order
}

func (ts *tspec) createSQL() string {
	var parts []string
	for i, c := range ts.cols {
		ty := "int64"
		if ts.types[i] == types.TypeStr {
			ty = "string"
		}
		parts = append(parts, c+" "+ty)
	}
	return fmt.Sprintf("create table %s (%s, primary key (%s));", ts.name,
		strings.Join(parts, ", "), strings.Join(ts.pkNames, ", "))
}

var strDomain = []string{"", "a", "ab", "abc", "b", "ba"}

func (ts *tspec) randCell(rng *rand.Rand, i int) types.Cell {
	pk := slices.Contains(ts.pkCols, i)
	if ts.types[i] == types.TypeI64 {
		n := 4
		if pk {
			n = 6
		}
		return types.Cell{Type: types.TypeI64, I64: int64(rng.IntN(2*n+1) - n)}
	}
	d := strDomain
	if pk {
		d = strDomain[:4]
	}
	return types.Cell{Type: types.TypeStr, Str: []byte(d[rng.IntN(len(d))])}
}

func cellSQL(c types.Cell) string {
	if c.Type == types.TypeI64 {
		return fmt.Sprint(c.I64)
	}
	return "'" + string(c.Str) + "'"
}

type model struct {
	ts   *tspec
	rows map[string]Row
}

func (m *model) pkKey(row Row) string {
	var parts []types.Cell
	for _, i := range m.ts.pkCols {
		parts = append(parts, row[i])
	}
	return rowStr(parts)
}

func (m *model) filter(conds []types.Cond) []string {
	out := []string{}
	for _, row := range m.rows {
		ok := true
		for _, c := range conds {
			i := slices.Index(m.ts.cols, c.Column)
			if !holds(c.Op, cmpCell(row[i], c.Value)) {
				ok = false
			}
		}
		if ok {
			out = append(out, rowStr(row))
		}
	}
	sort.Strings(out)
	return out
}

func checkConsistency(t *testing.T, db *DB, m *model) {
	t.Helper()
	schema, err := db.GetSchema(m.ts.name)
	if err != nil {
		t.Fatal(err)
	}
	// table rows == model
	rows, err := db.selectRows(&schema, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, r := range m.rows {
		want = append(want, rowStr(r))
	}
	sort.Strings(want)
	if got := rowSet(rows); !slices.Equal(got, append([]string{}, want...)) && !(len(got) == 0 && len(want) == 0) {
		t.Fatalf("table %s differs from model: %d vs %d rows", m.ts.name, len(got), len(want))
	}
	for _, idx := range schema.Indexes {
		wantKeys := map[string]bool{}
		for _, r := range rows {
			wantKeys[string(indexKey(&schema, idx, r))] = true
		}
		P := indexPrefix(schema.Table, idx.Name)
		n := 0
		db.KV.Scan(P, prefixEnd(P), func(key, val []byte) bool {
			n++
			if !wantKeys[string(key)] || len(val) != 0 {
				t.Fatalf("index %s: unexpected entry %x", idx.Name, key)
			}
			return true
		})
		if n != len(wantKeys) {
			t.Fatalf("index %s: %d entries, want %d", idx.Name, n, len(wantKeys))
		}
	}
}

func (m *model) randConds(rng *rand.Rand) []types.Cond {
	ops := []types.CmpOp{types.OpEq, types.OpLt, types.OpLe, types.OpGt, types.OpGe}
	var conds []types.Cond
	for k := 1 + rng.IntN(3); k > 0; k-- {
		i := rng.IntN(len(m.ts.cols))
		conds = append(conds, types.Cond{Column: m.ts.cols[i], Op: ops[rng.IntN(len(ops))], Value: m.ts.randCell(rng, i)})
	}
	return conds
}

func condsSQL(conds []types.Cond) string {
	var parts []string
	for _, c := range conds {
		parts = append(parts, fmt.Sprintf("%s %s %s", c.Column, c.Op, cellSQL(c.Value)))
	}
	return strings.Join(parts, " and ")
}

func checkSelects(t *testing.T, db *DB, rng *rand.Rand, m *model, n int) {
	t.Helper()
	schema, err := db.GetSchema(m.ts.name)
	if err != nil {
		t.Fatal(err)
	}
	fs := fullScanPlan(&schema)
	for ; n > 0; n-- {
		conds := m.randConds(rng)
		// random projection
		var proj []string
		if rng.IntN(3) > 0 {
			for _, c := range m.ts.cols {
				if rng.IntN(2) == 0 {
					proj = append(proj, c)
				}
			}
		}
		sel := "*"
		idxs := []int{}
		if len(proj) > 0 {
			sel = strings.Join(proj, ", ")
			for _, p := range proj {
				idxs = append(idxs, slices.Index(m.ts.cols, p))
			}
		} else {
			for i := range m.ts.cols {
				idxs = append(idxs, i)
			}
		}
		sql := fmt.Sprintf("select %s from %s where %s;", sel, m.ts.name, condsSQL(conds))
		r, err := db.Exec(sql)
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		forced, err := db.selectRows(&schema, conds, &fs)
		if err != nil {
			t.Fatal(err)
		}
		var wantRows []Row
		for _, row := range forced {
			wantRows = append(wantRows, subsetRow(row, idxs))
		}
		got, want := rowSet(r.Values), rowSet(wantRows)
		if !slices.Equal(got, want) {
			p, _ := db.Explain(sql)
			t.Fatalf("%s (plan %s): got %d rows, forced scan %d rows", sql, p, len(got), len(want))
		}
		// reference model (full rows)
		full, err := db.selectRows(&schema, conds, nil)
		if err != nil {
			t.Fatal(err)
		}
		if g, w := rowSet(full), m.filter(conds); !slices.Equal(g, w) {
			t.Fatalf("%s: differs from model: %d vs %d", sql, len(g), len(w))
		}
	}
}

func (m *model) randOp(t *testing.T, db *DB, rng *rand.Rand) {
	ts := m.ts
	switch k := rng.IntN(10); {
	case k < 4: // multi-row insert
		var tuples []string
		count := 0
		for n := 1 + rng.IntN(4); n > 0; n-- {
			row := make(Row, len(ts.cols))
			var cs []string
			for i := range ts.cols {
				row[i] = ts.randCell(rng, i)
				cs = append(cs, cellSQL(row[i]))
			}
			tuples = append(tuples, "("+strings.Join(cs, ",")+")")
			if _, ok := m.rows[m.pkKey(row)]; !ok {
				m.rows[m.pkKey(row)] = row
				count++
			}
		}
		sql := fmt.Sprintf("insert into %s values %s;", ts.name, strings.Join(tuples, ", "))
		if r := mustExec(t, db, sql); r.Updated != count {
			t.Fatalf("%s: count %d want %d", sql, r.Updated, count)
		}
	case k < 7: // update
		row := make(Row, len(ts.cols))
		for i := range ts.cols {
			row[i] = ts.randCell(rng, i)
		}
		var sets []string
		var assigns []int
		for i := range ts.cols {
			if !slices.Contains(ts.pkCols, i) && rng.IntN(2) == 0 {
				row[i] = ts.randCell(rng, i)
				assigns = append(assigns, i)
				sets = append(sets, ts.cols[i]+" = "+cellSQL(row[i]))
			}
		}
		if len(sets) == 0 {
			return
		}
		var keys []string
		for _, name := range ts.pkNames {
			i := slices.Index(ts.cols, name)
			keys = append(keys, name+" = "+cellSQL(row[i]))
		}
		want := 0
		if old, ok := m.rows[m.pkKey(row)]; ok {
			nw := slices.Clone(old)
			for _, i := range assigns {
				nw[i] = row[i]
			}
			if rowStr(nw) != rowStr(old) {
				want = 1
			}
			m.rows[m.pkKey(row)] = nw
		}
		sql := fmt.Sprintf("update %s set %s where %s;", ts.name, strings.Join(sets, ", "), strings.Join(keys, " and "))
		if r := mustExec(t, db, sql); r.Updated != want {
			t.Fatalf("%s: count %d want %d", sql, r.Updated, want)
		}
	default: // delete
		row := make(Row, len(ts.cols))
		var keys []string
		for _, name := range ts.pkNames {
			i := slices.Index(ts.cols, name)
			row[i] = ts.randCell(rng, i)
			keys = append(keys, name+" = "+cellSQL(row[i]))
		}
		want := 0
		if _, ok := m.rows[m.pkKey(row)]; ok {
			want = 1
			delete(m.rows, m.pkKey(row))
		}
		sql := fmt.Sprintf("delete from %s where %s;", ts.name, strings.Join(keys, " and "))
		if r := mustExec(t, db, sql); r.Updated != want {
			t.Fatalf("%s: count %d want %d", sql, r.Updated, want)
		}
	}
}

func TestIndexRandomized(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	db, file := openTest(t)

	specT := &tspec{"t", []string{"id", "a", "s", "b"}, []types.CellType{types.TypeI64, types.TypeI64, types.TypeStr, types.TypeI64}, []string{"id"}, []int{0}}
	specU := &tspec{"u", []string{"a", "b", "c", "d"}, []types.CellType{types.TypeI64, types.TypeStr, types.TypeI64, types.TypeI64}, []string{"d", "b"}, []int{1, 3}}
	models := []*model{{specT, map[string]Row{}}, {specU, map[string]Row{}}}
	for _, m := range models {
		mustExec(t, db, m.ts.createSQL())
	}
	// indexes created before data
	mustExec(t, db, "create index t_a on t (a);")
	mustExec(t, db, "create index u_c on u (c);")
	mustExec(t, db, "create index u_b on u (b);")

	const total = 2400
	for i := 0; i < total; i++ {
		if i == 800 { // indexes created after data (backfill)
			mustExec(t, db, "create index t_s on t (s);")
			mustExec(t, db, "create index t_b on t (b);")
			mustExec(t, db, "create index u_a on u (a);")
			mustExec(t, db, "create index u_d on u (d);")
		}
		for _, m := range models {
			m.randOp(t, db, rng)
		}
		if i%300 == 299 {
			for _, m := range models {
				checkConsistency(t, db, m)
				checkSelects(t, db, rng, m, 150)
			}
		}
	}

	wantIdx := map[string][]Index{}
	for _, m := range models {
		s, _ := db.GetSchema(m.ts.name)
		wantIdx[m.ts.name] = s.Indexes
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	for _, impl := range storeImpls {
		t.Run("reopen-"+impl.name, func(t *testing.T) {
			db, err := OpenWithStore(file, impl.new)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			for _, m := range models {
				s, err := db.GetSchema(m.ts.name)
				if err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(s.Indexes, wantIdx[m.ts.name]) || len(s.Indexes) == 0 {
					t.Fatalf("indexes %v want %v", s.Indexes, wantIdx[m.ts.name])
				}
				checkConsistency(t, db, m)
				checkSelects(t, db, rng, m, 100)
			}
		})
	}
}

func TestSQLMaintainsIndexes(t *testing.T) {
	db, _ := openTest(t)
	defer db.Close()
	mustExec(t, db, "create table t (id int64, a int64, primary key (id));")
	mustExec(t, db, "create index ia on t (a);")
	mk := func(id, a int64) Row {
		return Row{{Type: types.TypeI64, I64: id}, {Type: types.TypeI64, I64: a}}
	}
	for _, c := range []struct {
		sql  string
		want int
	}{
		{"insert into t values (1, 5);", 1},
		{"update t set a = 6 where id = 1;", 1},
		{"insert into t values (2, 7);", 1},
		{"update t set a = 8 where id = 2;", 1},
		{"update t set a = 8 where id = 3;", 0},
		{"delete from t where id = 1;", 1},
	} {
		if r := mustExec(t, db, c.sql); r.Updated != c.want {
			t.Fatalf("%s: updated %d, want %d", c.sql, r.Updated, c.want)
		}
	}
	r := mustExec(t, db, "select id from t where a = 8;")
	if len(r.Values) != 1 || r.Values[0][0].I64 != 2 {
		t.Fatal(r)
	}
	m := &model{&tspec{"t", []string{"id", "a"}, []types.CellType{types.TypeI64, types.TypeI64}, []string{"id"}, []int{0}}, map[string]Row{}}
	m.rows["x"] = mk(2, 8)
	checkConsistency(t, db, m)
}
