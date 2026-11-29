package storage

// Store is the in-memory index of the KV. Keys are compared with bytes.Compare.
//
// Set copies key and val, so callers may reuse their buffers. Slices returned
// by Get and passed to Scan callbacks are internal: callers must not modify them.
type Store interface {
	Get(key []byte) (val []byte, ok bool)
	Set(key, val []byte) // insert or overwrite
	Del(key []byte) (deleted bool)
	// Scan calls fn for every key in [start, end) in ascending key order.
	// start == nil (or empty) means "from the smallest key"; end == nil means
	// "no upper bound". Stops early if fn returns false. fn must not mutate
	// the store.
	Scan(start, end []byte, fn func(key, val []byte) bool)
	Len() int
}

// defaultStore returns the store used by Open: the B+tree.
func defaultStore() Store { return NewBTreeStore() }
