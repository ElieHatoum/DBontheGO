package storage

import (
	"bytes"
	"slices"
	"sort"
)

type sliceEntry struct {
	key, val []byte
}

// SortedSliceStore keeps pairs in a sorted slice. Lookups are O(log n) by
// binary search, but writes are deliberately suboptimal: inserting or deleting
// shifts elements, O(n).
type SortedSliceStore struct {
	ents []sliceEntry
}

// NewSortedSliceStore returns an empty SortedSliceStore.
func NewSortedSliceStore() *SortedSliceStore { return &SortedSliceStore{} }

// find returns the index of the first entry with key >= the given key, and
// whether that entry equals key.
func (s *SortedSliceStore) find(key []byte) (int, bool) {
	i := sort.Search(len(s.ents), func(i int) bool {
		return bytes.Compare(s.ents[i].key, key) >= 0
	})
	return i, i < len(s.ents) && bytes.Equal(s.ents[i].key, key)
}

// Get returns the value stored under key.
func (s *SortedSliceStore) Get(key []byte) ([]byte, bool) {
	if i, ok := s.find(key); ok {
		return s.ents[i].val, true
	}
	return nil, false
}

// Set stores a copy of val under key.
func (s *SortedSliceStore) Set(key, val []byte) {
	i, ok := s.find(key)
	v := bytes.Clone(val)
	if v == nil {
		v = []byte{}
	}
	if ok {
		s.ents[i].val = v
		return
	}
	k := bytes.Clone(key)
	if k == nil {
		k = []byte{}
	}
	s.ents = slices.Insert(s.ents, i, sliceEntry{k, v})
}

// Del removes key and reports whether it existed.
func (s *SortedSliceStore) Del(key []byte) bool {
	i, ok := s.find(key)
	if ok {
		s.ents = slices.Delete(s.ents, i, i+1)
	}
	return ok
}

// Scan calls fn for every key in [start, end) in ascending order.
func (s *SortedSliceStore) Scan(start, end []byte, fn func(key, val []byte) bool) {
	if end != nil && bytes.Compare(start, end) >= 0 {
		return
	}
	i, _ := s.find(start)
	for ; i < len(s.ents); i++ {
		e := s.ents[i]
		if end != nil && bytes.Compare(e.key, end) >= 0 {
			return
		}
		if !fn(e.key, e.val) {
			return
		}
	}
}

// Len returns the number of keys.
func (s *SortedSliceStore) Len() int { return len(s.ents) }
