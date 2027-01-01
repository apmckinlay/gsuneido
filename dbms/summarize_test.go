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

// TestSummarizeCountCurrent checks that count includes rows added
// after the query or cursor was created
func TestSummarizeCountCurrent(t *testing.T) {
	th := &Thread{}
	test := func(query string) {
		t.Helper()
		db := db19.CreateDb(stor.HeapStor(8192))
		db19.StartConcur(db, 50*time.Millisecond)
		defer db.Close()
		d := NewDbmsLocal(db)
		d.AdminTest("create tmp (a, b) key(a)")
		ut := db.NewUpdateTran(AllPerms)
		qry.DoAction(th, ut, "insert { a: 1 } into tmp")
		ut.Commit()

		check := func(hdr *Header, row Row) {
			t.Helper()
			assert.T(t).Msg(query).
				This(row.GetVal(hdr, "count", th, nil)).Is(IntVal(2))
		}
		cur := d.Cursor(th, query, nil, AllPerms)
		ut = db.NewUpdateTran(AllPerms)
		q := UpdateTranLocal{UpdateTran: ut}.Query(th, query, nil)
		qry.DoAction(th, ut, "insert { a: 2 } into tmp")
		row, _, _ := q.Get(th, Next)
		check(q.Header(), row)
		ut.Commit()

		rt := &ReadTranLocal{ReadTran: db.NewReadTran(AllPerms)}
		row, _, _ = cur.Get(th, rt, Next)
		check(cur.Header(), row)
	}
	test("tmp summarize count")
	test("tmp rename b to x summarize count")
	test("tmp extend x = 1 summarize count")
}
