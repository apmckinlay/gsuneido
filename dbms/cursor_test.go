// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package dbms

import (
	"testing"
	"time"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/stor"
	qry "github.com/apmckinlay/gsuneido/dbms/query"
	"github.com/apmckinlay/gsuneido/util/assert"
)

// TestCursorSchemaChange checks that a cursor fails
// if the schema of one of its tables changes after it is created.
// Otherwise, it could silently give the wrong results
// e.g. if dropping an index changes the position of the one it is using.
func TestCursorSchemaChange(t *testing.T) {
	th := &Thread{}
	test := func(query, expected string, changes ...string) {
		t.Helper()
		db := db19.CreateDb(stor.HeapStor(8192))
		db19.StartConcur(db, 50*time.Millisecond)
		defer db.Close()
		d := NewDbmsLocal(db)
		act := func(action string) {
			ut := db.NewUpdateTran(AllPerms)
			qry.DoAction(th, ut, action)
			ut.Commit()
		}
		d.AdminTest("create tmp (a, b, c) key(a) index(b) index(c)")
		d.AdminTest("create single (e) key()")
		d.AdminTest("create other (d) key(d)")
		act("insert { a: 1, b: 11, c: 22 } into tmp")
		act("insert { e: 1 } into single")

		cur := d.Cursor(th, query, nil, AllPerms)
		keys := cur.Keys()
		get := func() Row {
			cur.Rewind()
			tran := &ReadTranLocal{ReadTran: db.NewReadTran(AllPerms)}
			row, _, _ := cur.Get(th, tran, Next)
			return row
		}
		assert.T(t).Msg(query).That(!get().Eof())
		for _, change := range changes {
			d.AdminTest(change)
		}
		act("insert { a: 2, b: 12, c: 23 } into tmp")
		if expected == "" {
			assert.T(t).Msg(query).That(!get().Eof())
		} else {
			assert.T(t).Msg(query).This(func() { get() }).Panics(expected)
			// should continue to fail
			assert.T(t).Msg(query).This(func() { get() }).Panics(expected)
		}
		assert.T(t).Msg(query).This(cur.Keys()).Is(keys)
	}
	const changed = "cursor: schema changed: tmp"
	for _, query := range []string{
		"tmp",
		"tmp where b is 11",
		"tmp rename b to x sort c",
		"tmp extend x = 1",
		"tmp times single",
	} {
		test(query, "") // just data changes
		test(query, "", "alter other create (f)")
		test(query, changed, "alter tmp drop index(b)")
		test(query, changed, "alter tmp create (f) index(f)")
	}
	test("single", "cursor: schema changed: single", "alter single create (f)")
	test("tmp", changed,
		"drop tmp", "create tmp (c, b, a) key(a) index(b) index(c)")
}

// TestCursorAsof checks that a cursor accepts an unchanged schema from Asof,
// which is a different object because it is read from the database file
func TestCursorAsof(t *testing.T) {
	th := &Thread{}
	db := db19.CreateDb(stor.HeapStor(8192))
	db.CheckerSync()
	defer db.Close()
	d := NewDbmsLocal(db)
	d.AdminTest("create tmp (a, b, R) key(a) index(b)")
	ut := db.NewUpdateTran(AllPerms)
	qry.DoAction(th, ut, "insert { a: 1, b: 11 } into tmp")
	db.CommitMerge(ut)
	db.PersistSync()

	cur := d.Cursor(th, "tmp where b is 11", nil, AllPerms)
	rt := db.NewReadTran(AllPerms)
	assert.T(t).That(rt.Asof(-1) != 0)
	row, _, _ := cur.Get(th, &ReadTranLocal{ReadTran: rt}, Next)
	assert.T(t).That(!row.Eof())
}
