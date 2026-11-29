package tests

// Benchmarks of the stores and of the database. Run with:
//
//	go test -run '^$' -bench . -benchmem          (or bench/run.sh)
//
// Nothing here runs without -bench. All random choices use a fixed PCG seed.
// Sizes N in {1e3, 1e4, 1e5, 1e6}; N = 1e6 is skipped under -short.
//
// What one iteration means, and which metric to plot (x = N):
//
//	BenchmarkStore/<btree|hash|slice>/InsertRandom/N=n      N Set of distinct keys, random order, fresh store. Plot ns/elem.
//	BenchmarkStore/<impl>/InsertSequential/N=n              N Set, increasing keys, fresh store.            Plot ns/elem.
//	BenchmarkStore/<impl>/Delete/N=n                        N Del of every key, random order.              Plot ns/elem.
//	BenchmarkStore/<impl>/Get/N=n                           one Get of a random existing key.              Plot ns/op.
//	BenchmarkStore/<impl>/ScanRange/N=n                     one Scan of exactly 100 keys ([start,end)).    Plot ns/op.
//	BenchmarkSecondaryIndex/<fullscan|index>/N=n            one "select ... where a = v" (~10 rows).       Plot ns/op.
//	BenchmarkRangeQuery/<hash|btree>/N=n                    one "select ... where id >= x and id < x+100". Plot ns/op.
//	BenchmarkGroupCommit/<single|batch>/N=n                 insert N rows into a fresh DB: N one-row
//	                                                        statements (N fsyncs) vs one N-row statement
//	                                                        (1 fsync), N in {1e3, 1e4}.                    Plot ns/elem.
//	BenchmarkCompaction/<before|after>/N=n                  one Open+Close of a log holding N inserts +
//	                                                        N overwrites + N/2 deletes, without / with a
//	                                                        prior Compact(). Plot ns/op; also file-bytes.
//	BenchmarkIndexMaintenance/idx=<0..3>/N=n                load N rows (multi-row INSERT, 1000 rows per
//	                                                        statement) into a fresh DB with idx secondary
//	                                                        indexes.                                       Plot ns/elem.
//
// "ns/elem" = timed nanoseconds / (N * b.N), reported with b.ReportMetric.
//
// Setup runs outside the timer. Large setups happen once, in the parent
// benchmark function, so they are not repeated each time the framework re-invokes
// a leaf benchmark with a larger b.N.

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	. "dbonthego"
)

type storeImpl struct {
	name string
	new  func() Store
}

var storeImpls = []storeImpl{
	{"hash", NewHashStore},
	{"slice", NewSortedSliceStore},
	{"btree", NewBTreeStore},
}

var benchSizes = []int{1_000, 10_000, 100_000, 1_000_000}

// forSizes runs fn as sub-benchmark "N=<n>" for each size (1e6 skipped with -short).
func forSizes(b *testing.B, sizes []int, fn func(b *testing.B, n int)) {
	for _, n := range sizes {
		if n >= 1_000_000 && testing.Short() {
			continue
		}
		fn(b, n)
	}
}

func newRNG() *rand.Rand { return rand.New(rand.NewPCG(42, 1337)) }

func reportPerElem(b *testing.B, n int) {
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(n*b.N), "ns/elem")
}

// ---------------------------------------------------------------- Store

var benchVal = bytes.Repeat([]byte("v"), 24)

func benchKey(id int64) []byte {
	c := Cell{Type: TypeI64, I64: id}
	return c.EncodeKey([]byte{0x01, 't', 0x00}) // row key prefix of table "t"
}

type keySet struct {
	random [][]byte // distinct random keys, shuffled
	sorted [][]byte // same keys, ascending
	seq    [][]byte // keys for ids 0..n-1, ascending
}

var keySets = map[int]*keySet{}

func getKeySet(n int) *keySet {
	if ks, ok := keySets[n]; ok {
		return ks
	}
	rng := newRNG()
	var ids []int64
	for len(ids) < n {
		for len(ids) < n {
			ids = append(ids, rng.Int64N(1<<40))
		}
		slices.Sort(ids)
		ids = slices.Compact(ids)
	}
	ks := &keySet{}
	for _, id := range ids {
		ks.sorted = append(ks.sorted, benchKey(id))
	}
	ks.random = slices.Clone(ks.sorted)
	rng.Shuffle(n, func(i, j int) { ks.random[i], ks.random[j] = ks.random[j], ks.random[i] })
	for i := 0; i < n; i++ {
		ks.seq = append(ks.seq, benchKey(int64(i)))
	}
	keySets[n] = ks
	return ks
}

// buildStore fills a store with ks. The slice store is filled in ascending
// order (append at the end, cheap) because random filling at 1e6 never ends;
// its final content is identical.
func buildStore(impl storeImpl, ks *keySet) Store {
	s := impl.new()
	keys := ks.random
	if impl.name == "slice" {
		keys = ks.sorted
	}
	for _, k := range keys {
		s.Set(k, benchVal)
	}
	return s
}

func BenchmarkStore(b *testing.B) {
	for _, impl := range storeImpls {
		b.Run(impl.name, func(b *testing.B) {
			b.Run("InsertRandom", func(b *testing.B) {
				storeInsert(b, impl, func(ks *keySet) [][]byte { return ks.random })
			})
			b.Run("InsertSequential", func(b *testing.B) {
				storeInsert(b, impl, func(ks *keySet) [][]byte { return ks.seq })
			})
			b.Run("Get", func(b *testing.B) { storeGet(b, impl) })
			b.Run("ScanRange", func(b *testing.B) { storeScan(b, impl) })
			b.Run("Delete", func(b *testing.B) { storeDelete(b, impl) })
		})
	}
}

// sliceTooBig: SortedSliceStore inserts/deletes are O(n) each, O(n^2) overall;
// at N = 1e6 that is ~24 TB of memmove and never finishes, so those
// benchmarks stop at N = 1e5.
func sliceTooBig(impl storeImpl, n int) bool { return impl.name == "slice" && n > 100_000 }

func storeInsert(b *testing.B, impl storeImpl, pick func(*keySet) [][]byte) {
	forSizes(b, benchSizes, func(b *testing.B, n int) {
		if sliceTooBig(impl, n) {
			return
		}
		keys := pick(getKeySet(n))
		b.Run(fmt.Sprintf("N=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				b.StopTimer()
				s := impl.new()
				b.StartTimer()
				for _, k := range keys {
					s.Set(k, benchVal)
				}
			}
			reportPerElem(b, n)
		})
	})
}

func storeDelete(b *testing.B, impl storeImpl) {
	forSizes(b, benchSizes, func(b *testing.B, n int) {
		if sliceTooBig(impl, n) {
			return
		}
		ks := getKeySet(n)
		b.Run(fmt.Sprintf("N=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				b.StopTimer()
				s := buildStore(impl, ks)
				b.StartTimer()
				for _, k := range ks.random {
					s.Del(k)
				}
				b.StopTimer()
				if s.Len() != 0 {
					b.Fatal("store not empty after deleting all keys")
				}
				b.StartTimer()
			}
			reportPerElem(b, n)
		})
	})
}

func storeGet(b *testing.B, impl storeImpl) {
	forSizes(b, benchSizes, func(b *testing.B, n int) {
		ks := getKeySet(n)
		s := buildStore(impl, ks)
		rng := newRNG()
		qs := make([][]byte, 1<<16) // pre-generated, so RNG cost is not measured
		for i := range qs {
			qs[i] = ks.sorted[rng.IntN(n)]
		}
		b.Run(fmt.Sprintf("N=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, ok := s.Get(qs[i&(len(qs)-1)]); !ok {
					b.Fatal("key not found")
				}
			}
		})
	})
}

// storeScan: each op scans [start, end) containing exactly k = 100 keys. The
// end bound is always given (computed from the sorted key list) so that the
// hash store cannot stop early: it must visit all n keys, filter, and sort.
func storeScan(b *testing.B, impl storeImpl) {
	const k = 100
	forSizes(b, benchSizes, func(b *testing.B, n int) {
		ks := getKeySet(n)
		s := buildStore(impl, ks)
		rng := newRNG()
		type rg struct{ start, end []byte }
		qs := make([]rg, 1<<12)
		for i := range qs {
			j := rng.IntN(n - k)
			qs[i] = rg{ks.sorted[j], ks.sorted[j+k]}
		}
		count := func(q rg) (c int) {
			s.Scan(q.start, q.end, func(_, _ []byte) bool { c++; return true })
			return
		}
		if c := count(qs[0]); c != k {
			b.Fatalf("scan returned %d keys, want %d", c, k)
		}
		b.Run(fmt.Sprintf("N=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				count(qs[i&(len(qs)-1)])
			}
		})
	})
}

// ---------------------------------------------------------------- DB level

const benchCreate = "create table t (id int64, a int64, b int64, c int64, s string, primary key (id));"

// rowSQL renders one row; a, b, c are pseudo-random (deterministic) functions of id.
func benchRow(id int) (a, b, c int) {
	h := uint64(id) * 2654435761
	return int(h % 1000003), int((h >> 7) % 10007), int((h >> 13) % 101)
}

// insertSQL builds one multi-row INSERT for ids [from, to). a is given by aOf.
func insertSQL(from, to int, aOf func(id int) int) string {
	var sb strings.Builder
	sb.WriteString("insert into t values ")
	for id := from; id < to; id++ {
		_, b, c := benchRow(id)
		if id > from {
			sb.WriteString(", ")
		}
		fmt.Fprintf(&sb, "(%d, %d, %d, %d, 'row-%d')", id, aOf(id), b, c, id)
	}
	sb.WriteString(";")
	return sb.String()
}

func mustExecB(b *testing.B, db *DB, sql string) SQLResult {
	b.Helper()
	r, err := db.Exec(sql)
	if err != nil {
		b.Fatalf("%.80s: %v", sql, err)
	}
	return r
}

// loadRows inserts ids [0, n) with multi-row INSERTs of `chunk` rows each.
func loadRows(b *testing.B, db *DB, n, chunk int, aOf func(id int) int) {
	for from := 0; from < n; from += chunk {
		mustExecB(b, db, insertSQL(from, min(from+chunk, n), aOf))
	}
}

func openB(b *testing.B, path string, newStore func() Store) *DB {
	b.Helper()
	_ = os.Remove(path)
	db, err := OpenWithStore(path, newStore)
	if err != nil {
		b.Fatal(err)
	}
	return db
}

func closeB(b *testing.B, db *DB) {
	b.Helper()
	if err := db.Close(); err != nil {
		b.Fatal(err)
	}
}

func btreeNew() Store { return NewBTreeStore() }
func hashNew() Store  { return NewHashStore() }

func checkPlan(b *testing.B, db *DB, sql, want string) {
	b.Helper()
	got, err := db.Explain(sql)
	if err != nil {
		b.Fatal(err)
	}
	if got != want {
		b.Fatalf("plan for %q = %q, want %q", sql, got, want)
	}
}

func BenchmarkSecondaryIndex(b *testing.B) {
	for _, variant := range []string{"fullscan", "index"} {
		b.Run(variant, func(b *testing.B) {
			path := filepath.Join(b.TempDir(), "db")
			forSizes(b, benchSizes, func(b *testing.B, n int) {
				db := openB(b, path, btreeNew)
				mustExecB(b, db, benchCreate)
				want := "full-scan"
				if variant == "index" {
					mustExecB(b, db, "create index i_a on t (a);")
					want = "index:i_a"
				}
				groups := n / 10 // ~10 matching rows per value of a
				loadRows(b, db, n, 10_000, func(id int) int { return id % groups })
				rng := newRNG()
				qs := make([]string, 1<<10)
				for i := range qs {
					qs[i] = fmt.Sprintf("select * from t where a = %d;", rng.IntN(groups))
				}
				checkPlan(b, db, qs[0], want)
				b.Run(fmt.Sprintf("N=%d", n), func(b *testing.B) {
					b.ReportAllocs()
					for i := 0; i < b.N; i++ {
						if r := mustExecB(b, db, qs[i&(len(qs)-1)]); len(r.Values) == 0 {
							b.Fatal("empty result")
						}
					}
				})
				closeB(b, db)
				_ = os.Remove(path)
			})
		})
	}
}

func BenchmarkRangeQuery(b *testing.B) {
	for _, impl := range []struct {
		name string
		new  func() Store
	}{{"hash", hashNew}, {"btree", btreeNew}} {
		b.Run(impl.name, func(b *testing.B) {
			path := filepath.Join(b.TempDir(), "db")
			forSizes(b, benchSizes, func(b *testing.B, n int) {
				db := openB(b, path, impl.new)
				mustExecB(b, db, benchCreate)
				loadRows(b, db, n, 10_000, func(id int) int { return id })
				rng := newRNG()
				qs := make([]string, 1<<10)
				for i := range qs {
					x := rng.IntN(n - 100)
					qs[i] = fmt.Sprintf("select * from t where id >= %d and id < %d;", x, x+100)
				}
				checkPlan(b, db, qs[0], "pk-range")
				if r := mustExecB(b, db, qs[0]); len(r.Values) != 100 {
					b.Fatalf("range returned %d rows, want 100", len(r.Values))
				}
				b.Run(fmt.Sprintf("N=%d", n), func(b *testing.B) {
					b.ReportAllocs()
					for i := 0; i < b.N; i++ {
						mustExecB(b, db, qs[i&(len(qs)-1)])
					}
				})
				closeB(b, db)
				_ = os.Remove(path)
			})
		})
	}
}

func BenchmarkGroupCommit(b *testing.B) {
	sizes := []int{1_000, 10_000}
	for _, variant := range []string{"single", "batch"} {
		b.Run(variant, func(b *testing.B) {
			path := filepath.Join(b.TempDir(), "db")
			forSizes(b, sizes, func(b *testing.B, n int) {
				aOf := func(id int) int { return id }
				var stmts []string
				if variant == "single" {
					for id := 0; id < n; id++ {
						stmts = append(stmts, insertSQL(id, id+1, aOf))
					}
				} else {
					stmts = []string{insertSQL(0, n, aOf)}
				}
				b.Run(fmt.Sprintf("N=%d", n), func(b *testing.B) {
					for i := 0; i < b.N; i++ {
						b.StopTimer()
						db := openB(b, path, btreeNew)
						mustExecB(b, db, benchCreate)
						b.StartTimer()
						for _, s := range stmts {
							mustExecB(b, db, s)
						}
						b.StopTimer()
						closeB(b, db)
						b.StartTimer()
					}
					reportPerElem(b, n)
				})
				_ = os.Remove(path)
			})
		})
	}
}

// buildCompactionLog writes the log of "N inserts + N updates + N/2 deletes"
// on table t (no secondary index) and returns the file size.
//
// Generating the updates and deletes as SQL statements would cost one fsync
// each (about 1.5M fsyncs at N = 1e6). Instead the same log content is built
// in large batches: the inserts go through multi-row INSERT statements, then
// every row is overwritten and the even ids are deleted with db.KV.Apply
// (10 000 ops per record), using the exact row encoding of the table's
// schema so that the database stays consistent. This is possible only because
// the table has no secondary index (no index entries to maintain).
func buildCompactionLog(b *testing.B, path string, n int, compact bool) int64 {
	const chunk = 10_000
	db := openB(b, path, btreeNew)
	mustExecB(b, db, benchCreate)
	loadRows(b, db, n, chunk, func(id int) int { return id })
	schema, err := db.GetSchema("t")
	if err != nil {
		b.Fatal(err)
	}
	row := func(id int) Row {
		return Row{
			{Type: TypeI64, I64: int64(id)}, {Type: TypeI64, I64: int64(id) + 1},
			{Type: TypeI64, I64: 2}, {Type: TypeI64, I64: 3},
			{Type: TypeStr, Str: []byte(fmt.Sprintf("upd-%d", id))},
		}
	}
	apply := func(ids func(i int) (id int, del bool), count int) {
		for from := 0; from < count; from += chunk {
			var ops []Op
			for i := from; i < min(from+chunk, count); i++ {
				id, del := ids(i)
				r := row(id)
				op := Op{Key: r.EncodeKey(&schema), Deleted: del}
				if !del {
					op.Val = r.EncodeVal(&schema)
				}
				ops = append(ops, op)
			}
			if err := db.KV.Apply(ops); err != nil {
				b.Fatal(err)
			}
		}
	}
	apply(func(i int) (int, bool) { return i, false }, n)      // N updates
	apply(func(i int) (int, bool) { return 2 * i, true }, n/2) // N/2 deletes
	if compact {
		if err := db.KV.Compact(); err != nil {
			b.Fatal(err)
		}
	}
	closeB(b, db)
	st, err := os.Stat(path)
	if err != nil {
		b.Fatal(err)
	}
	return st.Size()
}

func BenchmarkCompaction(b *testing.B) {
	for _, variant := range []string{"before", "after"} {
		b.Run(variant, func(b *testing.B) {
			path := filepath.Join(b.TempDir(), "db")
			forSizes(b, benchSizes, func(b *testing.B, n int) {
				size := buildCompactionLog(b, path, n, variant == "after")
				b.Run(fmt.Sprintf("N=%d", n), func(b *testing.B) {
					for i := 0; i < b.N; i++ {
						db, err := OpenWithStore(path, btreeNew)
						if err != nil {
							b.Fatal(err)
						}
						closeB(b, db)
					}
					b.ReportMetric(float64(size), "file-bytes")
				})
				_ = os.Remove(path)
			})
		})
	}
}

func BenchmarkIndexMaintenance(b *testing.B) {
	for idx := 0; idx <= 3; idx++ {
		b.Run(fmt.Sprintf("idx=%d", idx), func(b *testing.B) {
			path := filepath.Join(b.TempDir(), "db")
			forSizes(b, benchSizes, func(b *testing.B, n int) {
				// Pre-built statements, 1000 rows each.
				var stmts []string
				for from := 0; from < n; from += 1000 {
					stmts = append(stmts, insertSQL(from, min(from+1000, n), func(id int) int { a, _, _ := benchRow(id); return a }))
				}
				b.Run(fmt.Sprintf("N=%d", n), func(b *testing.B) {
					for i := 0; i < b.N; i++ {
						b.StopTimer()
						db := openB(b, path, btreeNew)
						mustExecB(b, db, benchCreate)
						for j, col := range []string{"a", "b", "c"}[:idx] {
							mustExecB(b, db, fmt.Sprintf("create index i_%s on t (%s);", col, col))
							_ = j
						}
						b.StartTimer()
						for _, s := range stmts {
							mustExecB(b, db, s)
						}
						b.StopTimer()
						closeB(b, db)
						b.StartTimer()
					}
					reportPerElem(b, n)
				})
				_ = os.Remove(path)
			})
		})
	}
}
