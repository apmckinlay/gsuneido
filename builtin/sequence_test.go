// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"testing"

	"github.com/apmckinlay/gsuneido/compile"
	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestSequenceHas(t *testing.T) {
	th := &Thread{}
	def := func(name, src string) {
		old := Global.GetIfPresent(name)
		Global.TestDef(name, compile.Constant(src))
		t.Cleanup(func() { Global.TestDef(name, old) })
	}
	def("TestCounter", `class {
		New(.n) { .i = 0 }
		Next() { return .i < .n ? .i++ : this }
		Dup() { return new (.Base())(.n) }
		Infinite?() { return .n > 1000 }
		}`)
	test := func(src, expected string) {
		t.Helper()
		assert.T(t).This(compile.EvalString(th, src).String()).Is(expected)
	}
	run := func() {
		t.Helper()
		// has returns the result and whether the sequence was instantiated
		has := func(seq, val, expected string) {
			t.Helper()
			test("s = "+seq+"; r = s.Has?("+val+"); [r, s.Instantiated?()]",
				"#("+expected+", false)")
		}
		for _, seq := range []string{"Seq(4)", "Sequence(TestCounter(4))",
			"#(a, b, c, d).Members()", "#(0, 1, x: 2, y: 3).Values()"} {
			has(seq, "0", "true")
			has(seq, "3", "true")
			has(seq, "4", "false")
			has(seq, "'0'", "false")
			has(seq, "value: 3", "true")
		}
		has("Seq(0)", "0", "false")
		has("#().Members()", "0", "false")
		has("#(a: 1, b: 2).Members()", "'b'", "true")
		has("#(a: 1, b: 2).Assocs()", "#(b, 2)", "true")
		has("Seq()", "1000", "true") // infinite
		has("Sequence(TestCounter(9999))", "1000", "true")

		// using the sequence more than once
		test("s = Seq(4); [s.Has?(3), s.Has?(0), s.Has?(4)]",
			"#(true, true, false)")
		test("s = Seq(); [s.Has?(3), s.Has?(0)]", "#(true, true)")
		test("s = Seq(4); s.Has?(1); n = 0; for x in s { n += x }; n", "6")
		test("s = Seq(4); r = []; for x in s { r.Add(s.Has?(x)) }; r",
			"[true, true, true, true]")
		// already instantiated
		test("s = Seq(4); s.Add(9); [s.Instantiated?(), s.Has?(9), s.Has?(8)]",
			"#(true, true, false)")
	}
	run()
	// the builtin takes precedence
	def("Sequences", `class { Has?(value/*unused*/) { "Sequences" } }`)
	run()
}

func TestSequenceLookup(t *testing.T) {
	th := &Thread{}
	old := Global.GetIfPresent("Sequences")
	t.Cleanup(func() { Global.TestDef("Sequences", old) })
	Global.TestDef("Sequences", compile.Constant(`class {
		Join() { "Sequences" }
		Size() { "Sequences" }
		First() { "Sequences" }
		}`))
	test := func(call, expected string) {
		t.Helper()
		src := "s = Seq(4); r = s." + call + "; [r, s.Instantiated?()]"
		assert.T(t).This(compile.EvalString(th, src).String()).Is(expected)
	}
	// sequence builtin
	test("Join()", `#("0123", false)`)
	// object builtin, not overridden by Sequences
	test("Size()", "#(4, true)")
	// not builtin
	test("First()", `#("Sequences", false)`)
}
