// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"sync"
	"testing"

	"github.com/apmckinlay/gsuneido/compile"
	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
)

// TestSetConcurrent_AlreadyShared should be run with -race.
// Assigning an already shared value to a concurrent closure variable
// calls SetConcurrent again, while other threads are using the value.
func TestSetConcurrent_AlreadyShared(t *testing.T) {
	test := func(x Value, use func()) {
		c := new(Thread).Call(compile.Constant(
			`function () { y = 0; return {|x| y = x } }`))
		c.SetConcurrent()
		x.SetConcurrent()
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				th := NewThread(nil, nil)
				for range 1000 {
					th.Call(c, x)
					use()
				}
			})
		}
		wg.Wait()
	}
	sc := Scanner(SuStr("foo bar"))
	test(sc, func() { scan_Position(sc) })
	ch := Channel(IntVal(4))
	test(ch, func() {
		chan_Send(ch, Zero)
		chan_Recv(ch)
	})
}

func TestScanner_ConcurrentNext(t *testing.T) {
	sc := Scanner(SuStr("foo bar"))
	sc.SetConcurrent()
	assert.T(t).This(scan_Next(sc)).Is(SuStr("foo"))
	assert.T(t).This(scan_Text(sc)).Is(SuStr("foo"))
	assert.T(t).This(scan_Next(sc)).Is(SuStr(" "))
	assert.T(t).This(scan_Next(sc)).Is(SuStr("bar"))
	assert.T(t).This(scan_Next(sc)).Is(sc)
}
