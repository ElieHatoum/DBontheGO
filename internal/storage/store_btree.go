package storage

import (
	"bytes"
	"fmt"
)

const (
	// btreeMaxKeys is the maximum number of keys in a node.
	btreeMaxKeys = 32
	// btreeMinKeys is the minimum number of keys in a non-root node.
	btreeMinKeys = btreeMaxKeys / 2
)

// btreeNode is a leaf (leaf == true: keys/vals parallel, linked by next) or an
// internal node (len(children) == len(keys)+1).
//
// Separator convention: in an internal node, child i holds keys k with
// keys[i-1] <= k < keys[i] (no lower bound for i == 0, no upper bound for the
// last child). Separators may be stale after deletions but always respect it.
type btreeNode struct {
	leaf     bool
	keys     [][]byte
	vals     [][]byte     // leaves only
	children []*btreeNode // internal only
	next     *btreeNode   // leaves only
}

// BTreeStore is an in-memory B+tree: values live only in leaves, which are
// linked in key order so Scan can walk them.
type BTreeStore struct {
	root *btreeNode
	n    int
}

// NewBTreeStore returns an empty BTreeStore.
func NewBTreeStore() *BTreeStore {
	return &BTreeStore{root: &btreeNode{leaf: true}}
}

// lowerBound returns the first index i with keys[i] >= key.
func lowerBound(keys [][]byte, key []byte) int {
	lo, hi := 0, len(keys)
	for lo < hi {
		m := int(uint(lo+hi) >> 1)
		if bytes.Compare(keys[m], key) < 0 {
			lo = m + 1
		} else {
			hi = m
		}
	}
	return lo
}

// childIndex returns the index of the child of an internal node that covers
// key: the number of separators <= key.
func childIndex(keys [][]byte, key []byte) int {
	lo, hi := 0, len(keys)
	for lo < hi {
		m := int(uint(lo+hi) >> 1)
		if bytes.Compare(keys[m], key) <= 0 {
			lo = m + 1
		} else {
			hi = m
		}
	}
	return lo
}

func (t *BTreeStore) findLeaf(key []byte) *btreeNode {
	n := t.root
	for !n.leaf {
		n = n.children[childIndex(n.keys, key)]
	}
	return n
}

// Get returns the value stored under key.
func (t *BTreeStore) Get(key []byte) ([]byte, bool) {
	n := t.findLeaf(key)
	i := lowerBound(n.keys, key)
	if i < len(n.keys) && bytes.Equal(n.keys[i], key) {
		return n.vals[i], true
	}
	return nil, false
}

// Len returns the number of keys.
func (t *BTreeStore) Len() int { return t.n }

func cloneNonNil(b []byte) []byte {
	c := bytes.Clone(b)
	if c == nil {
		c = []byte{}
	}
	return c
}

func insertAt[T any](s []T, i int, v T) []T {
	var zero T
	s = append(s, zero)
	copy(s[i+1:], s[i:])
	s[i] = v
	return s
}

func removeAt[T any](s []T, i int) []T {
	var zero T
	copy(s[i:], s[i+1:])
	s[len(s)-1] = zero
	return s[:len(s)-1]
}

// Set stores a copy of val under key.
func (t *BTreeStore) Set(key, val []byte) {
	v := cloneNonNil(val)
	sep, right := t.insert(t.root, key, v)
	if right != nil {
		t.root = &btreeNode{
			keys:     [][]byte{sep},
			children: []*btreeNode{t.root, right},
		}
	}
}

// insert adds key/v under n. If n overflows it is split and the separator and
// new right sibling are returned.
func (t *BTreeStore) insert(n *btreeNode, key, v []byte) ([]byte, *btreeNode) {
	if n.leaf {
		i := lowerBound(n.keys, key)
		if i < len(n.keys) && bytes.Equal(n.keys[i], key) {
			n.vals[i] = v
			return nil, nil
		}
		n.keys = insertAt(n.keys, i, cloneNonNil(key))
		n.vals = insertAt(n.vals, i, v)
		t.n++
		if len(n.keys) <= btreeMaxKeys {
			return nil, nil
		}
		mid := len(n.keys) / 2
		right := &btreeNode{leaf: true, next: n.next}
		right.keys = append([][]byte(nil), n.keys[mid:]...)
		right.vals = append([][]byte(nil), n.vals[mid:]...)
		clear(n.keys[mid:])
		clear(n.vals[mid:])
		n.keys, n.vals, n.next = n.keys[:mid], n.vals[:mid], right
		return right.keys[0], right
	}
	ci := childIndex(n.keys, key)
	sep, right := t.insert(n.children[ci], key, v)
	if right == nil {
		return nil, nil
	}
	n.keys = insertAt(n.keys, ci, sep)
	n.children = insertAt(n.children, ci+1, right)
	if len(n.keys) <= btreeMaxKeys {
		return nil, nil
	}
	mid := len(n.keys) / 2
	up := n.keys[mid]
	r := &btreeNode{}
	r.keys = append([][]byte(nil), n.keys[mid+1:]...)
	r.children = append([]*btreeNode(nil), n.children[mid+1:]...)
	clear(n.keys[mid:])
	clear(n.children[mid+1:])
	n.keys, n.children = n.keys[:mid], n.children[:mid+1]
	return up, r
}

// Del removes key and reports whether it existed.
func (t *BTreeStore) Del(key []byte) bool {
	deleted := t.del(t.root, key)
	if deleted {
		t.n--
		if !t.root.leaf && len(t.root.keys) == 0 {
			t.root = t.root.children[0]
		}
	}
	return deleted
}

func (t *BTreeStore) del(n *btreeNode, key []byte) bool {
	if n.leaf {
		i := lowerBound(n.keys, key)
		if i >= len(n.keys) || !bytes.Equal(n.keys[i], key) {
			return false
		}
		n.keys = removeAt(n.keys, i)
		n.vals = removeAt(n.vals, i)
		return true
	}
	ci := childIndex(n.keys, key)
	c := n.children[ci]
	if !t.del(c, key) {
		return false
	}
	if len(c.keys) < btreeMinKeys {
		fixUnderflow(n, ci)
	}
	return true
}

// fixUnderflow restores the minimum fill of p.children[i] by borrowing from a
// sibling that has a spare key (left first), otherwise by merging with one.
func fixUnderflow(p *btreeNode, i int) {
	c := p.children[i]
	var l, r *btreeNode
	if i > 0 {
		l = p.children[i-1]
	}
	if i+1 < len(p.children) {
		r = p.children[i+1]
	}
	switch {
	case l != nil && len(l.keys) > btreeMinKeys:
		last := len(l.keys) - 1
		if c.leaf {
			c.keys = insertAt(c.keys, 0, l.keys[last])
			c.vals = insertAt(c.vals, 0, l.vals[last])
			l.keys, l.vals = removeAt(l.keys, last), removeAt(l.vals, last)
			p.keys[i-1] = c.keys[0]
		} else {
			c.keys = insertAt(c.keys, 0, p.keys[i-1])
			c.children = insertAt(c.children, 0, l.children[last+1])
			p.keys[i-1] = l.keys[last]
			l.keys = removeAt(l.keys, last)
			l.children = removeAt(l.children, last+1)
		}
	case r != nil && len(r.keys) > btreeMinKeys:
		if c.leaf {
			c.keys = append(c.keys, r.keys[0])
			c.vals = append(c.vals, r.vals[0])
			r.keys, r.vals = removeAt(r.keys, 0), removeAt(r.vals, 0)
			p.keys[i] = r.keys[0]
		} else {
			c.keys = append(c.keys, p.keys[i])
			c.children = append(c.children, r.children[0])
			p.keys[i] = r.keys[0]
			r.keys = removeAt(r.keys, 0)
			r.children = removeAt(r.children, 0)
		}
	case l != nil:
		merge(p, i-1)
	case r != nil:
		merge(p, i)
	}
}

// merge folds p.children[i+1] into p.children[i] and drops the separator.
func merge(p *btreeNode, i int) {
	l, r := p.children[i], p.children[i+1]
	if l.leaf {
		l.keys = append(l.keys, r.keys...)
		l.vals = append(l.vals, r.vals...)
		l.next = r.next
	} else {
		l.keys = append(l.keys, p.keys[i])
		l.keys = append(l.keys, r.keys...)
		l.children = append(l.children, r.children...)
	}
	p.keys = removeAt(p.keys, i)
	p.children = removeAt(p.children, i+1)
}

// Scan calls fn for every key in [start, end) in ascending order.
func (t *BTreeStore) Scan(start, end []byte, fn func(key, val []byte) bool) {
	if end != nil && bytes.Compare(start, end) >= 0 {
		return
	}
	n := t.findLeaf(start)
	i := lowerBound(n.keys, start)
	for n != nil {
		for ; i < len(n.keys); i++ {
			if end != nil && bytes.Compare(n.keys[i], end) >= 0 {
				return
			}
			if !fn(n.keys[i], n.vals[i]) {
				return
			}
		}
		n, i = n.next, 0
	}
}

// depth returns the number of levels (1 for a lone leaf root).
func (t *BTreeStore) depth() int {
	d := 1
	for n := t.root; !n.leaf; n = n.children[0] {
		d++
	}
	return d
}

// checkInvariants verifies the structure: strictly increasing keys, keys
// within parent separator bounds, fill limits, child counts, uniform leaf
// depth, and a leaf chain that visits all keys in order (count == Len()).
func (t *BTreeStore) checkInvariants() error {
	var leaves []*btreeNode
	leafDepth := -1
	var walk func(n *btreeNode, lo, hi []byte, depth int) error
	walk = func(n *btreeNode, lo, hi []byte, depth int) error {
		isRoot := n == t.root
		if len(n.keys) > btreeMaxKeys {
			return fmt.Errorf("node with %d keys > max", len(n.keys))
		}
		if !isRoot && len(n.keys) < btreeMinKeys {
			return fmt.Errorf("non-root node with %d keys < min", len(n.keys))
		}
		for i, k := range n.keys {
			if i > 0 && bytes.Compare(n.keys[i-1], k) >= 0 {
				return fmt.Errorf("keys not strictly increasing: %q, %q", n.keys[i-1], k)
			}
			if lo != nil && bytes.Compare(k, lo) < 0 {
				return fmt.Errorf("key %q below lower bound %q", k, lo)
			}
			if hi != nil && bytes.Compare(k, hi) >= 0 {
				return fmt.Errorf("key %q not below upper bound %q", k, hi)
			}
		}
		if n.leaf {
			if len(n.vals) != len(n.keys) {
				return fmt.Errorf("leaf has %d keys, %d vals", len(n.keys), len(n.vals))
			}
			if leafDepth == -1 {
				leafDepth = depth
			} else if leafDepth != depth {
				return fmt.Errorf("leaves at depths %d and %d", leafDepth, depth)
			}
			leaves = append(leaves, n)
			return nil
		}
		if len(n.children) != len(n.keys)+1 {
			return fmt.Errorf("internal node: %d keys, %d children", len(n.keys), len(n.children))
		}
		if isRoot && len(n.children) < 2 {
			return fmt.Errorf("internal root with %d children", len(n.children))
		}
		for i, c := range n.children {
			clo, chi := lo, hi
			if i > 0 {
				clo = n.keys[i-1]
			}
			if i < len(n.keys) {
				chi = n.keys[i]
			}
			if err := walk(c, clo, chi, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(t.root, nil, nil, 1); err != nil {
		return err
	}
	count := 0
	var prev []byte
	first := true
	for i, l := range leaves {
		if i+1 < len(leaves) && l.next != leaves[i+1] {
			return fmt.Errorf("leaf %d next pointer does not match tree order", i)
		}
		if i+1 == len(leaves) && l.next != nil {
			return fmt.Errorf("last leaf has a next pointer")
		}
		for _, k := range l.keys {
			if !first && bytes.Compare(prev, k) >= 0 {
				return fmt.Errorf("leaf chain not ascending at %q", k)
			}
			prev, first = k, false
			count++
		}
	}
	if count != t.n {
		return fmt.Errorf("leaf chain holds %d keys, Len() = %d", count, t.n)
	}
	return nil
}
