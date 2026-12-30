// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	"testing"
	"time"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestSummarizeSchemaCount(t *testing.T) {
	db := heapDb()
	defer db.Close()
	db.adm("create zz (a, b) key(a) index(b)")
	db.adm("view foo = zz")
	test := func(query, expected string) {
		t.Helper()
		tran := db.NewReadTran(AllPerms)
		q := ParseQuery(query, tran, nil)
		q, _, _ = Setup(&Thread{}, q, ReadMode, tran)
		assert.T(t).This(queryAll2(q)).Is(expected)
		q = ParseQuery(query, tran, nil)
		assert.T(t).This(func() {
			Setup(&Thread{}, q, CursorMode, tran)
		}).Panics("invalid query:")
	}
	test("indexes summarize count", "count=8")
	test("tables summarize count", "count=7")
	test("columns summarize count", "count=20")
	test("views summarize count", "count=1")
	test("indexes rename table to name summarize count", "count=8")
	test("indexes extend x = 1 summarize count", "count=8")
}

func TestSummarizeSelectFilter(t *testing.T) {
	// Test that Select and Lookup properly split and filter on summarized columns
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	MakeSuTran = func(qt QueryTran) *SuTran { return nil }

	doAdmin(db, "create test (a, b, c) key(a)")
	act(db, "insert { a: 1, b: 1, c: 10 } into test")
	act(db, "insert { a: 2, b: 1, c: 20 } into test")
	act(db, "insert { a: 3, b: 2, c: 30 } into test")
	act(db, "insert { a: 4, b: 2, c: 25 } into test")

	tran := sizeTran{db.NewReadTran(AllPerms)}
	q := ParseQuery("test summarize a, max c", tran, nil)
	q = SetupKey(nil, q, ReadMode, tran)

	// Test Select with summarized column (max_c)
	// splitSelect should pass a to source, keep max_c for filtering
	// Should filter to only row where a=2 and max_c = 20
	sels := Sels{{"a", Pack(SuInt16(2))}, {"max_c", Pack(SuInt16(20))}}
	q.Select(sels)
	row := q.Get(nil, Next)
	assert.T(t).That(!row.Eof())
	hdr := q.Header()
	assert.T(t).This(row.GetVal(hdr, "a", nil, nil)).Is(SuInt16(2))
	assert.T(t).This(row.GetVal(hdr, "max_c", nil, nil)).Is(SuInt16(20))

	// Should not get another row
	row = q.Get(nil, Next)
	assert.T(t).That(row.Eof())

	// Test with wrong max_c - should return nil
	q.Select(nil) // clear
	sels[1].val = Pack(SuInt16(999))
	q.Select(sels)
	row = q.Get(nil, Next)
	assert.T(t).This(row.Eof())
}

func TestSummarize_DuplicateBy(t *testing.T) {
	db := heapDb()
	defer db.Close()
	db.adm("create t (a, b, c) key(a)")

	tran := db.NewReadTran(AllPerms)
	test := func(query, col string) {
		t.Helper()
		assert.T(t).This(func() {
			ParseQuery(query, tran, nil)
		}).Panics("summarize: duplicate by column: " + col)
	}
	test("t summarize a, a, count", "a")
	test("t summarize a, b, a, count", "a")
	test("t summarize a, b, b, total c", "b")
	ParseQuery("t summarize a, b, total c, average c", tran, nil)
}

func TestSummarize_NonexistentOn(t *testing.T) {
	db := heapDb()
	defer db.Close()
	db.adm("create t (group, b) key(group)")

	tran := db.NewReadTran(AllPerms)
	assert.T(t).This(func() {
		ParseQuery("t summarize group, list nonexistent", tran, nil)
	}).Panics("summarize: nonexistent columns: nonexistent")
	ParseQuery("t summarize group, count, total b", tran, nil)
}

func TestSummarize_ByAndOn(t *testing.T) {
	db := heapDb()
	defer db.Close()
	db.adm("create t (a, b, c) key(a) index(b)")
	db.act("insert { a: 1, b: 5, c: 7 } into t")
	db.act("insert { a: 2, b: 5, c: 8 } into t")
	db.act("insert { a: 3, b: 6, c: 8 } into t")
	tran := db.NewReadTran(AllPerms)
	test := func(query, strategy, expected string) {
		t.Helper()
		q := ParseQuery(query, tran, nil)
		q, _, _ = Setup(&Thread{}, q, ReadMode, tran)
		assert.T(t).This(String(q)).Like(strategy)
		assert.T(t).This(queryAll2(q)).Is(expected)
	}
	// by is a key
	test("t summarize a, max a",
		"t^(a) summarize-seq a, max a",
		"a=1 max_a=1 | a=2 max_a=2 | a=3 max_a=3")
	test("t summarize/*small*/ c, max c, total c, count",
		"t^(a) summarize-map c, count, max c, total c",
		"c=7 count=1 max_c=7 total_c=7 | c=8 count=2 max_c=8 total_c=16")
	test("t summarize/*large*/ c, max c, total c",
		"t^(a) tempindex(c) summarize-seq c, max c, total c",
		"c=7 max_c=7 total_c=7 | c=8 max_c=8 total_c=16")
	test("t summarize b, c, total b, min c where b is 5 and min_c is 8",
		"t^(a) where b is 5 summarize-map b, c, total b, min c where min_c is 8",
		"b=5 c=8 min_c=8 total_b=5")
	test("t summarize a, b, max b project a, max_b",
		"t^(a) summarize-seq a, max b",
		"a=1 max_b=5 | a=2 max_b=5 | a=3 max_b=6")
	// the output column still cannot be the same as a by column
	assert.T(t).This(func() {
		ParseQuery("t summarize a, a = max a", tran, nil)
	}).Panics("summarize: output columns conflict with by: a")
}

func TestSummarize_OutputColConflicts(t *testing.T) {
	db := heapDb()
	defer db.Close()
	db.adm("create t (a, count, total_a) key(a)")

	tran := db.NewReadTran(AllPerms)
	// output columns and input (on) columns are independent, so a name
	// may appear in both (here "count" is both a count output and a source
	// column read by total)
	ParseQuery("t summarize count, total count", tran, nil)
	assert.T(t).This(func() {
		ParseQuery("t summarize total_a, total a", tran, nil)
	}).Panics("summarize: output columns conflict with by: total_a")
	assert.T(t).This(func() {
		ParseQuery("t summarize total a, total a", tran, nil)
	}).Panics("summarize: duplicate output column: total_a")
}

func TestSummarize_WholeRowConflict(t *testing.T) {
	db := heapDb()
	defer db.Close()
	db.adm("create t (a, b) key(a)")

	tran := db.NewReadTran(AllPerms)
	assert.T(t).This(func() {
		ParseQuery("t summarize a = min a", tran, nil)
	}).Panics("summarize: output columns conflict with source columns: a")
	assert.T(t).This(func() {
		ParseQuery("t summarize b = min a", tran, nil)
	}).Panics("summarize: output columns conflict with source columns: b")
}

func TestSummarize_Keys(t *testing.T) {
	srckeys := [][]string{{"a", "b"}, {"c"}}
	keys := projectKeys(srckeys, []string{"x", "y"})
	assert.T(t).This(keys).Is([][]string{{"x", "y"}})
	keys = projectKeys(srckeys, []string{})
	assert.T(t).This(keys).Is(emptyKey)
}

func TestSummarize_Indexes(t *testing.T) {
	srcidxs := [][]string{{"a", "b"}, {"c"}}
	idxs := projectIndexes(srcidxs, []string{"x", "y"})
	assert.T(t).This(idxs).Is(nil)
	idxs = projectIndexes(srcidxs, []string{})
	assert.T(t).This(idxs).Is(nil)
}
