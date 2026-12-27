// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package core

import (
	"strings"
	"testing"
	"unsafe"

	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestGetRaw(*testing.T) {
	hdr := SimpleHeader([]string{"one", "two", "two_lower!"})
	var rb RecordBuilder
	rb.Add(SuStr("hello"))
	rb.Add(SuStr("Hello World"))
	rec := rb.Build()
	row := NewRow(rec)
	assert.This(row.GetRaw(hdr, "one")).Is(Pack(SuStr("hello")))
	assert.This(row.GetRaw(hdr, "two")).Is(Pack(SuStr("Hello World")))
	assert.This(row.GetRaw(hdr, "two_lower!")).Is(Pack(SuStr("hello world")))
}

func TestRowSameAs(t *testing.T) {
	rec := new(RecordBuilder).Add(SuStr("hello")).Build()
	copy := Record(strings.Clone(string(rec)))
	test := func(row, other Row, expected bool) {
		t.Helper()
		assert.T(t).This(row.EqualRecs(other)).Is(expected)
	}
	test(NewRow(rec).With(""), NewRow(copy).With(""), true)
	test(NewRow(rec), NewRow(copy).With(""), false)
	test(NewRow(rec), NewRow("\x00"), false)
	test(NewRow(""), NewRow("\x00"), false)
	test(Row{}, Row{}, true)
}

func TestRowGet(t *testing.T) {
	test := func(rec Record) {
		t.Helper()
		row := NewRow(rec)
		assert.T(t).This(row.Len()).Is(1)
		assert.T(t).This(row.Get(0)).Is(rec)
		if rec != "" {
			assert.T(t).That(unsafe.StringData(string(row.Get(0))) == unsafe.StringData(string(rec)))
		} else {
			assert.T(t).This(row.Ptrs.Get(0) == nil).Is(true)
		}
		assert.T(t).This(testing.AllocsPerRun(100, func() {
			_ = row.Get(0)
		})).Is(0)
		assert.T(t).This(testing.AllocsPerRun(100, func() {
			row = NewRow(rec)
		})).Is(0)
		row = NewRow("").With(rec).With("\x00")
		assert.T(t).This(row.Get(1)).Is(rec)
		assert.T(t).This(testing.AllocsPerRun(100, func() {
			_ = row.Get(1)
		})).Is(0)
	}
	test("")
	s := strings.Clone("not a record")
	test(Record(s[:0]))
	test("\x00")
	test(new(RecordBuilder).Add(SuStr("hello")).Build())
	test(new(RecordBuilder).Add(SuStr(strings.Repeat("a", 256))).Build())
	test(new(RecordBuilder).Add(SuStr(strings.Repeat("a", 65536))).Build())
	row := NewRow("\x00")
	assert.T(t).This(func() { row.Get(-1) }).Panics("index out of range")
	assert.T(t).This(func() { row.Get(1) }).Panics("index out of range")
}

func TestJoinRows(t *testing.T) {
	rec1 := new(RecordBuilder).Add(SuStr("one")).Build()
	rec2 := new(RecordBuilder).Add(SuStr("two")).Build()
	one := NewRow(rec1)
	two := NewRow(rec2).With("")
	row := JoinRows(one, two)
	assert.T(t).This(row.Len()).Is(3)
	assert.T(t).This(row.Get(0)).Is(rec1)
	assert.T(t).This(row.Get(1)).Is(rec2)
	assert.T(t).This(row.Get(2)).Is(Record(""))
	assert.T(t).This(one.Len()).Is(1)
	assert.T(t).This(two.Len()).Is(2)
	assert.T(t).This(JoinRows(Row{}, one).EqualRecs(one)).Is(true)
	assert.T(t).This(JoinRows(one, Row{}).EqualRecs(one)).Is(true)
	assert.T(t).This(JoinRows(Row{}, Row{}).Len()).Is(0)
	assert.T(t).This(Row{}.With(rec1).EqualRecs(one)).Is(true)
	assert.T(t).This(row.String()).Is("[{\"one\"} {\"two\"} {}]")
}

func TestRowUnion(t *testing.T) {
	hdr := NewHeader([][]string{{"one"}, {"one"}}, []string{"one"})
	rec := new(RecordBuilder).Add(SuStr("value")).Build()
	test := func(row Row, expected string) {
		t.Helper()
		assert.T(t).This(row.GetRaw(hdr, "one")).Is(expected)
	}
	test(NewRow(rec).With(""), Pack(SuStr("value")))
	test(NewRow("").With(rec), Pack(SuStr("value")))
	test(NewRow("").With(""), "")
}

func TestRowGetRawAt(t *testing.T) {
	fields := [][]string{{"a", "-", "f"}, {"b"}, {"b", "a"}}
	hdr := NewHeader(fields, []string{"a", "b", "f", "a_lower!", "none"})
	mk := func(vals ...string) Record {
		var rb RecordBuilder
		for _, val := range vals {
			rb.AddRaw(val)
		}
		return rb.Build()
	}
	a, b := Pack(SuStr("Aa")), Pack(SuStr("Bb"))
	at := hdr.FieldsAt(hdr.Columns)
	test := func(row Row, fast ...bool) {
		t.Helper()
		for i, col := range hdr.Columns {
			raw, ok := row.GetRawAt(at[i])
			assert.T(t).Msg(row, col).This(ok).Is(fast[i])
			if ok {
				assert.T(t).Msg(row, col).
					This(raw).Is(row.GetRawVal(hdr, col, nil, nil))
			}
		}
	}
	// columns are a, b, f, a_lower!, none
	test(NewRow(mk(a, "", b)).With(mk(b)).With(""), true, true, true, false, false)
	test(NewRow(mk(a, "", PackForwardTo("none"))).With(mk(b)).With(""),
		true, true, false, false, false)
	test(NewRow(mk()).With(mk()).With(mk()), true, true, true, false, false)
	// the other side of a union
	test(NilsRow(2).With(mk(b, a)), false, false, false, false, false)
}

func TestHeaderGetFields(t *testing.T) {
	test := func(fields [][]string, expected []string) {
		t.Helper()
		hdr := NewHeader(fields, nil)
		assert.T(t).This(hdr.GetFields()).Is(expected)
	}
	test([][]string{{"-", "a", "-", "b", "-"}}, []string{"-", "a", "-", "b", "-"})
	test([][]string{{"-", "a", "-"}, {"a", "-", "b"}, {"-", "b", "c"}},
		[]string{"-", "a", "-", "b", "c"})
	test([][]string{{}, {"-", "a", "b"}, {"b", "-", "c"}}, []string{"a", "b", "c"})
}

func TestHeaderPhysical(t *testing.T) {
	test := func(fields [][]string, expected []string) {
		t.Helper()
		hdr := NewHeader(fields, expected)
		assert.T(t).This(hdr.Physical()).Is(expected)
	}
	test(nil, []string{})
	test([][]string{{}}, []string{})
	test([][]string{{"a", "b"}}, []string{"a", "b"})
	test([][]string{{"-", "a", "-", "b", "-"}}, []string{"a", "b"})
	test([][]string{{"-", "-"}}, []string{})
	test([][]string{{"a", "b"}, {"b", "c"}}, []string{"a", "b", "c"})
	test([][]string{{"-", "a", "-"}, {"a", "-", "b"}, {"b", "c"}},
		[]string{"a", "b", "c"})
	test([][]string{{}, {"a", "b"}, {"b", "c"}}, []string{"a", "b", "c"})
}

func BenchmarkRow_GetRawVal(b *testing.B) {
	var row Row
	hdr := SimpleHeader([]string{"foo", "bar"})
	for b.Loop() {
		row.GetRawVal(hdr, "baz", nil, nil)
	}
}
