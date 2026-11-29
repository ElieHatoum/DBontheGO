package tests

import (
	"path/filepath"
	"reflect"
	"testing"

	. "dbonthego"
)

func i64(v int64) Cell  { return Cell{Type: TypeI64, I64: v} }
func str(s string) Cell { return Cell{Type: TypeStr, Str: []byte(s)} }

func openDB(t *testing.T, name string) *DB {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func mustExec(t *testing.T, db *DB, sql string) SQLResult {
	t.Helper()
	r, err := db.Exec(sql)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return r
}

func eqRows(t *testing.T, step string, got, want []Row) {
	t.Helper()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: got %v want %v", step, got, want)
	}
}

func setup(t *testing.T) (sqlDB, apiDB *DB) {
	sqlDB, apiDB = openDB(t, "sql.db"), openDB(t, "api.db")
	mustExec(t, sqlDB, "create table t (id int64, name string, age int64, primary key (id));")
	err := apiDB.CreateTable("t",
		[]Column{{Name: "id", Type: TypeI64}, {Name: "name", Type: TypeStr}, {Name: "age", Type: TypeI64}}, []string{"id"})
	if err != nil {
		t.Fatal(err)
	}
	return
}

func TestAPIMirrorsSQL(t *testing.T) {
	sqlDB, apiDB := setup(t)

	r := mustExec(t, sqlDB, "insert into t values (1,'bob',30), (2,'al',30);")
	ok1, err1 := apiDB.InsertRow("t", []Cell{i64(1), str("bob"), i64(30)})
	ok2, err2 := apiDB.InsertRow("t", []Cell{i64(2), str("al"), i64(30)})
	if err1 != nil || err2 != nil || !ok1 || !ok2 || r.Updated != 2 {
		t.Fatalf("insert: %v %v %v %v %d", ok1, ok2, err1, err2, r.Updated)
	}
	if ok, err := apiDB.InsertRow("t", []Cell{i64(1), str("x"), i64(1)}); ok || err != nil {
		t.Fatalf("duplicate insert: %v %v", ok, err)
	}

	check := func(step, sql string, cols []string, conds []Cond) {
		t.Helper()
		want := mustExec(t, sqlDB, sql)
		got, err := apiDB.SelectValues("t", cols, conds)
		if err != nil {
			t.Fatal(step, err)
		}
		eqRows(t, step, got, want.Values)
	}
	check("select *", "select * from t;", nil, nil)
	check("select name", "select name from t where age = 30;",
		[]string{"name"}, []Cond{{Column: "age", Op: OpEq, Value: i64(30)}})

	mustExec(t, sqlDB, "create index idx_age on t (age);")
	if err := apiDB.CreateIndex("idx_age", "t", "age"); err != nil {
		t.Fatal(err)
	}
	wantPlan, _ := sqlDB.Explain("select id from t where age >= 31;")
	plan, err := apiDB.Explain("select id from t where age >= 31;")
	if err != nil || plan != wantPlan || !contains(plan, "index:idx_age") {
		t.Fatalf("plan %q (%v), want %q", plan, err, wantPlan)
	}

	ur := mustExec(t, sqlDB, "update t set age = 31 where id = 1;")
	ok, err := apiDB.UpdateRow("t", []Cond{{Column: "id", Op: OpEq, Value: i64(1)}},
		[]NamedCell{NewNamedCell("age", i64(31))})
	if err != nil || ok != (ur.Updated == 1) || !ok {
		t.Fatalf("update: %v %v", ok, err)
	}
	ge := []Cond{{Column: "age", Op: OpGe, Value: i64(31)}}
	check("select age>=31", "select id from t where age >= 31;", []string{"id"}, ge)

	dr := mustExec(t, sqlDB, "delete from t where id = 2;")
	ok, err = apiDB.DeleteRow("t", []Cond{{Column: "id", Op: OpEq, Value: i64(2)}})
	if err != nil || !ok || dr.Updated != 1 {
		t.Fatalf("delete: %v %v", ok, err)
	}
	check("select * after", "select * from t;", nil, nil)

	// Missing pk.
	if ok, err := apiDB.UpdateRow("t", []Cond{{Column: "id", Op: OpEq, Value: i64(99)}},
		[]NamedCell{NewNamedCell("age", i64(1))}); ok || err != nil {
		t.Fatalf("update missing: %v %v", ok, err)
	}
	if ok, err := apiDB.DeleteRow("t", []Cond{{Column: "id", Op: OpEq, Value: i64(99)}}); ok || err != nil {
		t.Fatalf("delete missing: %v %v", ok, err)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestAPIReopen(t *testing.T) {
	file := filepath.Join(t.TempDir(), "re.db")
	db, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreateTable("t", []Column{{Name: "id", Type: TypeI64}, {Name: "age", Type: TypeI64}}, []string{"id"}); err != nil {
		t.Fatal(err)
	}
	for i := int64(1); i <= 3; i++ {
		if ok, err := db.InsertRow("t", []Cell{i64(i), i64(i * 10)}); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	if err := db.CreateIndex("idx_age", "t", "age"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db, err = Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	got, err := db.SelectValues("t", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	eqRows(t, "reopen", got, []Row{{i64(1), i64(10)}, {i64(2), i64(20)}, {i64(3), i64(30)}})
	plan, err := db.Explain("select id from t where age >= 20;")
	if err != nil || !contains(plan, "index:idx_age") {
		t.Fatalf("plan after reopen: %q %v", plan, err)
	}
}

func TestAPIErrors(t *testing.T) {
	_, db := setup(t)
	if _, err := db.InsertRow("t", []Cell{i64(1), str("bob"), i64(30)}); err != nil {
		t.Fatal(err)
	}
	cols := []Column{{Name: "id", Type: TypeI64}}
	pk := []string{"id"}
	bad := []string{"a\x00b", "1t", "", "a b", "a-b"}
	idEq := []Cond{{Column: "id", Op: OpEq, Value: i64(1)}}
	set := []NamedCell{NewNamedCell("age", i64(1))}

	for _, n := range bad {
		if err := db.CreateTable(n, cols, pk); err == nil {
			t.Errorf("CreateTable name %q accepted", n)
		}
		if err := db.CreateTable("u", []Column{{Name: n, Type: TypeI64}}, pk); err == nil {
			t.Errorf("CreateTable column %q accepted", n)
		}
		if err := db.CreateTable("u", cols, []string{n}); err == nil {
			t.Errorf("CreateTable pkey %q accepted", n)
		}
		if err := db.CreateIndex(n, "t", "age"); err == nil {
			t.Errorf("CreateIndex name %q accepted", n)
		}
		if err := db.CreateIndex("i", n, "age"); err == nil {
			t.Errorf("CreateIndex table %q accepted", n)
		}
		if err := db.CreateIndex("i", "t", n); err == nil {
			t.Errorf("CreateIndex col %q accepted", n)
		}
		if _, err := db.InsertRow(n, nil); err == nil {
			t.Errorf("InsertRow table %q accepted", n)
		}
		if _, err := db.SelectValues(n, nil, nil); err == nil {
			t.Errorf("SelectValues table %q accepted", n)
		}
		if _, err := db.SelectValues("t", []string{n}, nil); err == nil {
			t.Errorf("SelectValues col %q accepted", n)
		}
		if _, err := db.UpdateRow(n, idEq, set); err == nil {
			t.Errorf("UpdateRow table %q accepted", n)
		}
		if _, err := db.UpdateRow("t", idEq, []NamedCell{NewNamedCell(n, i64(1))}); err == nil {
			t.Errorf("UpdateRow col %q accepted", n)
		}
		if _, err := db.DeleteRow(n, idEq); err == nil {
			t.Errorf("DeleteRow table %q accepted", n)
		}
	}
	if err := db.CreateTable("u", []Column{{Name: "id", Type: CellType(99)}}, pk); err == nil {
		t.Error("bad column type accepted")
	}
	ltKey := []Cond{{Column: "id", Op: OpLt, Value: i64(1)}}
	if _, err := db.UpdateRow("t", ltKey, set); err == nil {
		t.Error("UpdateRow with < accepted")
	}
	if _, err := db.DeleteRow("t", ltKey); err == nil {
		t.Error("DeleteRow with < accepted")
	}
	for _, op := range []CmpOp{0, 99} {
		if _, err := db.SelectValues("t", nil, []Cond{{Column: "id", Op: op, Value: i64(1)}}); err == nil {
			t.Errorf("SelectValues op %d accepted", op)
		}
	}
	if _, err := db.UpdateRow("t", idEq, nil); err == nil {
		t.Error("empty set accepted")
	}
	// Unknown table/column, type mismatch.
	if _, err := db.InsertRow("nope", []Cell{i64(1)}); err == nil {
		t.Error("unknown table accepted")
	}
	if _, err := db.SelectValues("nope", nil, nil); err == nil {
		t.Error("unknown table accepted")
	}
	if _, err := db.SelectValues("t", []string{"zzz"}, nil); err == nil {
		t.Error("unknown column accepted")
	}
	if _, err := db.SelectValues("t", nil, []Cond{{Column: "zzz", Op: OpEq, Value: i64(1)}}); err == nil {
		t.Error("unknown cond column accepted")
	}
	if err := db.CreateIndex("i", "t", "zzz"); err == nil {
		t.Error("index on unknown column accepted")
	}
	if _, err := db.InsertRow("t", []Cell{str("x"), str("bob"), i64(30)}); err == nil {
		t.Error("insert type mismatch accepted")
	}
	if _, err := db.InsertRow("t", []Cell{i64(5)}); err == nil {
		t.Error("insert arity mismatch accepted")
	}
	if _, err := db.SelectValues("t", nil, []Cond{{Column: "id", Op: OpEq, Value: str("x")}}); err == nil {
		t.Error("select type mismatch accepted")
	}
	if _, err := db.UpdateRow("t", idEq, []NamedCell{NewNamedCell("age", str("x"))}); err == nil {
		t.Error("update type mismatch accepted")
	}
	if _, err := db.UpdateRow("t", idEq, []NamedCell{NewNamedCell("id", i64(7))}); err == nil {
		t.Error("update of pk accepted")
	}
	if _, err := db.DeleteRow("t", []Cond{{Column: "id", Op: OpEq, Value: str("x")}}); err == nil {
		t.Error("delete type mismatch accepted")
	}
}

func TestAPIDoesNotMutateInputs(t *testing.T) {
	_, db := setup(t)
	values := []Cell{i64(1), str("bob"), i64(30)}
	valuesCopy := []Cell{i64(1), str("bob"), i64(30)}
	if _, err := db.InsertRow("t", values); err != nil {
		t.Fatal(err)
	}
	values[1].Str[0] = 'X' // later caller mutation must not reach the store
	got, _ := db.SelectValues("t", nil, nil)
	eqRows(t, "stored", got, []Row{valuesCopy})

	conds := []Cond{{Column: "age", Op: OpGe, Value: i64(30)}}
	condsCopy := []Cond{{Column: "age", Op: OpGe, Value: i64(30)}}
	cols := []string{"name", "id"}
	if _, err := db.SelectValues("t", cols, conds); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(conds, condsCopy) || !reflect.DeepEqual(cols, []string{"name", "id"}) {
		t.Fatal("select inputs mutated")
	}

	key := []Cond{{Column: "id", Op: OpEq, Value: i64(1)}}
	set := []NamedCell{NewNamedCell("name", str("al")), NewNamedCell("age", i64(31))}
	setCopy := []NamedCell{NewNamedCell("name", str("al")), NewNamedCell("age", i64(31))}
	if ok, err := db.UpdateRow("t", key, set); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if !reflect.DeepEqual(set, setCopy) || !reflect.DeepEqual(key, []Cond{{Column: "id", Op: OpEq, Value: i64(1)}}) {
		t.Fatal("update inputs mutated")
	}
	if ok, err := db.DeleteRow("t", key); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if !reflect.DeepEqual(key, []Cond{{Column: "id", Op: OpEq, Value: i64(1)}}) {
		t.Fatal("delete inputs mutated")
	}
}
