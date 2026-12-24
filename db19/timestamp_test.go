// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package db19

import (
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestTimestamp(t *testing.T) {
	StartTimestamps()
	prev := Timestamp()
	for range 1100 {
		ts := Timestamp()
		assert.T(t).That(ts.Compare(prev) > 0)
		prev = ts
	}
	if !testing.Short() {
		prev = core.Now()
		time.Sleep(1100 * time.Millisecond)
		assert.T(t).That(Timestamp().Compare(prev) > 0)
	}
}

// Starting again (e.g. opening another database) must not
// move the timestamp backwards or start another ticker
func TestStartTimestampsAgain(t *testing.T) {
	StartTimestamps()
	var prev core.SuDate
	for range 3000 { // get ahead of the clock
		prev = Timestamp()
	}
	StartTimestamps()
	assert.T(t).That(Timestamp().Compare(prev) > 0)
	time.Sleep(10 * time.Millisecond) // let any goroutines start
	buf := make([]byte, 1<<20)
	stacks := string(buf[:runtime.Stack(buf, true)])
	assert.T(t).This(strings.Count(stacks, "db19.ticker(")).Is(1)
}
