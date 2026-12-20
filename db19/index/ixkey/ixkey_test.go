// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package ixkey

import (
	"math/rand"
	"strings"
	"testing"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestEncoder(t *testing.T) {
	assert := assert.T(t).This
	enc := Encoder{}
	enc.Add("a")
	enc.Add("b")
	assert(enc.String()).Is("a\x00\x00b")
	enc.Add("a")
	enc.Add("b")
	enc.Add("c")
	assert(enc.String()).Is("a\x00\x00b\x00\x00c")
	enc.Add("a\x00b")
	enc.Add("c")
	assert(enc.String()).Is("a\x00\x01b\x00\x00c")
	enc.Add("a")
	enc.Add("")
	enc.Add("")
	assert(enc.String()).Is("a") // trailing separator trimmed
}

func TestKey(t *testing.T) {
	assert := assert.T(t).This

	// no escape for single field
	assert(key(mkrec("a\x00b"), []int{0}, nil)).Is("a\x00b")

	fields := []int{0, 1, 2}
	for _, flds2 := range [][]int{nil, {1, 2}} {
		assert(key(mkrec("a", "b"), []int{}, flds2)).Is("")
		assert(key(mkrec("a", "b"), []int{0}, flds2)).Is("a")
		assert(key(mkrec("a", "b"), []int{1}, flds2)).Is("b")
		assert(key(mkrec("a", "b"), []int{0, 1}, flds2)).Is("a\x00\x00b")
		assert(key(mkrec("a", "b"), []int{1, 0}, flds2)).Is("b\x00\x00a")

		// omit trailing empty fields
		assert(key(mkrec("a", "b", "c"), fields, flds2)).Is("a\x00\x00b\x00\x00c")
		assert(key(mkrec("a", "", "c"), fields, flds2)).Is("a\x00\x00\x00\x00c")
		assert(key(mkrec("", "", "c"), fields, flds2)).Is("\x00\x00\x00\x00c")
		assert(key(mkrec("a", "b", ""), fields, flds2)).Is("a\x00\x00b")
		assert(key(mkrec("a", "", ""), fields, flds2)).Is("a")

		// escaping
		first := []int{0, 1}
		assert(key(mkrec("ab"), first, flds2)).Is("ab")
		assert(key(mkrec("a\x00b"), first, flds2)).Is("a\x00\x01b")
		assert(key(mkrec("\x00ab"), first, flds2)).Is("\x00\x01ab")
		assert(key(mkrec("a\x00\x00b"), first, flds2)).Is("a\x00\x01\x00\x01b")
		assert(key(mkrec("a\x00\x01b"), first, flds2)).Is("a\x00\x01\x01b")
		assert(key(mkrec("ab\x00"), first, flds2)).Is("ab\x00\x01")
		assert(key(mkrec("ab\x00\x00"), first, flds2)).Is("ab\x00\x01\x00\x01")
	}

	// fields2
	fields2 := []int{3, 4}
	assert(key(mkrec("", "", ""), fields, nil)).Is("")
	assert(key(mkrec("", "", "", "a", "b"), fields, fields2)).
		Is("\x00\x00\x00\x00\x00\x00a\x00\x00b")
	assert(key(mkrec("x", "", "", "a", "b"), fields, fields2)).
		Is("x")
}

func key(rec Record, flds, flds2 []int) string {
	spec := Spec{Fields: flds, Fields2: flds2}
	k := spec.Key(rec)
	if len(flds) > 1 && len(flds2) == 0 {
		enc := Encoder{}
		for _, f := range flds {
			enc.Add(rec.GetRaw(f))
		}
		assert.This(enc.String()).Is(k)
	}
	return k
}

func mkrec(args ...string) Record {
	var b RecordBuilder
	for _, a := range args {
		b.AddRaw(a)
	}
	return b.Build()
}

const m = 3

func TestHasObject(t *testing.T) {
	rec := new(RecordBuilder).
		Add(SuStr("a")).
		Add(SuObjectOf(One)).
		Add(NewSuRecord()).
		Add(EmptyStr).
		Build()
	test := func(expected bool, flds ...int) {
		t.Helper()
		assert.T(t).This((&Spec{Fields: flds}).HasObject(rec)).Is(expected)
	}
	test(false)
	test(false, 0)
	test(false, 0, 3)
	test(false, 9)  // past the end of the record
	test(false, -2) // field 0 _lower!
	test(true, 1)
	test(true, 2)
	test(true, 0, 1)
	test(true, -3) // field 1 _lower!
}

func TestKeyBug(t *testing.T) {
	fields := []int{0}
	fields2 := []int{1}
	k1 := key(mkrec("", "foo"), fields, fields2)
	k2 := key(mkrec("\x00\x00foo"), fields, fields2)
	assert.T(t).That(k1 != k2)
}

func TestRandom(t *testing.T) {
	assert := assert.T(t).This
	var n = 100000
	if testing.Short() {
		n = 10000
	}
	fields := []int{0, 1, 2}
	for range n {
		x := gen()
		y := gen()
		yenc := key(y, fields, nil)
		xenc := key(x, fields, nil)
		assert(xenc < yenc).Is(lt(x, y))
		assert(strings.Compare(xenc, yenc)).Is(compare(x, y, fields, nil))
	}
}

func compare(r1, r2 Record, flds, flds2 []int) int {
	spec := Spec{Fields: flds, Fields2: flds2}
	return spec.Compare(r1, r2)
}

func gen() Record {
	var b RecordBuilder
	for range m {
		x := make([]byte, rand.Intn(6)+1)
		for j := range x {
			x[j] = byte(rand.Intn(4)) // 25% zeros
		}
		b.AddRaw(string(x))
	}
	return b.Build()
}

func lt(x Record, y Record) bool {
	for i := range min(x.Len(), y.Len()) {
		if cmp := strings.Compare(x.GetRaw(i), y.GetRaw(i)); cmp != 0 {
			return cmp < 0
		}
	}
	return x.Len() < y.Len()
}

func TestDup(t *testing.T) {
	var enc Encoder
	enc2 := enc.Dup()
	enc2.Add("foo")
	s := enc2.String()
	x := Decode(s)
	assert.T(t).This(len(x)).Is(1)
	assert.T(t).This(x[0]).Is("foo")
}

func TestDecode(t *testing.T) {
	assert.T(t).This(Decode("")).Is(nil)
	assert.T(t).This(Decode("foo")).Is([]string{"foo"})
	assert.T(t).This(Decode("\x00\x00")).Is([]string{"", ""})
	assert.T(t).This(Decode("foo\x00\x00bar")).Is([]string{"foo", "bar"})
	var enc Encoder
	enc.Add("\x00\x01")
	enc.Add("\x01\x00")
	s := enc.String()
	assert.T(t).This(Decode(s)).Is([]string{"\x00\x01", "\x01\x00"})
}

func TestDecode1(t *testing.T) {
	test := func(comp string, i int, expected string) {
		assert.T(t).This(Decode1(comp, i)).Is(expected)
	}

	// Empty string
	test("", 0, "")
	test("", 1, "")

	// Negative index
	test("foo", -1, "")
	test("foo\x00\x00bar", -1, "")

	// Single field
	test("foo", 0, "foo")
	test("foo", 1, "")

	// Multiple fields
	test("foo\x00\x00bar", 0, "foo")
	test("foo\x00\x00bar", 1, "bar")
	test("foo\x00\x00bar", 2, "")

	// Three fields
	test("a\x00\x00b\x00\x00c", 0, "a")
	test("a\x00\x00b\x00\x00c", 1, "b")
	test("a\x00\x00b\x00\x00c", 2, "c")
	test("a\x00\x00b\x00\x00c", 3, "")

	// Empty fields
	test("\x00\x00b\x00\x00", 0, "")
	test("\x00\x00b\x00\x00", 1, "b")
	test("\x00\x00b\x00\x00", 2, "")

	// Escaped zero bytes
	test("a\x00\x01b", 0, "a\x00b")
	test("a\x00\x01b\x00\x00c", 0, "a\x00b")
	test("a\x00\x01b\x00\x00c", 1, "c")
	test("\x00\x01\x00\x00\x00\x01", 0, "\x00")
	test("\x00\x01\x00\x00\x00\x01", 1, "\x00")
}

func TestHasPrefix(t *testing.T) {
	assert.T(t).True(HasPrefix("foo", "foo"))
	assert.T(t).False(HasPrefix("foo", "f"))
	assert.T(t).False(HasPrefix("foo", "foob"))
	assert.T(t).True(HasPrefix("foo\x00\x00bar", "foo"))
	assert.T(t).False(HasPrefix("foo\x00\x00bar", "f"))
	assert.T(t).True(HasPrefix("foo\x00\x00bar", "foo\x00\x00bar"))
	assert.T(t).False(HasPrefix("foo\x00\x00bar", "foo\x00\x00ba"))
}

// TestSplitFirstSuffix covers the escaped zero (\x00\x01) and no-separator paths.
func TestSplitFirstSuffix(t *testing.T) {
	// no separator: single-field key returns (key, "")
	f, s := SplitPrefixSuffix("abc", 1)
	assert.T(t).This(f).Is("abc")
	assert.T(t).This(s).Is("")

	// real separator \x00\x00
	f, s = SplitPrefixSuffix("ab\x00\x00cd", 1)
	assert.T(t).This(f).Is("ab")
	assert.T(t).This(s).Is("cd")

	// escaped zero \x00\x01 is not a separator
	f, s = SplitPrefixSuffix("a\x00\x01b\x00\x00c", 1)
	assert.T(t).This(f).Is("a\x00\x01b")
	assert.T(t).This(s).Is("c")
}

func TestMaxEntry(t *testing.T) {
	s := strings.Repeat("x", maxEntry+1)
	rec := mkrec(s)
	assert.T(t).This(func() {
		key(rec, []int{0, 1}, nil)
	}).Panics("index entry too large")
	assert.T(t).This(func() {
		key(rec, []int{0}, nil)
	}).Panics("index entry too large")
	assert.T(t).This(func() {
		var enc Encoder
		enc.Add(s)
	}).Panics("index entry too large")
	assert.T(t).This(func() {
		row := NewRow(rec)
		cols := []string{"x"}
		hdr := SimpleHeader(cols)
		Make(row, hdr, cols, nil, nil)
	}).Panics("index entry too large")
	assert.T(t).This(func() {
		s := strings.Repeat("x", maxEntry-1)
		rec := mkrec(s, s)
		row := NewRow(rec)
		cols := []string{"x", "y"}
		hdr := SimpleHeader(cols)
		Make(row, hdr, cols, nil, nil)
	}).Panics("index entry too large")
}

func TestTruncFunc(t *testing.T) {
	testTruncFunc := func(spec1, spec2 Spec, comp, expected string) {
		truncFunc := TruncFunc(spec1, spec2)
		assert.T(t).This(truncFunc(comp)).Is(expected)
	}

	// single to single
	testTruncFunc(
		Spec{Fields: []int{0}},
		Spec{Fields: []int{0}},
		"foo",
		"foo")

	// multi to single
	testTruncFunc(
		Spec{Fields: []int{0, 1, 2}},
		Spec{Fields: []int{0}},
		"a\x00\x00b\x00\x00c",
		"a")

	// multi to single with escaped zeros
	testTruncFunc(
		Spec{Fields: []int{0, 1, 2}},
		Spec{Fields: []int{0}},
		"a\x00\x01b\x00\x00c\x00\x00d",
		"a\x00b")

	// multi to multi same length
	testTruncFunc(
		Spec{Fields: []int{0, 1, 2}},
		Spec{Fields: []int{0, 1, 2}},
		"a\x00\x00b\x00\x00c",
		"a\x00\x00b\x00\x00c")

	// multi to multi fewer fields (3 to 2)
	testTruncFunc(
		Spec{Fields: []int{0, 1, 2}},
		Spec{Fields: []int{0, 1}},
		"a\x00\x00b\x00\x00c",
		"a\x00\x00b")

	// multi to multi fewer fields (4 to 2)
	testTruncFunc(
		Spec{Fields: []int{0, 1, 2, 3}},
		Spec{Fields: []int{0, 1}},
		"a\x00\x00b\x00\x00c\x00\x00d",
		"a\x00\x00b")

	// with empty fields
	testTruncFunc(
		Spec{Fields: []int{0, 1, 2, 3}},
		Spec{Fields: []int{0, 1}},
		"\x00\x00b\x00\x00c\x00\x00d",
		"\x00\x00b")

	// with escaped zeros in multiple fields
	testTruncFunc(
		Spec{Fields: []int{0, 1, 2, 3}},
		Spec{Fields: []int{0, 1}},
		"a\x00\x01x\x00\x00b\x00\x01y\x00\x00c\x00\x00d",
		"a\x00\x01x\x00\x00b\x00\x01y")

	// the result must be the same as building the key with the shorter spec
	for _, newFormat := range []bool{false, true} {
		withFormat(newFormat, func() {
			testRec := func(spec1 Spec, vals ...string) {
				t.Helper()
				rec := mkrec(vals...)
				spec2 := Spec{Fields: []int{0, 1}}
				testTruncFunc(spec1, spec2, spec1.Key(rec), spec2.Key(rec))
			}
			for _, a := range []string{"", "a", "a\x00"} {
				for _, b := range []string{"", "b", "\x00"} {
					testRec(Spec{Fields: []int{0, 1}}, a, b)
					testRec(Spec{Fields: []int{0, 1, 2}}, a, b, "c")
					testRec(Spec{Fields: []int{0, 1, 2}}, a, b, "")
					// unique index
					testRec(Spec{Fields: []int{0, 1}, Fields2: []int{2}},
						a, b, "c")
				}
			}
		})
	}
}

func TestJoinPrefixSuffix(t *testing.T) {
	assert := assert.T(t).This

	// full prefix (n-1 separators): join adds exactly one Sep
	assert(JoinPrefixSuffix("a\x00\x00b", 2, "c")).Is("a\x00\x00b\x00\x00c")
	assert(JoinPrefixSuffix("a\x00\x00b\x00\x00c", 3, "d")).Is("a\x00\x00b\x00\x00c\x00\x00d")

	// partial prefix (fewer than n-1 separators): missing Sep are added
	assert(JoinPrefixSuffix("a", 2, "c")).Is("a\x00\x00\x00\x00c")
	assert(JoinPrefixSuffix("a", 3, "d")).Is("a\x00\x00\x00\x00\x00\x00d")
	assert(JoinPrefixSuffix("a\x00\x00b", 3, "d")).Is("a\x00\x00b\x00\x00\x00\x00d")

	// split-then-join: SplitPrefixSuffix then JoinPrefixSuffix recovers prefix and suffix
	check := func(key string, n int) {
		t.Helper()
		p, s := SplitPrefixSuffix(key, n)
		rejoined := JoinPrefixSuffix(p, n, s)
		// For a full key, split+join should recover something that splits the same way
		p2, s2 := SplitPrefixSuffix(rejoined, n)
		assert(p2).Is(p)
		assert(s2).Is(s)
	}
	check("a\x00\x00b\x00\x00c", 2)
	check("a\x00\x00b\x00\x00c", 1)
	check("a", 2)          // short key: prefix="a", suffix=""
	check("a\x00\x00b", 3) // 2-field key for 3-field prefix: prefix="a\x00\x00b", suffix=""

	// The key use case: JoinPrefixSuffix correctly positions for partial prefix seek
	// For partial prefix "a" (1 field) with n=2, seek target for suffix "m" must be
	// "a\x00\x00\x00\x00m" (not "a\x00\x00m" which would skip groups like "a\x00\x00c")
	target := JoinPrefixSuffix("a", 2, "m")
	assert(target).Is("a\x00\x00\x00\x00m")
	// "a\x00\x00c\x00\x00m" sorts before "a\x00\x00m" but after "a\x00\x00\x00\x00m"
	assert(target <= "a\x00\x00c\x00\x00m").Is(true) // target does NOT skip group "a,c"
}

func BenchmarkJoinPrefixSuffix(b *testing.B) {
	prefixes := []string{
		"a",
		"a\x00\x00b",
		"a\x00\x00",
		"a\x00\x00\x00\x00",
		"a\x00\x00\x00\x00b",
	}
	suffix := "suffix"
	nVals := []int{3, 5, 7}

	for b.Loop() {
		for _, prefix := range prefixes {
			for _, n := range nVals {
				JoinPrefixSuffix(prefix, n, suffix)
			}
		}
	}
}
