package storage

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
)

type storeImpl struct {
	name  string
	new   func() Store
	check func(t *testing.T, s Store) // optional invariant check, run after each op in the randomized test; nil = none
}

var storeImpls = []storeImpl{
	{"hash", func() Store { return NewHashStore() }, nil},
	{"slice", func() Store { return NewSortedSliceStore() }, nil},
	{"btree", func() Store { return NewBTreeStore() }, func(t *testing.T, s Store) {
		t.Helper()
		if err := s.(*BTreeStore).checkInvariants(); err != nil {
			t.Fatal(err)
		}
	}},
}

func scanAll(s Store, start, end []byte) (keys, vals []string) {
	s.Scan(start, end, func(k, v []byte) bool {
		keys = append(keys, string(k))
		vals = append(vals, string(v))
		return true
	})
	return
}

func TestStoreBasic(t *testing.T) {
	for _, impl := range storeImpls {
		t.Run(impl.name, func(t *testing.T) {
			s := impl.new()
			if _, ok := s.Get([]byte("a")); ok {
				t.Fatal("get on empty store")
			}
			if s.Del([]byte("a")) {
				t.Fatal("deleted missing key")
			}
			s.Set([]byte("b"), []byte("1"))
			s.Set([]byte("a"), []byte("2"))
			if v, ok := s.Get([]byte("a")); !ok || string(v) != "2" {
				t.Fatalf("get a = %q %v", v, ok)
			}
			s.Set([]byte("a"), []byte("3")) // overwrite
			if v, _ := s.Get([]byte("a")); string(v) != "3" {
				t.Fatalf("overwrite: got %q", v)
			}
			if s.Len() != 2 {
				t.Fatalf("len = %d", s.Len())
			}
			if !s.Del([]byte("a")) {
				t.Fatal("delete existing returned false")
			}
			if _, ok := s.Get([]byte("a")); ok {
				t.Fatal("key still present after delete")
			}
			if s.Del([]byte("a")) {
				t.Fatal("double delete returned true")
			}
			if s.Len() != 1 {
				t.Fatalf("len = %d", s.Len())
			}
		})
	}
}

func TestStoreScan(t *testing.T) {
	for _, impl := range storeImpls {
		t.Run(impl.name, func(t *testing.T) {
			s := impl.new()
			for _, k := range []string{"d", "b", "a", "e", "c"} {
				s.Set([]byte(k), []byte("v"+k))
			}
			tests := []struct {
				name       string
				start, end []byte
				want       []string
			}{
				{"all nil", nil, nil, []string{"a", "b", "c", "d", "e"}},
				{"bounded", []byte("b"), []byte("d"), []string{"b", "c"}},
				{"end exclusive", []byte("a"), []byte("c"), []string{"a", "b"}},
				{"nil end", []byte("c"), nil, []string{"c", "d", "e"}},
				{"nil start", nil, []byte("c"), []string{"a", "b"}},
				{"start between keys", []byte("bb"), nil, []string{"c", "d", "e"}},
				{"empty range equal", []byte("c"), []byte("c"), nil},
				{"empty range inverted", []byte("d"), []byte("b"), nil},
				{"empty range gap", []byte("bb"), []byte("bc"), nil},
				{"beyond max", []byte("z"), nil, nil},
				{"empty end", nil, []byte{}, nil},
			}
			for _, tc := range tests {
				keys, vals := scanAll(s, tc.start, tc.end)
				if !slices.Equal(keys, tc.want) {
					t.Errorf("%s: keys = %v, want %v", tc.name, keys, tc.want)
				}
				for i, k := range keys {
					if vals[i] != "v"+k {
						t.Errorf("%s: val for %s = %q", tc.name, k, vals[i])
					}
				}
			}

			// early stop
			n := 0
			s.Scan(nil, nil, func(k, v []byte) bool { n++; return n < 2 })
			if n != 2 {
				t.Errorf("early stop: fn called %d times, want 2", n)
			}
		})
	}
}

func TestStoreCopiesBuffers(t *testing.T) {
	for _, impl := range storeImpls {
		t.Run(impl.name, func(t *testing.T) {
			s := impl.new()
			key, val := []byte("key"), []byte("val")
			s.Set(key, val)
			key[0], val[0] = 'X', 'X'
			if v, ok := s.Get([]byte("key")); !ok || string(v) != "val" {
				t.Fatalf("stored data affected by caller mutation: %q %v", v, ok)
			}
			if _, ok := s.Get([]byte("Xey")); ok {
				t.Fatal("stored key affected by caller mutation")
			}
		})
	}
}

func randKey(r *rand.Rand) []byte {
	n := r.IntN(9)
	k := make([]byte, n)
	for i := range k {
		switch r.IntN(8) {
		case 0:
			k[i] = 0x00
		case 1:
			k[i] = 0xFF
		default:
			k[i] = byte('a' + r.IntN(4))
		}
	}
	return k
}

func TestStoreRandom(t *testing.T) {
	for _, impl := range storeImpls {
		t.Run(impl.name, func(t *testing.T) {
			r := rand.New(rand.NewPCG(1, 2))
			s := impl.new()
			model := map[string]string{}
			var sorted []string // model keys in ascending order

			// pool of keys so that overwrites and deletes hit
			pool := make([][]byte, 1500)
			for i := range pool {
				pool[i] = randKey(r)
			}
			pick := func() []byte {
				if r.IntN(10) == 0 {
					return randKey(r)
				}
				return slices.Clone(pool[r.IntN(len(pool))])
			}
			modelScan := func(start, end []byte, limit int) (out []string) {
				if end != nil && bytes.Compare(start, end) >= 0 {
					return nil
				}
				for _, k := range sorted {
					if k < string(start) || (end != nil && k >= string(end)) {
						continue
					}
					if len(out) >= limit {
						break
					}
					out = append(out, k)
				}
				return
			}

			for op := 0; op < 10000; op++ {
				desc := ""
				switch r.IntN(10) {
				case 0, 1, 2, 3: // set
					k := pick()
					v := []byte(fmt.Sprintf("v%d", op))
					desc = fmt.Sprintf("set %q", k)
					s.Set(k, v)
					if _, ok := model[string(k)]; !ok {
						i, _ := slices.BinarySearch(sorted, string(k))
						sorted = slices.Insert(sorted, i, string(k))
					}
					model[string(k)] = string(v)
				case 4, 5, 6: // del
					k := pick()
					desc = fmt.Sprintf("del %q", k)
					_, want := model[string(k)]
					if got := s.Del(k); got != want {
						t.Fatalf("op %d %s: deleted = %v, want %v", op, desc, got, want)
					}
					if want {
						i, _ := slices.BinarySearch(sorted, string(k))
						sorted = slices.Delete(sorted, i, i+1)
						delete(model, string(k))
					}
				case 7: // get
					k := pick()
					desc = fmt.Sprintf("get %q", k)
					want, wok := model[string(k)]
					got, ok := s.Get(k)
					if ok != wok || string(got) != want {
						t.Fatalf("op %d %s: got %q %v, want %q %v", op, desc, got, ok, want, wok)
					}
				default: // scan
					start := pick()
					if r.IntN(8) == 0 {
						start = nil
					}
					var end []byte
					if r.IntN(3) != 0 {
						end = pick()
					}
					limit := 1 << 30
					if r.IntN(3) == 0 {
						limit = r.IntN(5) + 1
					}
					desc = fmt.Sprintf("scan [%q,%q) limit %d", start, end, limit)
					want := modelScan(start, end, limit)
					var got []string
					s.Scan(start, end, func(k, v []byte) bool {
						if string(v) != model[string(k)] {
							t.Fatalf("op %d %s: val for %q = %q", op, desc, k, v)
						}
						got = append(got, string(k))
						return len(got) < limit
					})
					if !slices.Equal(got, want) {
						t.Fatalf("op %d %s: keys = %q, want %q", op, desc, got, want)
					}
				}
				if s.Len() != len(model) {
					t.Fatalf("op %d %s: len = %d, want %d", op, desc, s.Len(), len(model))
				}
				if impl.check != nil {
					impl.check(t, s)
				}
			}

			// final full comparison
			keys, vals := scanAll(s, nil, nil)
			if !slices.Equal(keys, sorted) {
				t.Fatalf("final scan keys mismatch")
			}
			for i, k := range keys {
				if vals[i] != model[k] {
					t.Fatalf("final scan val mismatch for %q", k)
				}
			}
		})
	}
}
