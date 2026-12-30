// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	"math/rand"
	"strings"
	"testing"

	"github.com/apmckinlay/gsuneido/compile"
	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/options"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestUnion_MergeSwitchDir(t *testing.T) {
	db := heapDb()
	db.adm("create one (a) key(a)")
	db.adm("create two (a) key(a)")
	db.act("insert { a: 1 } into one")
	db.act("insert { a: 2 } into two")
	db.act("insert { a: 3 } into two")
	db.act("insert { a: 4 } into one")
	db.act("insert { a: 4 } into two")
	db.act("insert { a: 5 } into two")
	db.act("insert { a: 6 } into one")
	db.act("insert { a: 7 } into one")
	db.act("insert { a: 8 } into two")
	db.act("insert { a: 9 } into two")
	tran := db.NewReadTran(AllPerms)
	q := ParseQuery("one union two", tran, nil)
	q, _, _ = Setup(&Thread{}, q, ReadMode, tran)
	// fmt.Println(Format(q))
	assert.That(strings.Contains(q.String(), "merge"))

	get := func(dir Dir) Row {
		// fmt.Println(dir)
		row := q.Get(nil, dir)
		// fmt.Println("=>", row)
		return row
	}
	hdr := q.Header()
	a := func(row Row) int {
		if row.Eof() {
			return 0
		}
		return ToInt(row.GetVal(hdr, "a", nil, nil))
	}

	// random walk
	cur := 0 // rewound
	for range 1000 {
		dir := Next
		if rand.Int()%2 == 0 {
			dir = Prev
			if cur--; cur < 0 {
				cur = 9
			}
		} else {
			cur = (cur + 1) % 10
		}
		row := get(dir)
		assert.This(a(row)).Is(cur)
		if row.Eof() {
			q.Rewind()
		}
	}
}

func TestUnion_selsForCols(t *testing.T) {
	srccols := []string{"a", "b", "c"}
	test := func(selsIn, selsOut Sels) {
		assert.This(selsForCols(selsIn, srccols)).Is(selsOut)
	}
	test(nil, nil)
	test(Sels{}, Sels{})
	test(Sels{{"a", "1"}, {"c", "2"}, {"x", "3"}},
		Sels{{"a", "1"}, {"c", "2"}})
	test(Sels{{"a", "1"}, {"n", ""}, {"c", "2"}, {"x", "3"}},
		Sels{{"a", "1"}, {"c", "2"}})
	test(Sels{{"x", ""}, {"y", ""}}, nil)
}

func TestUnion_SelectMissingColumn(t *testing.T) {
	db := heapDb()
	defer db.Close()
	db.adm("create one (a) key()")
	db.adm("create two (b) key(b)")
	db.act("insert {a: ''} into one")
	db.act("insert {b: ''} into two")
	tran := db.NewReadTran(AllPerms)
	defer tran.Complete()
	test := func(query, col string) {
		t.Helper()
		q := ParseQuery(query, tran, nil).Transform(nil).(*Union)
		req := NoneReq(1)
		Optimize(q.source1, ReadMode, req)
		Optimize(q.source2, ReadMode, req)
		q.setApproach(req, &unionApproach{
			strat: unionMerge, req1: req, req2: req,
		}, tran)
		check := func(sels Sels, n int) {
			t.Helper()
			q.Select(sels)
			for _, dir := range []Dir{Next, Prev} {
				q.Rewind()
				for range n {
					assert.T(t).That(!q.Get(nil, dir).Eof())
				}
				assert.T(t).That(q.Get(nil, dir).Eof())
			}
		}
		check(Sels{{col, ""}}, 1)
		check(Sels{{col, Pack(SuStr("nonexistent"))}}, 0)
		check(Sels{{col, ""}}, 1)
		check(nil, 1)
	}
	test("(one union two) where a is b", "b")
	test("(two union one) where a is b", "b")
}

func TestUnion_DisjointRequiredIndexNoKey(t *testing.T) {
	index := []string{"a"}
	src1 := &QueryMock{
		ColumnsResult: []string{"a", "k", "d"},
		HeaderResult:  SimpleHeader([]string{"a", "k", "d"}),
		IndexesResult: [][]string{index},
		KeysResult:    [][]string{{"k"}},
		FixedResult:   Fixed{NewFix("d", SuInt16(1))},
		NrowsN:        1,
		NrowsP:        1,
		RowSizeResult: 1,
	}
	src2 := &QueryMock{
		ColumnsResult: []string{"a", "k", "d"},
		HeaderResult:  SimpleHeader([]string{"a", "k", "d"}),
		IndexesResult: [][]string{index},
		KeysResult:    [][]string{{"k"}},
		FixedResult:   Fixed{NewFix("d", SuInt16(2))},
		NrowsN:        1,
		NrowsP:        1,
		RowSizeResult: 1,
	}

	u := NewUnion(src1, src2)
	assert.T(t).This(u.disjoint).Is("d")

	fixcost, varcost := Optimize(u, CursorMode, OrderReq(index, 1))
	assert.T(t).That(fixcost+varcost < impossible)
}

func TestUnion_StrictCompareDb(t *testing.T) {
	defer func(sc bool) { options.StrictCompareDb = sc }(options.StrictCompareDb)
	options.StrictCompareDb = true
	db := heapDb()
	db.adm("create one (k, i) key(k)")
	db.act("insert { k: 1, i: '' } into one")
	db.adm("create two (k, j) key(k)")
	db.act("insert { k: 1, j: 2 } into two")

	queryAll(db.Database, "(one union two) where i isnt '' where i > 0")

	queryAll(db.Database, "(one union two) where i isnt '' and i > 0")

	queryAll(db.Database, "(one union two) where Number?(i) where i > 0")

	queryAll(db.Database, "(one union two) where Number?(i) and i > 0")
}

func TestUnionLookupBug(t *testing.T) {
	db := heapDb()
	db.adm("create cus (ck, c1, c2) key(ck)")
	db.act(`insert {ck: "0", c1: '6'} into cus`)
	db.act(`insert {ck: "10", c2: '2'} into cus`)
	db.act(`insert {ck: "11", c1: "16", c2: '3'} into cus`)
	db.act(`insert {ck: "12", c1: '1', c2: "10"} into cus`)
	db.act(`insert {ck: "15", c1: '0', c2: "12"} into cus`)
	db.act(`insert {ck: "16", c1: '4', c2: "13"} into cus`)
	db.act(`insert {ck: "18", c1: '2', c2: "11"} into cus`)
	db.act(`insert {ck: '3', c1: '5', c2: '4'} into cus`)
	db.act(`insert {ck: '7', c1: "16", c2: "11"} into cus`)
	db.act(`insert {ck: '9', c1: '2', c2: "18"} into cus`)
	db.adm("create cus2 (ck, c2) key(ck)")
	db.act(`insert {ck: "0" } into cus2`)
	db.act(`insert {ck: "10", c2: '2'} into cus2`)
	db.act(`insert {ck: "11", c2: '3'} into cus2`)
	db.act(`insert {ck: "12", c2: "10"} into cus2`)
	db.act(`insert {ck: "15", c2: "12"} into cus2`)
	db.act(`insert {ck: "16", c2: "13"} into cus2`)
	db.act(`insert {ck: "18", c2: "11"} into cus2`)
	db.act(`insert {ck: '3', c2: '4'} into cus2`)
	db.act(`insert {ck: '7', c2: "11"} into cus2`)
	db.act(`insert {ck: '9', c2: "18"} into cus2`)

	queryHashAll(db.Database, `cus union (cus union cus)`)
	queryHashAll(db.Database, `cus2 union (cus union cus)`)
}

func TestUnionBug(t *testing.T) {
	db := heapDb()
	db.adm("create cus (c1, c2, c3, c4, ck) key (ck)")
	db.act(`insert {ck: '3', c1: "18", c2: "16", c3: '2', c4: '8'} into cus`)
	db.act(`insert {ck: '5', c1: "14", c2: "19"} into cus`)
	queryHashAll(db.Database,
		`((((((cus union cus) extend r0, i4 = r0)))) union cus)`)
}

func TestUnionBug2(t *testing.T) {
	Global.TestDef("Rule_r", compile.Constant("function() { .x }"))
	db := heapDb()
	db.adm("create t1 (k, x, R) key (k)")
	db.act(`insert {k: 1, x: 2} into t1`)
	db.adm("create t2 (k, x, R) key (k)")
	db.act(`insert {k: 1, x: 2} into t2`)
	queryHashAll(db.Database,
		`t1 extend y = r union t2`)
}
