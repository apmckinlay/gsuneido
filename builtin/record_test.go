// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"testing"

	"github.com/apmckinlay/gsuneido/compile"
	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
)

// TestRecordLookup checks that Records and Objects
// can add methods to records but not override builtin methods
func TestRecordLookup(t *testing.T) {
	th := &Thread{}
	def := func(name, src string) {
		old := Global.GetIfPresent(name)
		Global.TestDef(name, compile.Constant(src))
		t.Cleanup(func() { Global.TestDef(name, old) })
	}
	def("Objects", `class {
		Size() { "Objects" }
		InBoth() { "Objects" }
		InObjects() { "Objects" }
		}`)
	def("Records", `class {
		Size() { "Records" }
		New?() { "Records" }
		InBoth() { "Records" }
		}`)
	test := func(src, expected string) {
		t.Helper()
		assert.T(t).This(compile.EvalString(th, src).String()).Is(expected)
	}
	test("[a: 1].Size()", "1")
	test("[a: 1].New?()", "true")
	test("[a: 1].InBoth()", `"Records"`)
	test("[a: 1].InObjects()", `"Objects"`)
	test("Object(1).Size()", "1")
	test("Object(1).InBoth()", `"Objects"`)
}
