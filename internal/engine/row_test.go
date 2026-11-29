package engine

import (
	"bytes"
	"math"
	"math/rand"
	"testing"

	"dbonthego/internal/types"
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

func intCell(v int64) types.Cell  { return types.Cell{Type: types.TypeI64, I64: v} }
func strCell(v string) types.Cell { return types.Cell{Type: types.TypeStr, Str: []byte(v)} }

func TestPrefixEnd(t *testing.T) {
	cases := []struct{ in, want string }{
		{"ab", "ac"}, {"a\xff", "b"}, {"a\xff\xff", "b"},
	}
	for _, c := range cases {
		in := []byte(c.in)
		got := prefixEnd(in)
		if string(got) != c.want {
			t.Errorf("prefixEnd(%q) = %q, want %q", c.in, got, c.want)
		}
		if string(in) != c.in {
			t.Errorf("input mutated: %q -> %q", c.in, in)
		}
	}
	for _, in := range []string{"\xff", "\xff\xff", ""} {
		if got := prefixEnd([]byte(in)); got != nil {
			t.Errorf("prefixEnd(%q) = %q, want nil", in, got)
		}
	}
	if prefixEnd(nil) != nil {
		t.Error("prefixEnd(nil) should be nil")
	}
}

func TestPrefixEndProperty(t *testing.T) {
	r := rand.New(rand.NewSource(4))
	rb := func() []byte {
		alpha := []byte{0x00, 0x01, 'a', 0xfe, 0xff}
		b := make([]byte, r.Intn(5))
		for i := range b {
			b[i] = alpha[r.Intn(len(alpha))]
		}
		return b
	}
	for i := 0; i < 5000; i++ {
		p, s := rb(), rb()
		end := prefixEnd(p)
		if end == nil {
			continue
		}
		k := append(append([]byte{}, p...), s...)
		if bytes.Compare(k, end) >= 0 {
			t.Fatalf("p=%x s=%x end=%x", p, s, end)
		}
	}
}

func TestPrefixes(t *testing.T) {
	if !bytes.Equal(rowPrefix("t"), []byte("\x01t\x00")) {
		t.Error("rowPrefix")
	}
	if !bytes.Equal(indexPrefix("t", "i"), []byte("\x02t\x00i\x00")) {
		t.Error("indexPrefix")
	}
}

func testSchema() *Schema {
	return &Schema{
		Table: "t",
		Cols: []types.Column{
			{Name: "v", Type: types.TypeStr},
			{Name: "b", Type: types.TypeStr},
			{Name: "a", Type: types.TypeI64},
			{Name: "w", Type: types.TypeI64},
		},
		PKey: []int{2, 1},
	}
}

func TestRowKeyRoundTrip(t *testing.T) {
	schema := testSchema()
	r := rand.New(rand.NewSource(5))
	for i := 0; i < 1000; i++ {
		row := Row{strCell("x"), strCell(randStr(r)), intCell(randInt(r)), intCell(7)}
		key := row.EncodeKey(schema)
		got := schema.NewRow()
		if err := got.DecodeKey(schema, key); err != nil {
			t.Fatal(err)
		}
		if got[2].I64 != row[2].I64 || !bytes.Equal(got[1].Str, row[1].Str) {
			t.Fatalf("got %+v want %+v", got, row)
		}
		if err := got.DecodeKey(schema, append(key, 0)); err == nil {
			t.Fatal("expected trailing garbage error")
		}
	}
	if err := schema.NewRow().DecodeKey(schema, []byte("t\x00")); err == nil {
		t.Fatal("expected bad key error")
	}
}

func TestRowKeyOrderAndRange(t *testing.T) {
	schema := testSchema()
	r := rand.New(rand.NewSource(6))
	mk := func() (Row, int64, string) {
		a, b := randInt(r), randStr(r)
		return Row{strCell(""), strCell(b), intCell(a), intCell(0)}, a, b
	}
	lo, hi := rowPrefix("t"), prefixEnd(rowPrefix("t"))
	for i := 0; i < 5000; i++ {
		r1, a1, b1 := mk()
		r2, a2, b2 := mk()
		// pk order: schema column order -> column 1 (string b) first, then column 2 (int a)
		want := bytes.Compare([]byte(b1), []byte(b2))
		if want == 0 {
			switch {
			case a1 < a2:
				want = -1
			case a1 > a2:
				want = 1
			}
		}
		k1, k2 := r1.EncodeKey(schema), r2.EncodeKey(schema)
		if got := bytes.Compare(k1, k2); got != want {
			t.Fatalf("(%q,%d) vs (%q,%d): got %d want %d", b1, a1, b2, a2, got, want)
		}
		if bytes.Compare(k1, lo) < 0 || bytes.Compare(k1, hi) >= 0 {
			t.Fatalf("key %x outside table range", k1)
		}
		for _, other := range []string{"t2", "ta", "t0", "s"} {
			olo, ohi := rowPrefix(other), prefixEnd(rowPrefix(other))
			if bytes.Compare(k1, olo) >= 0 && bytes.Compare(k1, ohi) < 0 {
				t.Fatalf("key %x inside range of %q", k1, other)
			}
		}
	}
}
