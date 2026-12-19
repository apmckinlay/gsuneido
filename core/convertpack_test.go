// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package core

import (
	"testing"
	"unsafe"

	"github.com/apmckinlay/gsuneido/util/assert"
)

// packForm packs v with the given pack format
func packForm(v Packable, newForm bool) string {
	prev := NewPackFormat()
	SetNewPackFormat(newForm)
	defer SetNewPackFormat(prev)
	return Pack(v)
}

func sameStr(s1, s2 string) bool {
	return len(s1) == len(s2) && unsafe.StringData(s1) == unsafe.StringData(s2)
}

// The old and new pack formats are currently the same
// so conversion should return the original.

func TestConvertPackFormat(t *testing.T) {
	test := func(v Packable) {
		t.Helper()
		assert := assert.T(t)
		p := packForm(v, false)
		assert.This(packForm(v, true)).Is(p)
		assert.This(Unpack(p)).Is(v)
		assert.That(sameStr(ConvertPackFormat(p, true), p))
		assert.That(sameStr(ConvertPackFormat(p, false), p))
	}
	d1 := DateFromLiteral("20261218").(SuDate)
	d2 := DateFromLiteral("19991231.235959").(SuDate)
	test(d1)
	test(d2)
	test(NilDate)
	test(SuTimestamp{SuDate: d1, extra: 1})
	test(SuStr("hello"))
	test(IntVal(42).(Packable))
	test(SuObjectOf())

	ob := SuObjectOf(d1, IntVal(123), SuObjectOf(d2, SuStr("x")))
	ob.Set(SuStr("nested"), SuObjectOf(SuObjectOf(d1)))
	test(ob)
	rec := NewSuRecord()
	rec.Set(SuStr("when"), d2)
	rec.Set(SuStr("ob"), ob)
	test(rec)
}

// TestConvertObjectPackFormat checks that rebuilding a packed object
// preserves its structure
func TestConvertObjectPackFormat(t *testing.T) {
	test := func(v Packable) {
		t.Helper()
		p := Pack(v)
		assert.T(t).This(string(convertObjectPackFormat(nil, p, true))).Is(p)
	}
	test(SuObjectOf())
	ob := SuObjectOf(SuStr("a"), IntVal(123), SuObjectOf(SuStr("x")))
	ob.Set(SuStr("named"), SuObjectOf(SuObjectOf(True)))
	test(ob)
	rec := NewSuRecord()
	rec.Set(SuStr("ob"), ob)
	test(rec)
}

func TestConvertRecordPackFormat(t *testing.T) {
	assert := assert.T(t)
	var rb RecordBuilder
	rb.Add(SuStr("key"))
	rb.Add(IntVal(1))
	rb.Add(DateFromLiteral("20261218"))
	rb.AddRaw("")
	rb.Add(SuObjectOf(DateFromLiteral("20261218.1234")))
	r := rb.Build()
	for _, newForm := range []bool{false, true} {
		assert.That(sameStr(string(ConvertRecordPackFormat(r, newForm)), string(r)))
		assert.This(testing.AllocsPerRun(100, func() {
			ConvertRecordPackFormat(r, newForm)
		})).Is(0.0)
	}
}
