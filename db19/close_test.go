// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package db19

import (
	"runtime"
	"strings"
	"testing"
	"time"
	"weak"

	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/util/assert"
)

// Close must stop the StartBusy goroutine and release the database.
// (If the goroutine was still running it would keep the database in memory.)
func TestStartBusyClose(t *testing.T) {
	open := func() weak.Pointer[Database] {
		db := CreateDb(stor.HeapStor(8192))
		StartConcur(db, 50*time.Millisecond)
		db.StartBusy()
		db.BusyAdd("tbl.col", 1)
		db.Close()
		db.Close() // should be ignored
		return weak.Make(db)
	}
	wdb := open()
	// other goroutines may still be finishing
	for range 100 {
		runtime.GC()
		if wdb.Value() == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	assert.T(t).Msg("database retained after Close").That(false)
}

// Close must stop the merge and persist workers
func TestCloseStopsWorkers(t *testing.T) {
	workers := func() int {
		buf := make([]byte, 1<<20)
		stacks := string(buf[:runtime.Stack(buf, true)])
		return strings.Count(stacks, "created by github.com/apmckinlay/gsuneido/db19.startMergeWorkers") +
			strings.Count(stacks, "created by github.com/apmckinlay/gsuneido/db19.startExecPersistMulti")
	}
	before := workers()
	for range 5 {
		db := CreateDb(stor.HeapStor(8192))
		StartConcur(db, 50*time.Millisecond)
		db.Close()
	}
	// the workers may still be finishing
	for range 100 {
		if workers() <= before {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	assert.T(t).This(workers()).Is(before)
}
