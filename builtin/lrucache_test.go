// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"testing"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestLruCache_concurrent(t *testing.T) {
	const size = 20
	lc := newSuLruCache(size, nil, false)
	a := &SuObject{}
	lc.Insert(Zero, a)
	assert.T(t).This(a.IsConcurrent()).Is(False)
	lc.SetConcurrent()
	assert.T(t).This(a.IsConcurrent()).Is(True)
	b := &SuObject{}
	lc.Insert(One, b)
	assert.T(t).This(b.IsConcurrent()).Is(True)
}

func TestLruCache_noReturnValue(t *testing.T) {
	test := func(concurrent bool) {
		t.Helper()
		calls := 0
		fn := &SuBuiltin1{Fn: func(Value) Value {
			calls++
			return nil
		}, BuiltinParams: BuiltinParams{ParamSpec: ParamSpec1}}
		lc := newSuLruCache(6, fn, false)
		if concurrent {
			lc.SetConcurrent()
		}
		lc.Insert(Zero, One)
		th := &Thread{}
		get := lc.Lookup(th, "Get")
		for range 10 {
			assert.T(t).This(th.CallThis(get, lc, SuStr("x"))).Is(nil)
		}
		assert.T(t).This(calls).Is(10)
		assert.T(t).This(lc.Fetch(Zero)).Is(One)
	}
	test(false)
	test(true)
}
