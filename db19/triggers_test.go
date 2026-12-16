// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package db19

import (
	"testing"

	"github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/util/assert"
)

// TestCallTriggerNoTrigger checks that CallTrigger does no setup
// (SuTran, header, records) when the table has no trigger.
func TestCallTriggerNoTrigger(t *testing.T) {
	db := CreateDb(stor.HeapStor(16 * 1024))
	defer db.Close()
	createTbl(db)
	db.CheckerSync()
	ut := db.NewUpdateTran(core.AllPerms)
	defer ut.Abort()

	made := 0
	prev := MakeSuTran
	MakeSuTran = func(ut *UpdateTran) *core.SuTran {
		made++
		return prev(ut)
	}
	defer func() { MakeSuTran = prev }()

	oldrec := mkrec("old", "data")
	newrec := mkrec("new", "data")
	call := func() { db.CallTrigger(nil, ut, "mytable", oldrec, newrec) }
	call() // first call caches that Trigger_mytable is not defined
	allocs := testing.AllocsPerRun(100, call)
	t.Log("allocs per call", allocs)
	assert.T(t).This(made).Is(0)
	assert.T(t).That(allocs <= 1) // building the name "Trigger_mytable"
}
