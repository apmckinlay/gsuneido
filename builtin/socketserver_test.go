// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"testing"

	"github.com/apmckinlay/gsuneido/compile"
	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
)

// TestSocketServerMembers checks that the class and instance methods
// work on the types that embed SuInstance
func TestSocketServerMembers(t *testing.T) {
	th := &Thread{}
	c := compile.Constant("class { X: 1; Foo() { } }").(*SuClass)
	for _, inst := range []Value{
		&suServerConnect{SuInstance: NewInstance(th, c)},
		&suServerMaster{SuInstance: NewInstance(th, c)},
	} {
		inst.Put(th, SuStr("y"), Zero)
		test := func(expr, expected string) {
			t.Helper()
			f := compile.Constant("function (x) { return " + expr + " }")
			assert.T(t).Msg(expr).
				This(Display(th, th.Call(f, inst))).Is(expected)
		}
		test("x.Member?('Foo')", "true")
		test("x.Member?('X')", "true")
		test("x.Member?('y')", "true")
		test("x.Member?('Bar')", "false")
		test("x.Members() is #(y)", "true")
		test("x.Members(all:).Sort!() is #(Foo, X, y)", "true")
		test("x.Size()", "1")
		test("x.Method?('Foo')", "true")
		test("x.Method?('X')", "false")
		test("x.MethodClass('Foo') is x.Base()", "true")
	}
}
