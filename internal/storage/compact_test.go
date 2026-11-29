package storage

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

type kvState struct{ keys, vals []string }

func dumpKVState(kv *KV) (d kvState) {
	kv.Scan(nil, nil, func(k, v []byte) bool {
		d.keys = append(d.keys, string(k))
		d.vals = append(d.vals, string(v))
		return true
	})
	return
}

func sameState(a, b kvState) bool {
	return slices.Equal(a.keys, b.keys) && slices.Equal(a.vals, b.vals)
}

func fileSizeOf(t *testing.T, path string) int64 {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return st.Size()
}

func TestKVCompact(t *testing.T) {
	for _, impl := range storeImpls {
		t.Run(impl.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "c.db")
			open := func() *KV {
				kv := &KV{log: Log{FileName: path}, newStore: impl.new}
				if err := kv.Open(); err != nil {
					t.Fatal(err)
				}
				return kv
			}
			mustSet := func(kv *KV, k, v string) {
				if _, err := kv.Set([]byte(k), []byte(v)); err != nil {
					t.Fatal(err)
				}
			}
			mustDel := func(kv *KV, k string) {
				if _, err := kv.Del([]byte(k)); err != nil {
					t.Fatal(err)
				}
			}

			kv := open()
			const n = 3000
			for round := 0; round < 3; round++ {
				for i := 0; i < n; i++ {
					mustSet(kv, fmt.Sprintf("k%05d", i), fmt.Sprintf("v%d-%d", i, round))
				}
			}
			for i := 0; i < n; i += 3 {
				mustDel(kv, fmt.Sprintf("k%05d", i))
			}
			before := dumpKVState(kv)
			sizeBefore := fileSizeOf(t, path)
			if err := kv.Compact(); err != nil {
				t.Fatal(err)
			}
			if sz := fileSizeOf(t, path); sz >= sizeBefore {
				t.Fatalf("file not smaller: %d >= %d", sz, sizeBefore)
			}
			if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
				t.Fatalf("tmp file remains: %v", err)
			}
			if !sameState(before, dumpKVState(kv)) {
				t.Fatal("state changed by compaction")
			}

			// writes after compaction persist
			mustSet(kv, "k00001", "new")
			mustSet(kv, "zzz", "last")
			mustDel(kv, "k00002")
			expected := dumpKVState(kv)
			if len(expected.keys) != len(before.keys)+1-1 {
				t.Fatalf("unexpected key count %d", len(expected.keys))
			}
			if err := kv.Close(); err != nil {
				t.Fatal(err)
			}
			kv = open()
			if !sameState(expected, dumpKVState(kv)) {
				t.Fatal("state differs after reopen with post-compaction writes")
			}

			// reopen right after compaction
			if err := kv.Compact(); err != nil {
				t.Fatal(err)
			}
			if err := kv.Close(); err != nil {
				t.Fatal(err)
			}
			kv = open()
			if !sameState(expected, dumpKVState(kv)) {
				t.Fatal("state differs after compact + reopen")
			}
			if err := kv.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestKVCompactChunks(t *testing.T) {
	for _, impl := range storeImpls {
		t.Run(impl.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "c.db")
			open := func() *KV {
				kv := &KV{log: Log{FileName: path}, newStore: impl.new}
				if err := kv.Open(); err != nil {
					t.Fatal(err)
				}
				return kv
			}
			kv := open()
			ops := make([]Op, 25000)
			for i := range ops {
				ops[i] = Op{Key: fmt.Appendf(nil, "k%06d", i), Val: []byte("v")}
			}
			if err := kv.Apply(ops); err != nil {
				t.Fatal(err)
			}
			want := dumpKVState(kv)
			if err := kv.Compact(); err != nil {
				t.Fatal(err)
			}
			if err := kv.Close(); err != nil {
				t.Fatal(err)
			}

			l := Log{FileName: path}
			if err := l.Open(); err != nil {
				t.Fatal(err)
			}
			records := 0
			if err := l.Replay(func([]Op) { records++ }); err != nil {
				t.Fatal(err)
			}
			l.Close()
			if records != 3 {
				t.Fatalf("records = %d, want 3", records)
			}

			kv = open()
			if !sameState(want, dumpKVState(kv)) {
				t.Fatal("state differs after reopen")
			}
			kv.Close()
		})
	}
}

func TestKVCompactEmpty(t *testing.T) {
	for _, impl := range storeImpls {
		t.Run(impl.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "c.db")
			kv := &KV{log: Log{FileName: path}, newStore: impl.new}
			if err := kv.Open(); err != nil {
				t.Fatal(err)
			}
			if err := kv.Compact(); err != nil {
				t.Fatal(err)
			}
			if err := kv.Close(); err != nil {
				t.Fatal(err)
			}
			kv = &KV{log: Log{FileName: path}, newStore: impl.new}
			if err := kv.Open(); err != nil {
				t.Fatal(err)
			}
			if d := dumpKVState(kv); len(d.keys) != 0 {
				t.Fatalf("expected empty, got %d keys", len(d.keys))
			}
			kv.Close()
		})
	}
}
