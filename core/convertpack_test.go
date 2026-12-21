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

func convertTestValues() []Packable {
	d1 := DateFromLiteral("20261218").(SuDate)
	d2 := DateFromLiteral("19991231.235959").(SuDate)
	ob := SuObjectOf(d1, IntVal(123), SuObjectOf(d2, SuStr("x")), False)
	ob.Set(SuStr("nested"), SuObjectOf(SuObjectOf(d1)))
	ob.Set(SuStr("\x00low"), True)
	ob.Set(SuStr("\xffhigh"), IntVal(-1))
	ob.Set(IntVal(5), SuStr("int key"))
	ob.Set(True, SuStr("bool key"))
	ob.Set(SuObjectOf(One), SuStr("object key"))
	// the order of these keys depends on the format
	obkeys := &SuObject{}
	obkeys.Set(SuObjectOf(SuStr("\x00")), One)
	obkeys.Set(SuObjectOf(SuStr("a")), SuStr("two"))
	nested := SuObjectOf(obkeys)
	nested.Set(obkeys, obkeys)
	rec := NewSuRecord()
	rec.Set(SuStr("when"), d2)
	rec.Set(SuStr("ob"), ob)
	// the order of these keys also depends on the format (sizes of dates)
	datekeys := &SuObject{}
	datekeys.Set(SuObjectOf(d1), One)
	datekeys.Set(SuObjectOf(SuStr("hello")), SuStr("two"))
	d3 := DateFromLiteral("20261218.123456789").(SuDate)
	d4 := DateFromLiteral("20261218.1200").(SuDate)
	return []Packable{d1, d2, d3, d4, DateBegin, DateEnd, datekeys,
		NilDate, SuTimestamp{SuDate: d1, extra: 1}, SuTimestamp{SuDate: d3, extra: 255},
		EmptyStr, SuStr("hello"), SuStr("\x00"), SuStr("\x0d\x0e"),
		SuStr("\xf2"), SuStr("\xf3"), SuStr("\xfa"), SuStr("\xfb"), SuStr("\xff\xff"), True, False,
		IntVal(42).(Packable), Zero, IntVal(-42).(Packable), Inf, NegInf,
		SuObjectOf(), ob, obkeys, nested, rec}
}

// TestConvertPackFormat checks that converting gives the same result
// as packing in the other format, and nothing when it is already
func TestConvertPackFormat(t *testing.T) {
	assert := assert.T(t)
	for _, v := range convertTestValues() {
		old := packForm(v, false)
		nu := packForm(v, true)
		assert.This(Unpack(old)).Is(v)
		assert.This(Unpack(nu)).Is(v)
		assert.This(ConvertPackFormat(old, true)).Is(nu)
		assert.This(ConvertPackFormat(nu, false)).Is(old)
		assert.That(sameStr(ConvertPackFormat(old, false), old))
		assert.That(sameStr(ConvertPackFormat(nu, true), nu))
	}
}

// TestConvertObjectPackFormat checks that rebuilding a packed object
// in the same format preserves it
func TestConvertObjectPackFormat(t *testing.T) {
	for _, newForm := range []bool{false, true} {
		for _, v := range convertTestValues() {
			p := packForm(v, newForm)
			if PackedIsObject(p) {
				assert.T(t).This(string(convertObjectPackFormat(nil, p, newForm))).
					Is(p)
			}
		}
	}
}

func TestConvertRecordPackFormat(t *testing.T) {
	assert := assert.T(t)
	build := func(newForm bool) Record {
		prev := NewPackFormat()
		SetNewPackFormat(newForm)
		defer SetNewPackFormat(prev)
		var rb RecordBuilder
		rb.Add(SuStr("key"))
		rb.Add(IntVal(1))
		rb.Add(DateFromLiteral("20261218"))
		rb.AddRaw("")
		rb.Add(SuObjectOf(DateFromLiteral("20261218.1234")))
		return rb.Build()
	}
	old, nu := build(false), build(true)
	assert.That(old != nu)
	assert.This(ConvertRecordPackFormat(old, true)).Is(nu)
	assert.This(ConvertRecordPackFormat(nu, false)).Is(old)
	for _, r := range []Record{old, nu} {
		newForm := r == nu
		assert.That(sameStr(string(ConvertRecordPackFormat(r, newForm)), string(r)))
		assert.This(testing.AllocsPerRun(100, func() {
			ConvertRecordPackFormat(r, newForm)
		})).Is(0.0)
	}
}
