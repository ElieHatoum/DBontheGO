package types

import (
	"bytes"
	"math"
	"math/rand"
	"testing"
)

var edgeInts = []int64{math.MinInt64, -1, 0, 1, math.MaxInt64}
var edgeStrs = []string{"", "\x00", "\x01", "\x00\x00", "\x01\x00", "\x02", "\xff", "a", "a\x00", "ab"}

func randInt(r *rand.Rand) int64 {
	switch r.Intn(4) {
	case 0:
		return edgeInts[r.Intn(len(edgeInts))]
	case 1:
		return int64(r.Intn(21) - 10)
	default:
		return int64(r.Uint64())
	}
}

func randStr(r *rand.Rand) string {
	if r.Intn(5) == 0 {
		return edgeStrs[r.Intn(len(edgeStrs))]
	}
	alpha := []byte{0x00, 0x01, 0x02, 'a', 'b', 0xff}
	b := make([]byte, r.Intn(5))
	for i := range b {
		b[i] = alpha[r.Intn(len(alpha))]
	}
	return string(b)
}

func intCell(v int64) Cell  { return Cell{Type: TypeI64, I64: v} }
func strCell(v string) Cell { return Cell{Type: TypeStr, Str: []byte(v)} }

func TestCellKeyOrderInts(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for i := 0; i < 5000; i++ {
		a, b := randInt(r), randInt(r)
		ca, cb := intCell(a), intCell(b)
		want := 0
		if a < b {
			want = -1
		} else if a > b {
			want = 1
		}
		if got := bytes.Compare(ca.EncodeKey(nil), cb.EncodeKey(nil)); got != want {
			t.Fatalf("%d vs %d: got %d want %d", a, b, got, want)
		}
	}
}

func TestCellKeyOrderStrings(t *testing.T) {
	r := rand.New(rand.NewSource(2))
	for i := 0; i < 5000; i++ {
		a, b := randStr(r), randStr(r)
		ca, cb := strCell(a), strCell(b)
		want := bytes.Compare([]byte(a), []byte(b))
		if got := bytes.Compare(ca.EncodeKey(nil), cb.EncodeKey(nil)); got != want {
			t.Fatalf("%q vs %q: got %d want %d", a, b, got, want)
		}
	}
}

func TestCellKeyPrefixFree(t *testing.T) {
	r := rand.New(rand.NewSource(3))
	for i := 0; i < 5000; i++ {
		a, b := randStr(r), randStr(r)
		if a != b {
			ca, cb := strCell(a), strCell(b)
			if bytes.HasPrefix(cb.EncodeKey(nil), ca.EncodeKey(nil)) {
				t.Fatalf("%q encoding is a prefix of %q", a, b)
			}
		}
		x, y := randInt(r), randInt(r)
		if x != y {
			cx, cy := intCell(x), intCell(y)
			if bytes.HasPrefix(cy.EncodeKey(nil), cx.EncodeKey(nil)) {
				t.Fatalf("%d encoding is a prefix of %d", x, y)
			}
		}
	}
}

func TestCellKeyRoundTrip(t *testing.T) {
	var buf []byte
	var cells []Cell
	for _, v := range edgeInts {
		cells = append(cells, intCell(v))
	}
	for _, s := range edgeStrs {
		cells = append(cells, strCell(s))
	}
	for i := range cells {
		buf = cells[i].EncodeKey(buf)
	}
	rest := buf
	for i, want := range cells {
		got := Cell{Type: want.Type}
		var err error
		if rest, err = got.DecodeKey(rest); err != nil {
			t.Fatal(err)
		}
		if got.I64 != want.I64 || !bytes.Equal(got.Str, want.Str) {
			t.Fatalf("cell %d: got %+v want %+v", i, got, want)
		}
	}
	if len(rest) != 0 {
		t.Fatalf("leftover %x", rest)
	}
}

func TestCellKeyDecodeFreshSlice(t *testing.T) {
	c := strCell("abc")
	enc := c.EncodeKey(nil)
	d := Cell{Type: TypeStr}
	if _, err := d.DecodeKey(enc); err != nil {
		t.Fatal(err)
	}
	enc[0] = 'z'
	if string(d.Str) != "abc" {
		t.Fatal("decoded string aliases input")
	}
}

func TestCellKeyMalformed(t *testing.T) {
	cases := []struct {
		name string
		typ  CellType
		data []byte
	}{
		{"truncated int", TypeI64, []byte{1, 2, 3}},
		{"empty int", TypeI64, nil},
		{"missing terminator", TypeStr, []byte("abc")},
		{"empty string", TypeStr, nil},
		{"bad escape", TypeStr, []byte{'a', 0x01, 0x03, 0x00}},
		{"escape at end", TypeStr, []byte{'a', 0x01}},
	}
	for _, c := range cases {
		cell := Cell{Type: c.typ}
		if _, err := cell.DecodeKey(c.data); err == nil {
			t.Errorf("%s: expected error", c.name)
		}
	}
}
