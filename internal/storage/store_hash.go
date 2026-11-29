package storage

import (
	"bytes"
	"slices"
)

// HashStore wraps a Go map. Point operations are O(1), but ordered access is
// deliberately suboptimal: Scan collects and sorts the matching keys, O(n log n).
type HashStore struct {
	m map[string][]byte
}

// NewHashStore returns an empty HashStore.
func NewHashStore() *HashStore { return &HashStore{m: map[string][]byte{}} }

// Get returns the value stored under key.
func (s *HashStore) Get(key []byte) ([]byte, bool) {
	val, ok := s.m[string(key)]
	return val, ok
}

// Set stores a copy of val under key.
func (s *HashStore) Set(key, val []byte) {
	s.m[string(key)] = bytes.Clone(val)
}

// Del removes key and reports whether it existed.
func (s *HashStore) Del(key []byte) bool {
	_, ok := s.m[string(key)]
	delete(s.m, string(key))
	return ok
}

// Scan calls fn for every key in [start, end) in ascending order.
func (s *HashStore) Scan(start, end []byte, fn func(key, val []byte) bool) {
	if end != nil && bytes.Compare(start, end) >= 0 {
		return
	}
	keys := make([]string, 0, len(s.m))
	for k := range s.m {
		if k >= string(start) && (end == nil || k < string(end)) {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	for _, k := range keys {
		if !fn([]byte(k), s.m[k]) {
			return
		}
	}
}

// Len returns the number of keys.
func (s *HashStore) Len() int { return len(s.m) }
