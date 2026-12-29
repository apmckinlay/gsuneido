// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package core

import (
	"testing"

	op "github.com/apmckinlay/gsuneido/core/opcodes"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestThreadPerms(t *testing.T) {
	assert := assert.T(t)
	parent := &Thread{}
	p := &Perms{}
	p.AddTable("allowed", "read")
	parent.SetPerms(p)
	parent.SetNewPerms(p)
	child := parent.NewChild()
	assert.That(child.Perms() == p)
	assert.That(child.NewPerms() == nil)
	assert.True(child.Perms().TableActAllowed("allowed", PermRead))
	assert.False(child.Perms().TableActAllowed("denied", PermRead))
	parent.Reset()
	assert.That(parent.Perms() == nil)
	assert.That(parent.NewPerms() == nil)
	assert.That(child.Perms() == p)
}

func TestThreadSandbox(t *testing.T) {
	assert := assert.T(t)
	parent := &Thread{}
	ctx := parent.Context()
	ctx.Sandbox = "root"
	th := ctx.NewThread()
	assert.This(th.Sandbox()).Is("root")
	assert.This(th.NewChild().Sandbox()).Is("root")
	th.Reset()
	assert.This(th.Sandbox()).Is("root")
	assert.This(parent.Sandbox()).Is("")
	assert.This(parent.NewChild().Sandbox()).Is("")
}

func TestThreadReset(t *testing.T) {
	assert := assert.T(t)
	th := NewThread(nil, nil)
	check := func() {
		t.Helper()
		assert.That(th.stackDirty)
		th.Reset()
		for _, v := range th.stack {
			assert.That(v == nil)
		}
		for i := range th.frames {
			fr := &th.frames[i]
			assert.That(fr.fn == nil && fr.this == nil && fr.locals == nil &&
				fr.ip == 0 && fr.catchSp == 0)
		}
		assert.This(th.sp).Is(0)
		assert.This(th.spMax).Is(0)
		assert.This(th.fpMax).Is(0)
		assert.That(!th.stackDirty)
	}

	// run, leaving expression temporaries above spMax
	fn := &SuFunc{Code: string([]byte{byte(op.True), byte(op.True),
		byte(op.True), byte(op.Return)})}
	th.invoke(fn, True)
	assert.This(th.spMax).Is(0)
	assert.This(th.fpMax).Is(1)
	assert.That(th.stack[0] != nil)
	assert.That(th.stack[2] != nil)
	th.stack[1] = nil // values after a nil must also be cleared
	check()

	// direct Push and Pop, without a call
	th.Push(True)
	th.Pop()
	assert.That(th.stack[0] != nil)
	check()

	// PushCall of a builtin, which does not use run
	builtin := &SuBuiltin1{Fn: func(x Value) Value { return x },
		BuiltinParams: BuiltinParams{ParamSpec: ParamSpec1}}
	th.Call(builtin, True)
	assert.This(th.fpMax).Is(0)
	assert.That(th.stack[0] != nil)
	check()
}

func TestThreadClearUnused(t *testing.T) {
	assert := assert.T(t)
	th := NewThread(nil, nil)
	th.Push(True)
	th.Push(False)
	th.frames[0].this = True
	th.fp = 1
	base := th.sp
	fn := &SuFunc{Code: string([]byte{byte(op.True), byte(op.True),
		byte(op.True), byte(op.Return)})}
	th.invoke(fn, True)
	th.sp = base
	assert.That(th.stack[4] != nil)
	assert.That(th.frames[1].this != nil)
	th.stack[3] = nil // values after a nil must also be cleared

	th.ClearUnused()
	assert.This(th.sp).Is(base)
	assert.This(th.spMax).Is(base)
	assert.This(th.stack[0]).Is(True)
	assert.This(th.stack[1]).Is(False)
	for _, v := range th.stack[base:] {
		assert.That(v == nil)
	}
	assert.This(th.fp).Is(1)
	assert.This(th.fpMax).Is(1)
	assert.This(th.frames[0].this).Is(True)
	for i := range th.frames[1:] {
		fr := &th.frames[1+i]
		assert.That(fr.fn == nil && fr.this == nil && fr.locals == nil)
	}
}

func TestThreadRaisePerms(t *testing.T) {
	assert := assert.T(t)
	th := &Thread{}
	p := &Perms{}
	th.SetPerms(p)
	assert.That(th.GrantedPerms() == p)

	restore := th.RaisePerms()
	assert.That(th.Perms() == AllPerms)
	assert.That(th.GrantedPerms() == p)

	restore2 := th.RaisePerms() // nested
	assert.That(th.Perms() == AllPerms)
	assert.That(th.GrantedPerms() == p)
	restore2()
	assert.That(th.Perms() == AllPerms)
	assert.That(th.GrantedPerms() == p)

	// child threads are the same
	child := th.NewChild()
	assert.That(child.Perms() == AllPerms)
	assert.That(child.GrantedPerms() == p)

	// Auth inside ServerEval
	p2 := &Perms{}
	th.SetPerms(p2)
	assert.That(th.GrantedPerms() == p2)
	th.SetPerms(AllPerms)

	restore()
	assert.That(th.Perms() == p)
	assert.That(th.GrantedPerms() == p)

	// without RaisePerms
	th.SetPerms(AllPerms)
	assert.That(th.GrantedPerms() == AllPerms)
}
