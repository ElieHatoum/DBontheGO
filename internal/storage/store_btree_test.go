package storage

import (
	"bytes"
	"fmt"
	"math/rand"
	"testing"
)

func btKey(i int) []byte { return []byte(fmt.Sprintf("k%08d", i)) }

func btCheck(t *testing.T, s *BTreeStore) {
	t.Helper()
	if err := s.checkInvariants(); err != nil {
		t.Fatal(err)
	}
}

// btCheckContents verifies Scan returns exactly keys 0..n-1 whose present[i] is true.
func btCheckContents(t *testing.T, s *BTreeStore, present func(i int) bool, n int) {
	t.Helper()
	var want [][]byte
	for i := 0; i < n; i++ {
		if present(i) {
			want = append(want, btKey(i))
		}
	}
	j := 0
	s.Scan(nil, nil, func(k, v []byte) bool {
		if j >= len(want) || !bytes.Equal(k, want[j]) || !bytes.Equal(v, k) {
			t.Fatalf("scan mismatch at position %d: got %q", j, k)
		}
		j++
		return true
	})
	if j != len(want) || s.Len() != len(want) {
		t.Fatalf("scan visited %d, Len %d, want %d", j, s.Len(), len(want))
	}
}

func TestBTreeInsertOrders(t *testing.T) {
	const n = 100000
	orders := map[string]func(i int) int{
		"ascending":  func(i int) int { return i },
		"descending": func(i int) int { return n - 1 - i },
	}
	perm := rand.New(rand.NewSource(1)).Perm(n)
	orders["random"] = func(i int) int { return perm[i] }
	for name, at := range orders {
		t.Run(name, func(t *testing.T) {
			s := NewBTreeStore()
			for i := 0; i < n; i++ {
				k := btKey(at(i))
				s.Set(k, k)
				if i%1000 == 0 {
					btCheck(t, s)
				}
			}
			btCheck(t, s)
			if s.depth() < 3 {
				t.Fatalf("depth %d, want >= 3", s.depth())
			}
			btCheckContents(t, s, func(int) bool { return true }, n)
			for _, i := range []int{0, n / 2, n - 1} {
				if v, ok := s.Get(btKey(i)); !ok || !bytes.Equal(v, btKey(i)) {
					t.Fatalf("get %d failed", i)
				}
			}
		})
	}
}

func TestBTreeDeleteAll(t *testing.T) {
	const n = 50000
	rnd := rand.New(rand.NewSource(2))
	orders := map[string][]int{
		"ascending":  rnd.Perm(0),
		"descending": nil,
		"random":     rnd.Perm(n),
	}
	for i := 0; i < n; i++ {
		orders["ascending"] = append(orders["ascending"], i)
		orders["descending"] = append(orders["descending"], n-1-i)
	}
	for name, order := range orders {
		t.Run(name, func(t *testing.T) {
			s := NewBTreeStore()
			for i := 0; i < n; i++ {
				s.Set(btKey(i), btKey(i))
			}
			if s.depth() < 3 {
				t.Fatalf("depth %d, want >= 3", s.depth())
			}
			for c, i := range order {
				if !s.Del(btKey(i)) {
					t.Fatalf("del %d: not found", i)
				}
				if s.Del(btKey(i)) {
					t.Fatalf("del %d twice succeeded", i)
				}
				if c%1000 == 0 {
					btCheck(t, s)
				}
			}
			btCheck(t, s)
			if s.Len() != 0 {
				t.Fatalf("Len = %d", s.Len())
			}
			s.Scan(nil, nil, func(k, v []byte) bool {
				t.Fatalf("scan visited %q on empty tree", k)
				return false
			})
			for i := 0; i < 1000; i++ {
				s.Set(btKey(i), btKey(i))
			}
			btCheck(t, s)
			btCheckContents(t, s, func(int) bool { return true }, 1000)
		})
	}
}

func TestBTreeRandomLarge(t *testing.T) {
	const space, ops = 20000, 50000
	rnd := rand.New(rand.NewSource(3))
	s := NewBTreeStore()
	model := make(map[int]bool)
	for op := 0; op < ops; op++ {
		i := rnd.Intn(space)
		// Phases: grow, then mixed, then shrink, to exercise merges and splits.
		delP := 0.3
		if op < ops/3 {
			delP = 0.1
		} else if op > 2*ops/3 {
			delP = 0.7
		}
		if rnd.Float64() < delP {
			if got := s.Del(btKey(i)); got != model[i] {
				t.Fatalf("op %d: del %d = %v, want %v", op, i, got, model[i])
			}
			delete(model, i)
		} else {
			s.Set(btKey(i), btKey(i))
			model[i] = true
		}
		if s.Len() != len(model) {
			t.Fatalf("op %d: Len %d, want %d", op, s.Len(), len(model))
		}
		if op < 20000 || op%100 == 0 {
			btCheck(t, s)
		}
	}
	btCheck(t, s)
	btCheckContents(t, s, func(i int) bool { return model[i] }, space)
}

func TestBTreeScanBoundaries(t *testing.T) {
	const n = 2000
	s := NewBTreeStore()
	// Even numbers only, so odd probes fall between keys.
	for i := 0; i < n; i += 2 {
		s.Set(btKey(i), btKey(i))
	}
	if s.depth() < 2 {
		t.Fatal("tree too shallow")
	}
	count := func(start, end []byte) (c int, first, last []byte) {
		s.Scan(start, end, func(k, v []byte) bool {
			if c == 0 {
				first = k
			}
			last = k
			c++
			return true
		})
		return
	}
	// Every key and every gap as a start: expect the matching suffix.
	for i := -1; i <= n; i++ {
		c, first, _ := count(btKey(i), nil)
		wantFirst := i + i%2
		if i < 0 {
			wantFirst = 0
		}
		wantC := 0
		if wantFirst < n {
			wantC = (n - wantFirst) / 2
		}
		if c != wantC || (c > 0 && !bytes.Equal(first, btKey(wantFirst))) {
			t.Fatalf("start %d: count %d first %q, want %d from %d", i, c, first, wantC, wantFirst)
		}
	}
	// Every leaf's first key is a separator or sits next to one: scan from each.
	var visit func(nd *btreeNode)
	visit = func(nd *btreeNode) {
		if nd.leaf {
			return
		}
		for _, sep := range nd.keys {
			c, first, _ := count(sep, nil)
			if !bytes.Equal(first, sep) || c == 0 {
				t.Fatalf("scan from separator %q starts at %q", sep, first)
			}
			// Range ending exactly at the separator excludes it.
			_, _, last := count(nil, sep)
			if bytes.Compare(last, sep) >= 0 {
				t.Fatalf("end %q not exclusive, last %q", sep, last)
			}
		}
		for _, ch := range nd.children {
			visit(ch)
		}
	}
	visit(s.root)
	// Before first, after last, empty ranges, early stop.
	if c, _, _ := count([]byte("a"), nil); c != n/2 {
		t.Fatalf("before first: %d", c)
	}
	if c, _, _ := count([]byte("z"), nil); c != 0 {
		t.Fatalf("after last: %d", c)
	}
	if c, _, _ := count(btKey(10), btKey(10)); c != 0 {
		t.Fatalf("empty range: %d", c)
	}
	if c, _, _ := count(btKey(10), btKey(20)); c != 5 {
		t.Fatalf("[10,20): %d", c)
	}
	seen := 0
	s.Scan(nil, nil, func(k, v []byte) bool { seen++; return seen < 40 })
	if seen != 40 {
		t.Fatalf("early stop visited %d", seen)
	}
}
