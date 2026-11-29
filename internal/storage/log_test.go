package storage

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func openKV(t *testing.T, impl storeImpl, path string) *KV {
	t.Helper()
	kv := &KV{log: Log{FileName: path}, newStore: impl.new}
	if err := kv.Open(); err != nil {
		t.Fatal(err)
	}
	return kv
}

func dumpKV(kv *KV) (keys, vals []string) {
	kv.Scan(nil, nil, func(k, v []byte) bool {
		keys = append(keys, string(k))
		vals = append(vals, string(v))
		return true
	})
	return
}

func fileSize(t *testing.T, path string) int64 {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return st.Size()
}

func set(k, v string) Op { return Op{Key: []byte(k), Val: []byte(v)} }
func del(k string) Op    { return Op{Key: []byte(k), Deleted: true} }

func mustApply(t *testing.T, kv *KV, ops ...Op) {
	t.Helper()
	if err := kv.Apply(ops); err != nil {
		t.Fatal(err)
	}
}

func wantState(t *testing.T, kv *KV, keys, vals []string) {
	t.Helper()
	k, v := dumpKV(kv)
	if !slices.Equal(k, keys) || !slices.Equal(v, vals) {
		t.Fatalf("state = %v %v, want %v %v", k, v, keys, vals)
	}
}

func TestLogRecovery(t *testing.T) {
	for _, impl := range storeImpls {
		t.Run(impl.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "x.db")
			kv := openKV(t, impl, path)
			mustApply(t, kv, set("a", "1"), set("b", "2"), set("c", "3"))
			mustApply(t, kv, set("x", "old"), del("x"), set("x", "new"), del("b"))
			mustApply(t, kv, set("y", "1"), del("y"))
			mustApply(t, kv, set("e", ""))
			keys, vals := dumpKV(kv)
			if want := []string{"a", "c", "e", "x"}; !slices.Equal(keys, want) {
				t.Fatalf("keys = %v, want %v", keys, want)
			}
			kv.Close()
			kv = openKV(t, impl, path)
			defer kv.Close()
			wantState(t, kv, keys, vals)
		})
	}
}

func TestLogAtomicity(t *testing.T) {
	for _, impl := range storeImpls {
		t.Run(impl.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "x.db")
			kv := openKV(t, impl, path)
			mustApply(t, kv, set("a", "1"), set("b", "2"))
			endA := fileSize(t, path)
			mustApply(t, kv, set("c", "3"), del("a"), set("d", "4"))
			endB := fileSize(t, path)
			kv.Close()

			for _, cut := range []int64{endA + 1, endA + 5, (endA + endB) / 2, endB - 1} {
				data, _ := os.ReadFile(path)
				p := filepath.Join(t.TempDir(), "y.db")
				os.WriteFile(p, data[:cut], 0o644)
				kv := openKV(t, impl, p)
				wantState(t, kv, []string{"a", "b"}, []string{"1", "2"})
				kv.Close()
				if got := fileSize(t, p); got != endA {
					t.Fatalf("cut %d: size = %d, want %d", cut, got, endA)
				}
			}
		})
	}
}

func TestLogBadChecksum(t *testing.T) {
	for _, impl := range storeImpls {
		t.Run(impl.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "x.db")
			kv := openKV(t, impl, path)
			mustApply(t, kv, set("a", "1"))
			endA := fileSize(t, path)
			mustApply(t, kv, set("b", "2"), set("c", "3"))
			kv.Close()

			data, _ := os.ReadFile(path)
			data[len(data)-2] ^= 0xff
			os.WriteFile(path, data, 0o644)

			kv = openKV(t, impl, path)
			wantState(t, kv, []string{"a"}, []string{"1"})
			kv.Close()
			if got := fileSize(t, path); got != endA {
				t.Fatalf("size = %d, want %d", got, endA)
			}
		})
	}
}

func TestLogGarbageTail(t *testing.T) {
	garbages := map[string][]byte{
		"short":    {1, 2, 3},
		"bytes":    []byte("this is garbage that is longer than a header"),
		"hugelen":  {0, 0, 0, 0, 0xff, 0xff, 0xff, 0xff, 1, 2, 3},
		"zeroed":   make([]byte, 64),
		"hugeonly": {9, 9, 9, 9, 0xff, 0xff, 0xff, 0xff},
	}
	for _, impl := range storeImpls {
		for name, garbage := range garbages {
			t.Run(impl.name+"/"+name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "x.db")
				kv := openKV(t, impl, path)
				mustApply(t, kv, set("a", "1"), set("b", "2"))
				mustApply(t, kv, del("a"), set("c", "3"))
				kv.Close()

				f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
				if err != nil {
					t.Fatal(err)
				}
				f.Write(garbage)
				f.Close()

				kv = openKV(t, impl, path)
				wantState(t, kv, []string{"b", "c"}, []string{"2", "3"})
				mustApply(t, kv, set("d", "4"))
				kv.Close()

				kv = openKV(t, impl, path)
				defer kv.Close()
				wantState(t, kv, []string{"b", "c", "d"}, []string{"2", "3", "4"})
			})
		}
	}
}

func TestApplyEmptyWritesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.db")
	kv := openKV(t, storeImpls[0], path)
	defer kv.Close()
	mustApply(t, kv, set("a", "1"))
	before := fileSize(t, path)
	if err := kv.Apply(nil); err != nil {
		t.Fatal(err)
	}
	if err := kv.Apply([]Op{}); err != nil {
		t.Fatal(err)
	}
	if got := fileSize(t, path); got != before {
		t.Fatalf("size = %d, want %d", got, before)
	}
}

func TestCreateFileSyncNestedDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sub", "deeper")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	fp, err := createFileSync(filepath.Join(dir, "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	fp.Close()
}
