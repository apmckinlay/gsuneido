// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package core

import (
	"testing"

	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestDefaultAdapterShift(t *testing.T) {
	assert := assert.T(t)
	var th Thread
	fn := &SuBuiltinRaw{Fn: func(th *Thread, as *ArgSpec, args []Value) Value {
		assert.This(len(args)).Is(3)
		assert.This(args[0]).Is(SuStr("Foo"))
		assert.This(args[1]).Is(One)
		assert.This(args[2]).Is(True)
		return nil
	}}
	d := &defaultAdapter{fn: fn, method: "Foo"}
	th.Push(False) // below the arguments
	th.Push(One)
	th.Push(True)
	// it should only shift the arguments, not the rest of the stack
	th.stack[th.sp+1] = MinusOne
	d.Call(&th, nil, &ArgSpec2)
	assert.This(th.stack[0]).Is(False)
	assert.This(th.stack[4]).Is(MinusOne)
	assert.That(th.stack[5] == nil)
}
