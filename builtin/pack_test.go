// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"testing"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
)

// TestPackOldVersion checks that the builtins use the old pack format
// even when the database uses the new one
func TestPackOldVersion(t *testing.T) {
	defer SetNewPackFormat(NewPackFormat())
	test := func(v Value) {
		t.Helper()
		SetNewPackFormat(false)
		expected := PackValue(v)
		for _, newFormat := range []bool{false, true} {
			SetNewPackFormat(newFormat)
			s := pack(v)
			assert.T(t).This(ToStr(s)).Is(expected)
			assert.T(t).This(packSize(v)).Is(IntVal(len(expected)))
			assert.T(t).This(unpack(s)).Is(v)
		}
	}
	d := DateFromLiteral("20261218")
	test(d)
	test(DateFromLiteral("20261218.123456789"))
	test(SuObjectOf(SuStr("x"), SuObjectOf(d, IntVal(1))))
	ts := Unpack(PackValue(d) + "\x01") // timestamp with extra byte
	test(ts)
	ob := SuObjectOf(ts)
	ob.Set(d, ts) // named member with a date key
	test(ob)
	rec := NewSuRecord()
	rec.Set(SuStr("d"), d)
	rec.Set(SuStr("ob"), ob)
	test(rec)
	test(SuStr("hello"))
	test(IntVal(123))
}
