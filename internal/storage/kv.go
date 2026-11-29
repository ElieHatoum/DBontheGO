// Package storage is a log-structured key-value store: an append-only,
// checksummed write-ahead log (Log) replayed into a pluggable in-memory
// ordered index (Store). KV combines the two.
package storage

import (
	"bufio"
	"bytes"
	"io"
	"os"
)

// KV is a key-value store persisted in a log file. Reads are served from the
// in-memory Store; every write is appended to the log first.
type KV struct {
	log Log
	mem Store

	newStore func() Store // store constructor; nil means defaultStore
}

// NewKV returns a KV over the log file fileName. A nil newStore means the
// default store (the B+tree).
func NewKV(fileName string, newStore func() Store) KV {
	return KV{log: Log{FileName: fileName}, newStore: newStore}
}

// Open opens the log file, builds an empty store and replays the log into it.
func (kv *KV) Open() error {
	if err := kv.log.Open(); err != nil {
		return err
	}
	if kv.newStore == nil {
		kv.newStore = defaultStore
	}
	kv.mem = kv.newStore()
	return kv.log.Replay(kv.applyMem)
}

func (kv *KV) applyMem(ops []Op) {
	for _, op := range ops {
		if op.Deleted {
			kv.mem.Del(op.Key)
		} else {
			kv.mem.Set(op.Key, op.Val)
		}
	}
}

// Apply writes ops as one atomic log record (1 write + 1 fsync), then applies
// them in order to the store.
func (kv *KV) Apply(ops []Op) error {
	if len(ops) == 0 {
		return nil
	}
	if err := kv.log.Write(ops); err != nil {
		return err
	}
	kv.applyMem(ops)
	return nil
}

// Close closes the log file.
func (kv *KV) Close() error { return kv.log.Close() }

// Get returns the value stored under key. The returned slice is internal and
// must not be modified.
func (kv *KV) Get(key []byte) (val []byte, ok bool, err error) {
	val, ok = kv.mem.Get(key)
	return
}

// Set inserts or updates key. It reports whether anything changed; nothing is
// written when the key already holds val.
func (kv *KV) Set(key []byte, val []byte) (updated bool, err error) {
	prev, exist := kv.mem.Get(key)
	updated = !exist || !bytes.Equal(prev, val)
	if updated {
		if err = kv.Apply([]Op{{Key: key, Val: val}}); err != nil {
			return false, err
		}
	}
	return
}

// Del removes key and reports whether it existed.
func (kv *KV) Del(key []byte) (deleted bool, err error) {
	_, deleted = kv.mem.Get(key)
	if deleted {
		if err = kv.Apply([]Op{{Key: key, Deleted: true}}); err != nil {
			return false, err
		}
	}
	return
}

// Scan calls fn for every key in [start, end) in ascending order; see Store.Scan.
func (kv *KV) Scan(start, end []byte, fn func(key, val []byte) bool) {
	kv.mem.Scan(start, end, fn)
}

// compactChunkOps is the maximum number of ops per record written by Compact.
const compactChunkOps = 10_000

// Compact rewrites the log so it holds only the live state: it writes the
// store to <file>.tmp (chunks of at most compactChunkOps ops, one record each),
// fsyncs it, renames it over the log, fsyncs the directory, then switches the
// log to the new file. On error before the rename, the old log stays in use.
func (kv *KV) Compact() error {
	tmpName := kv.log.FileName + ".tmp"
	tmp, err := os.OpenFile(tmpName, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	fail := func(err error) error {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}

	w := bufio.NewWriterSize(tmp, 1<<20)
	var werr error
	chunk := make([]Op, 0, compactChunkOps)
	flush := func() {
		if werr == nil && len(chunk) > 0 {
			_, werr = w.Write(encodeRecord(chunk))
		}
		chunk = chunk[:0]
	}
	kv.mem.Scan(nil, nil, func(key, val []byte) bool {
		chunk = append(chunk, Op{Key: key, Val: val})
		if len(chunk) == compactChunkOps {
			flush()
		}
		return werr == nil
	})
	flush()
	if werr != nil {
		return fail(werr)
	}
	if err = w.Flush(); err != nil {
		return fail(err)
	}
	if err = tmp.Sync(); err != nil {
		return fail(err)
	}
	if err = tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err = os.Rename(tmpName, kv.log.FileName); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	// Switch to the new file; the in-memory store already matches it.
	fp, err := os.OpenFile(kv.log.FileName, os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	if _, err = fp.Seek(0, io.SeekEnd); err != nil {
		_ = fp.Close()
		return err
	}
	old := kv.log.fp
	kv.log.fp = fp
	_ = old.Close()
	return syncDir(kv.log.FileName)
}
