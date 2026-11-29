package storage

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestKVScanAndReopen(t *testing.T) {
	for _, impl := range storeImpls {
		t.Run(impl.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "x.db")
			open := func() *KV {
				kv := &KV{log: Log{FileName: path}, newStore: impl.new}
				if err := kv.Open(); err != nil {
					t.Fatal(err)
				}
				return kv
			}
			dump := func(kv *KV) (keys, vals []string) {
				kv.Scan(nil, nil, func(k, v []byte) bool {
					keys = append(keys, string(k))
					vals = append(vals, string(v))
					return true
				})
				return
			}

			kv := open()
			for _, k := range []string{"c", "a", "d", "b"} {
				if _, err := kv.Set([]byte(k), []byte("v"+k)); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := kv.Set([]byte("a"), []byte("v2")); err != nil {
				t.Fatal(err)
			}
			if del, err := kv.Del([]byte("d")); err != nil || !del {
				t.Fatalf("del d: %v %v", del, err)
			}
			keys, vals := dump(kv)
			if want := []string{"a", "b", "c"}; !slices.Equal(keys, want) {
				t.Fatalf("keys = %v, want %v", keys, want)
			}
			if want := []string{"v2", "vb", "vc"}; !slices.Equal(vals, want) {
				t.Fatalf("vals = %v, want %v", vals, want)
			}
			if err := kv.Close(); err != nil {
				t.Fatal(err)
			}

			kv = open()
			defer kv.Close()
			keys2, vals2 := dump(kv)
			if !slices.Equal(keys, keys2) || !slices.Equal(vals, vals2) {
				t.Fatalf("after reopen: %v %v, want %v %v", keys2, vals2, keys, vals)
			}
		})
	}
}
