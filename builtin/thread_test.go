// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"runtime"
	"testing"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
)

// TestThreadSleepReleases checks that Thread.Sleep
// does not keep left over stack values in memory.
func TestThreadSleepReleases(t *testing.T) {
	th := NewThread(nil, nil)
	wp := leftover(th)
	runtime.GC()
	assert.T(t).That(wp.Value() != nil)
	th.Call(threadMethods["Sleep"], Zero)
	runtime.GC()
	assert.T(t).That(wp.Value() == nil)
	runtime.KeepAlive(th)
}
