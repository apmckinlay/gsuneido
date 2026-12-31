// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package dbms

import (
	"strings"
	"testing"
	"time"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/util/assert"
)

// TestFoldThread checks that column-free expressions are evaluated once
// using the caller's thread, for each of the ways of running a query.
func TestFoldThread(t *testing.T) {
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	local := NewDbmsLocal(db)
	local.AdminTest("create foldtbl (k) key(k)")
	perms := &Perms{}
	perms.AddTable("foldtbl", "write")
	th := NewThread(local, perms)
	suneido := &SuneidoObject{}
	th.Suneido.Store(suneido)

	ncalls := 0
	Global.TestDef("FoldPerms", &SuBuiltinRaw{
		Fn: func(fth *Thread, as *ArgSpec, args []Value) Value {
			ncalls++
			assert.That(fth == th)
			assert.That(fth.Perms() == perms)
			// like row evaluation, uses the main Suneido object
			assert.That(fth.Suneido.Load() == nil)
			// functions can do queries
			row, _, _, _ := fth.Dbms().Get(fth, SuObjectOf(SuStr("foldtbl")), Any)
			return SuBool(!row.Eof())
		},
		ParamSpec: ParamSpecAt})
	const query = "foldtbl where FoldPerms()"
	check := func(expected int) {
		t.Helper()
		assert.T(t).This(ncalls).Is(expected)
		assert.T(t).That(th.Suneido.Load() == suneido)
		ncalls = 0
	}

	ut := local.Transaction(true, perms)
	for _, k := range []string{"1", "2", "3"} {
		ut.Action(th, "insert { k: "+k+" } into foldtbl")
	}
	assert.T(t).This(ut.Complete()).Is("")

	count := func(get func() Row) int {
		n := 0
		for row := get(); !row.Eof(); row = get() {
			n++
		}
		return n
	}

	for _, update := range []bool{false, true} {
		tran := local.Transaction(update, perms)
		q := tran.Query(th, query, nil)
		check(1)
		assert.T(t).This(count(func() Row {
			row, _, _ := q.Get(th, Next)
			return row
		})).Is(3)
		check(0)
		q.Close()
		tran.Complete()
	}

	// a cursor keeps the value for multiple transactions
	c := local.Cursor(th, query, nil, perms)
	check(1)
	for range 2 {
		tran := local.Transaction(false, perms)
		assert.T(t).This(count(func() Row {
			row, _, _ := c.Get(th, tran, Next)
			return row
		})).Is(3)
		tran.Complete()
	}
	check(0)
	c.Close()

	row, _, _, _ := local.Get(th, SuObjectOf(SuStr(query)), Any)
	assert.T(t).That(!row.Eof())
	check(1)

	// getting the strategy also evaluates
	_, _, strategy, _ := local.Get(th, SuObjectOf(SuStr(query)), Strat)
	assert.T(t).That(strings.Contains(strategy, "foldtbl^(k)"))
	assert.T(t).That(!strings.Contains(strategy, "where"))
	check(1)

	ut = local.Transaction(true, perms)
	assert.T(t).This(ut.Action(th, "delete "+query)).Is(3)
	check(1)
	ut.Complete()
}
