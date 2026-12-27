// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"testing"

	"github.com/apmckinlay/gsuneido/compile"
	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
)

// TestInterpAllocs checks that common operations
// do not allocate more than they need to.
func TestInterpAllocs(t *testing.T) {
	const reps = 100
	test := func(setup, body string, expected int) {
		t.Helper()
		th := &Thread{}
		th.Reset()
		run := func(body string) float64 {
			f := compile.Constant("function () { " + setup +
				"\n for i in ..100 { " + body + " } }")
			return testing.AllocsPerRun(10, func() { th.Call(f) })
		}
		n := (run(body) - run("")) / reps
		assert.T(t).Msg(body).This(int(n + .5)).Is(expected)
	}
	test("s = 'hello world'", "s[6..]", 1) // the result
	test("x = Object()", "x.Delete('b')", 0)
	test("x = #(1,2,3)", "x.Members()", 2)
	test("", "Object().Add(i)", 2)
	test("x = #(1,2,3)", "for v in x { }", 2)
	test("f = function (aa, bb) { }; x = #(1,2)", "f(@x)", 0)
	test("f = function (aa, bb) { }", "f(aa: 1, bb: 2)", 0)
	test("c = class { Foo() { } }", "c.Method?('Foo')", 0)
	test("c = class { Foo() { } }", "c.Member?('Foo')", 0)
	test("c = class { Foo(.x) { } }; c = new c", "c.Foo(1)", 0)
}
