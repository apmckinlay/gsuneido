// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"net"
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

// TestSocketServerConnCount checks that each connection is only counted once
// regardless of how many times it is closed
func TestSocketServerConnCount(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	assert.T(t).This(err).Is(nil)
	defer ln.Close()
	n := nSocketServerConn.Load()
	test := func(run string) {
		t.Helper()
		client, err := net.Dial("tcp", ln.Addr().String())
		assert.T(t).This(err).Is(nil)
		defer client.Close()
		conn, err := ln.Accept()
		assert.T(t).This(err).Is(nil)
		th := &Thread{}
		c := compile.Constant("class { Run() { " + run + " } }").(*SuClass)
		sm := &suServerMaster{SuInstance: NewInstance(th, c)}
		sm.connect("test", conn, th.Context())
		assert.T(t).Msg(run).This(nSocketServerConn.Load()).Is(n)
	}
	test("")
	test(".Close()")
	test(".Close(); .Close()")
	test(".ManualClose(); .Close()")
	test(".ManualClose(); .Close(); .Close()")
}
