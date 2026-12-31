// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	"testing"

	"github.com/apmckinlay/gsuneido/compile"
	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
)

// TestInsertQueryForward checks that insert query stores the value of
// an extend forward to a rule, not the PackForward marker
func TestInsertQueryForward(t *testing.T) {
	old := MakeSuTran
	defer func() { MakeSuTran = old }()
	MakeSuTran = func(QueryTran) *SuTran { return nil }
	Global.TestDef("Rule_insfwd", compile.Constant("function() { .k * 10 }"))
	Global.TestDef("Rule_insrule", compile.Constant("function() { 123 }"))
	db := syncHeapDb()
	defer db.Close()
	doAdmin(db.Database, "create src (k) key(k)")
	doAdmin(db.Database, "create dst (k, x, insrule) key(k) index(x)")
	th := &Thread{}
	// query within the transaction so we don't have to wait for a merge
	ut := db.NewUpdateTran(AllPerms)
	DoAction(th, ut, "insert { k: 2 } into src")
	DoAction(th, ut, "insert { k: 1, x: 10 } into dst")
	n := DoAction(th, ut, "insert (src extend insfwd, insrule, x = insfwd) into dst")
	assert.T(t).This(n).Is(1)
	test := func(query string, expected ...int) {
		t.Helper()
		q, _, _ := Setup(th, ParseQuery(query, ut, nil), ReadMode, ut)
		hdr := q.Header()
		var vals []int
		for row := q.Get(th, Next); !row.Eof(); row = q.Get(th, Next) {
			assert.T(t).That(!PackedIsForward(row.GetRaw(hdr, "x")))
			x := ToInt(row.GetVal(hdr, "x", th, nil))
			if x == 20 { // insert query does not execute ordinary rules
				assert.T(t).This(row.GetRaw(hdr, "insrule")).Is("")
			}
			vals = append(vals, x)
		}
		assert.T(t).Msg(query).This(vals).Is(expected)
	}
	test("dst sort x", 10, 20)
	test("dst where x is 20", 20)
	db.CommitMerge(ut)
	db.PersistSync()
	db.MustCheck() // would fail if a PackForward was stored
}
