// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/apmckinlay/gsuneido/compile"
	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/index/ixkey"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/options"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/regex"
	"github.com/apmckinlay/gsuneido/util/slc"
)

func TestActionOffsets(t *testing.T) {
	db := heapDb()
	defer db.Close()
	db.adm("create tmp (a) key(a)")
	db.act("insert {a: 1} into tmp")
	ut := db.NewUpdateTran(AllPerms)
	defer ut.Abort()
	assert.T(t).This(DoAction(nil, ut, "update tmp set a = a + 1")).Is(1)
	rows := ParseQuery("tmp", ut, nil).Simple(nil)
	assert.T(t).This(len(rows)).Is(1)
	assert.T(t).This(rows[0].GetVal(SimpleHeader([]string{"a"}), "a", nil, nil)).Is(IntVal(2))
	assert.T(t).This(DoAction(nil, ut, "delete tmp")).Is(1)
	assert.T(t).This(len(ParseQuery("tmp", ut, nil).Simple(nil))).Is(0)
}

func TestKeys(t *testing.T) {
	test := func(query, expected string) {
		t.Helper()
		q := ParseQuery(query, testTran{}, nil)
		assert.T(t).This(idxsToS(q.Keys())).Is(expected)
	}
	test("table", "a")
	test("comp", "a+b+c")
	test("comp rename c to z", "a+b+z")
	test("table extend x=1, y=2", "a")
	test("table intersect table", "a")
	test("abc intersect bcd", "b, c")
	test("hist project item, cost", "item+cost")
	test("hist2 project date, item", "date")
	test("abc times inven", "b+item, c+item")
	test("abc union abc", "a+b+c") // not disjoint
	test("(bcd where b is 1) union (bcd where b is 2)", "b")
}

func TestForeignKeys(t *testing.T) {
	//	assert := assert.T(t)
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	MakeSuTran = func(qt QueryTran) *SuTran { return nil }
	test := func(key, index string) {
		t.Helper()
		// note that lin fields are different column names
		// and in a different order relative to the indexes
		doAdmin(db, "create hdr (a,b) key("+key+")")
		defer doAdmin(db, "drop hdr")
		act(db, "insert { a: '1\x00', b: 2 } into hdr")
		act(db, "insert { a: '3\x00', b: 4 } into hdr")
		doAdmin(db, "create lin (f,e,d) key(e) "+index+" in hdr("+key+")")
		defer doAdmin(db, "drop lin")

		// output (lin) block
		assert.This(func() { act(db, "insert { d: 9, e: 9 } into lin") }).
			Panics("blocked by foreign key")

		// output (lin) NO block
		act(db, "insert { d: '1\x00', e: 2, f: 5 } into lin")

		// update (lin) block
		assert.This(func() { act(db, "update lin set d = 9") }).
			Panics("blocked by foreign key")

		// update (lin) NO block
		act(db, "update lin set d = '3\x00', e = 4")

		// delete (hdr) block
		assert.This(func() { act(db, "delete hdr where a = '3\x00' and b = 4") }).
			Panics("blocked by foreign key")

		// delete (hdr) NO block
		act(db, "delete hdr where a = '1\x00' and b = 2")

		doAdmin(db, "drop lin")
		doAdmin(db, "create lin (f,e,d) key(e) "+index+" in hdr("+key+") cascade")
		act(db, "insert { d: '3\x00', e: 4, f: 5 } into lin")

		// update (hdr) cascade
		act(db, "update hdr set a = 33, b = 44")
		assert.This(queryAll(db, "hdr")).Is("a=33 b=44")
		data := queryAll(db, "lin")
		assert.Msg(data).That(strings.Contains(data, "d=33"))

		// delete (hdr) cascade
		act(db, "delete hdr")
		assert.This(queryAll(db, "lin")).Is("")
	}
	test("a", "key(d)")
	test("a", "index(d)")
	test("a", "index(d,e)")
	test("a,b", "index(d,e)")
	test("a,b", "index(d,e,f)")
	db.MustCheck()
}

func TestForeignKeyDeleteBlock(t *testing.T) {
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	MakeSuTran = func(qt QueryTran) *SuTran { return nil }
	doAdmin(db, "create hdr (a, b, c) key(a)")
	doAdmin(db, "create lin (d, e, f) key(e) index(d) in hdr(a)")
	act(db, "insert { a: '\x00', b: 'b1', c: 'c1'  } into hdr")
	act(db, "insert { d: '\x00', e: 'e1', f: 'f1' } into lin")
	assert.This(func() { act(db, "delete hdr where a = '\x00'") }).
		Panics("blocked by foreign key")
}

func TestForeignKeyDeleteCascade(t *testing.T) {
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	MakeSuTran = func(qt QueryTran) *SuTran { return nil }
	doAdmin(db, "create hdr (a, b, c) key(a)")
	doAdmin(db, "create lin (d, e, f) key(e) index(d,f) in hdr(a) cascade")
	act(db, "insert { a: '\x00', b: 'b1', c: 'c1'  } into hdr")
	act(db, "insert { d: '\x00', e: 'e1', f: 'f1' } into lin")
	act(db, "delete hdr where a is '\x00'")
	// cascade should delete lin
	assert.T(t).This(queryAll(db, "lin")).Is("")
}

func queryAll(db *db19.Database, query string) string {
	tran := sizeTran{db.NewReadTran(AllPerms)}
	q := ParseQuery(query, tran, nil)
	q, _, _ = Setup(&Thread{}, q, ReadMode, tran)
	// fmt.Println(format(0, q, 0))
	return queryAll2(q)
}

func queryAll2(q Query) string {
	hdr := q.Header()
	sep := ""
	var sb strings.Builder
	th := &Thread{}
	for row := q.Get(th, Next); !row.Eof(); row = q.Get(th, Next) {
		sb.WriteString(sep)
		sb.WriteString(row2str(hdr, row))
		sep = " | "
	}
	return sb.String()
}

// row2str does not include "" values
func row2str(hdr *Header, row Row) string {
	if row.Eof() {
		return "nil"
	}
	cols := slices.Clone(hdr.Columns)
	slices.Sort(cols)
	var sb strings.Builder
	sep := ""
	for _, col := range cols {
		val := row.GetVal(hdr, col, nil, nil)
		if !IsEmptyStr(val) {
			fmt.Fprint(&sb, sep, col, "=", AsStr(val))
			sep = " "
		}
	}
	return sb.String()
}

func TestSelKeys(t *testing.T) {
	defer ixkey.SetNewFormat(ixkey.NewFormat())
	for _, newFormat := range []bool{false, true} {
		ixkey.SetNewFormat(newFormat, newFormat)
		testSelKeys(t)
	}
}

func testSelKeys(t *testing.T) {
	sep := ixkey.Sep()
	max := ixkey.Max
	encode := false
	dstCols := []string{"one"}
	srcSels := Sels{{"two", "2"}, {"one", "1"}}
	test := func(org, end string) {
		t.Helper()
		o, e := selKeys(encode, dstCols, srcSels)
		assert.Msg("org").This(o).Is(org)
		assert.Msg("end").This(e).Is(end)
	}
	test("1", "1\x00")
	encode = true
	dstCols = []string{"one", "two"}
	test("1"+sep+"2", "1"+sep+"2"+sep+max)
	dstCols = []string{"a", "b", "c"}
	srcSels = Sels{{"a", "1"}}
	test("1", "1"+sep+max)
	// trailing empty values are trimmed from org, but not a trailing zero
	zero := ixkey.Encode("1\x00")
	srcSels = Sels{{"a", "1\x00"}, {"b", ""}}
	test(zero, zero+sep+sep+max)
}

func TestQueryBug(*testing.T) {
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	MakeSuTran = func(qt QueryTran) *SuTran { return nil }
	doAdmin(db, "create tmp (a,b) key(a)")
	act(db, "insert { a: 1 } into tmp")
	assert.This(queryAll(db, "tmp where b > 0")).Is("")
	// inconsistent with the language, but how it has worked historically
}

func TestExtendAllRules(*testing.T) {
	MakeSuTran = func(qt QueryTran) *SuTran { return nil }
	db := testDb()
	defer db.Close()
	tran := db.NewReadTran(AllPerms)
	q := ParseQuery("cus extend Foo, n=1, Bar", tran, nil)
	q, _, _ = Setup(&Thread{}, q, ReadMode, tran)
	assert.This(len(q.Header().Fields)).Is(2)
	q = ParseQuery("cus extend Foo, Bar", tran, nil)
	q, _, _ = Setup(&Thread{}, q, ReadMode, tran)
	assert.This(len(q.Header().Fields)).Is(1)
}

func TestDuplicateKey(*testing.T) {
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	MakeSuTran = func(qt QueryTran) *SuTran { return nil }
	doAdmin(db, "create tmp (k,u,i) key(k) index unique(u) index(i)")
	act(db, "insert { k: 1, u: 2, i: 3 } into tmp")
	act(db, "insert { k: 11, u: 22, i: 3 } into tmp")
	assert.This(func() { act(db, "insert { k: 11, u: 0, i: 0 } into tmp") }).
		Panics("duplicate key")
	assert.This(func() { act(db, "insert { k: 0, u: 22, i: 0 } into tmp") }).
		Panics("duplicate key")
	act(db, "insert { k: 111, u: 222, i: 3 } into tmp")
	act(db, "insert { k: 1111, u: '' } into tmp")
	act(db, "insert { k: 11111, u: '' } into tmp")
}

func TestWhereLowerIndex(t *testing.T) {
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	MakeSuTran = func(qt QueryTran) *SuTran { return nil }
	doAdmin(db, "create t1 (a, b, b_lower!) key(a) index(b_lower!)")
	act(db, "insert {a: '2', b: '8'} into t1")
	act(db, "insert {a: '3', b: '7'} into t1")
	act(db, "insert {a: '4', b: '8'} into t1")
	act(db, "insert {a: '5', b: '7'} into t1")
	act(db, "insert {a: '6', b: '7'} into t1")
	act(db, "insert {a: '7', b: '7'} into t1")
	db.Persist()
	rt := db.NewReadTran(AllPerms)
	q := ParseQuery("t1 where b_lower! = '8'", rt, nil)
	q, _, _ = Setup(&Thread{}, q, ReadMode, rt)
	assert.T(t).This(String(q)).Is("t1^(b_lower!,a) where b_lower! is '8'")
}

func TestJoinBug(t *testing.T) {
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	MakeSuTran = func(qt QueryTran) *SuTran { return nil }
	doAdmin(db, "create t1 (a) key(a)")
	doAdmin(db, "create t2 (a, b) key(a,b)")
	act(db, "insert {a: '1'} into t1")
	act(db, "insert {a: '1', b: '2'} into t2")
	assert.T(t).This(queryAll(db, "t1 join t2")).Is("a=1 b=2")
}

func TestSelectOnSingleton(t *testing.T) {
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	MakeSuTran = func(qt QueryTran) *SuTran { return nil }
	doAdmin(db, "create t1 (a) key(a)")
	doAdmin(db, "create t2 (a, b) key()")
	act(db, "insert {a: '1'} into t1")
	act(db, "insert {a: '1', b: '2'} into t2")
	assert.T(t).This(queryAll(db, "t1 leftjoin t2")).Is("a=1 b=2")
}

func TestLookupOnSingleton(t *testing.T) {
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	MakeSuTran = func(qt QueryTran) *SuTran { return nil }
	doAdmin(db, "create tmp (a,b,c) key()")
	tbl := NewTable(db.NewReadTran(AllPerms), "tmp")
	hdr := tbl.Header()

	sels := Sels{{"a", Pack(IntVal(1))}, {"b", Pack(IntVal(2))}}
	row := lookup(tbl, sels, nil, nil)
	assert.T(t).That(row.Eof())

	act(db, "insert {a: 1, b: 2, c: 3} into tmp")
	tbl = NewTable(db.NewReadTran(AllPerms), "tmp")
	// existent row
	row = lookup(tbl, sels, nil, nil)
	assert.T(t).This(row2str(hdr, row)).Is("a=1 b=2 c=3")
	// nonexistent row
	sels = Sels{{"a", Pack(IntVal(3))}, {"b", Pack(IntVal(4))}}
	row = lookup(tbl, sels, nil, nil)
	assert.T(t).That(row.Eof())
}

func TestSingleton(t *testing.T) {
	assert := assert.T(t)
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	MakeSuTran = func(qt QueryTran) *SuTran { return nil }
	doAdmin(db, "create tmp (a,b) key(a) key(b)")
	act(db, "insert { a: 1, b: 2 } into tmp")
	act(db, "insert { a: 3, b: 4 } into tmp")
	tran := sizeTran{db.NewReadTran(AllPerms)}
	q := ParseQuery("tmp where a = 3", tran, nil)
	q = setupIndex(q, ReadMode, tran, []string{"b"})
	assert.This(String(q)).Is("tmp^(a) where*1 a is 3") // singleton
	// reading by a, but singleton so we can Select/Lookup on b
	bsels := Sels{{"b", Pack(SuInt16(4))}}
	q.Select(bsels)
	assert.This(queryAll2(q)).Is("a=3 b=4")
	hdr := q.Header()
	assert.This(row2str(hdr, q.Lookup(nil, bsels))).Is("a=3 b=4")

	bsels = Sels{{"b", Pack(SuInt16(2))}}
	q.Select(bsels)
	assert.This(queryAll2(q)).Is("")
	assert.That(q.Lookup(nil, bsels).Eof())
}

func TestWhereSplitBug(t *testing.T) {
	Global.TestDef("Rule_hx",
		compile.Constant("function() { return .b }"))
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	MakeSuTran = func(qt QueryTran) *SuTran { return nil }
	doAdmin(db, "create tmp1 (a, b, hx) key (a)")
	doAdmin(db, "create tmp2 (a, b) key (a)")

	act(db, "insert { a: 1, b: 2 } into tmp2")
	assert.T(t).This(queryAll(db, "tmp1 union (tmp2 extend hx)")).
		Is("a=1 b=2")
	assert.T(t).This(queryAll(db, "(tmp1 union (tmp2 extend hx)) where hx = 2")).
		Is("a=1 b=2")

	act(db, "insert { a: 1, b: 2, hx: 2 } into tmp1")
	assert.T(t).This(queryAll(db, "tmp1 join (tmp2 extend hx)")).
		Is("a=1 b=2 hx=2")
	assert.T(t).This(queryAll(db, "(tmp1 join (tmp2 extend hx)) where hx = 2")).
		Is("a=1 b=2 hx=2")
}

func TestIntersectRuleBug(t *testing.T) {
	Global.TestDef("Rule_r",
		compile.Constant("function() { return 123 }"))
	db := heapDb()
	db.adm("create tmp (k, R) key(k)")
	db.act("insert { k: 1 } into tmp")
	s := queryAll(db.Database, "tmp intersect tmp")
	assert.This(s).Is("k=1")
}

func TestJoinRuleBug(t *testing.T) {
	Global.TestDef("Rule_r",
		compile.Constant("function() { return 123 }"))
	db := heapDb()
	db.adm("create tmp (k, R) key(k)")
	db.act("insert { k: 1 } into tmp")
	s := queryAll(db.Database, "tmp join tmp")
	assert.This(s).Is("k=1")
}

func TestJoin_splitSelect(t *testing.T) {
	joinRev = impossible
	defer func() { joinRev = 0 }()
	q1 := newTestQop([]string{"a", "b", "c"})
	q1.indexes = [][]string{{"a"}}
	q2 := newTestQop([]string{"c", "d", "e"})
	q1.indexes = [][]string{{"c"}}
	q2.fixed = Fixed{
		{col: "c", values: fixvals("1")},
		{col: "e", values: fixvals("2", "")},
	}
	jn := NewJoin(q1, q2, nil, nil).(*Join)
	assert.This(jn.by).Is([]string{"c"})

	sels := Sels{{"a", fixvals("9")[0]}, {"c", fixvals("1")[0]}}
	jn.Select(sels)
	assert.This(q1.sels).Is(sels)
}

func fixvals(strs ...string) []string {
	return slc.MapFn(strs, func(s string) string {
		return Pack(SuStr(s))
	})
}

type TestQop struct {
	Nothing
	sels Sels
}

func newTestQop(cols []string) *TestQop {
	q := &TestQop{}
	q.header = SimpleHeader(cols)
	return q
}

func (q *TestQop) Indexes() [][]string { // override Nothing
	return q.indexes
}

func (q *TestQop) Keys() [][]string { // override Nothing
	if q.keys == nil {
		return q.indexes
	}
	return q.keys
}

func (q *TestQop) Select(sels Sels) {
	q.sels = sels
}

func (q *TestQop) fastSingle() bool { // override Nothing
	return false
}

func TestReqsForTimes(t *testing.T) {
	test := func(n1, n2 int, req, expected1, expected2 Require) {
		t.Helper()
		src1 := &QueryMock{ColumnsResult: []string{"a"}, NrowsN: n1}
		src2 := &QueryMock{ColumnsResult: []string{"x"}, NrowsN: n2}
		req1, req2 := reqsForTimes(src1, src2, req)
		assert.T(t).This(req1).Is(expected1)
		assert.T(t).This(req2).Is(expected2)
	}
	test(4, 8, NoneReq(.5), NoneReq(.5), NoneReq(2))
	test(4, 8, OrderReq([]string{"a"}, .5),
		OrderReq([]string{"a"}, .5), NoneReq(2))
	test(4, 8, GroupReq([]string{"a"}, .5, 3),
		GroupReq([]string{"a"}, .5, 3), NoneReq(2))
	test(0, 8, NoneReq(.5), NoneReq(1), NoneReq(.125))
	test(4, 0, NoneReq(.5), NoneReq(.25), NoneReq(1))
	test(0, 0, NoneReq(.5), NoneReq(1), NoneReq(1))
	test(4, 0, GroupReq([]string{"a"}, .5, 3),
		GroupReq([]string{"a"}, .25, 3), NoneReq(1))
	unique := UniqueReq([]string{"a", "x"}, 3)
	test(4, 8, unique, UniqueReq([]string{"a"}, 3), UniqueReq([]string{"x"}, 3))
	test(0, 8, unique, UniqueReq([]string{"a"}, 3), UniqueReq([]string{"x"}, 3))
	test(4, 0, unique, UniqueReq([]string{"a"}, 3), UniqueReq([]string{"x"}, 3))
	test(0, 0, unique, UniqueReq([]string{"a"}, 3), UniqueReq([]string{"x"}, 3))
}

func TestTimesLookupEmpty(t *testing.T) {
	db := heapDb()
	defer db.Close()
	db.adm("create tmp1 (a) key(a)")
	db.adm("create tmp2 (x) key(x)")
	test := func(query string) {
		t.Helper()
		tran := db.NewReadTran(AllPerms)
		q := ParseQuery(query, tran, nil)
		q, _, _ = SetupReq(nil, q, ReadMode, tran, UniqueReq([]string{"a", "x"}, 1))
		assert.T(t).That(q.Lookup(nil, Sels{{"a", Pack(One)}, {"x", Pack(One)}}).Eof())
	}
	test("tmp1 times tmp2")
	db.act("insert { a: 1 } into tmp1")
	db.act("insert { a: 2 } into tmp1")
	test("tmp1 times tmp2")
	test("tmp2 times tmp1")
}

func TestTimesLookup(t *testing.T) {
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	MakeSuTran = func(qt QueryTran) *SuTran { return nil }
	doAdmin(db, "create tmp1 (a, b) key (a)")
	act(db, "insert { a: 1, b: 2 } into tmp1")
	act(db, "insert { a: 3, b: 4 } into tmp1")
	doAdmin(db, "create tmp2 (x, y) key (x)")
	act(db, "insert { x: 5, y: 6 } into tmp2")
	act(db, "insert { x: 7, y: 8 } into tmp2")

	tran := db.NewReadTran(AllPerms)
	q := ParseQuery("tmp1 times tmp2", tran, nil)
	req := UniqueReq([]string{"a", "x"}, 1)
	q, _, _ = SetupReq(nil, q, ReadMode, tran, req)
	test := func(a, x int, expected string) {
		sels := Sels{{"a", Pack(SuInt16(a))}, {"x", Pack(SuInt16(x))}}
		row := q.Lookup(nil, sels)
		assert.T(t).This(fmt.Sprint(row)).Is(expected)
	}
	test(3, 7, "[{3, 4} {7, 8}]")
	test(1, 5, "[{1, 2} {5, 6}]")
	test(3, 5, "[{3, 4} {5, 6}]")
	test(1, 7, "[{1, 2} {7, 8}]")
}

func TestWhereMatchOnUniqueIndexWithEmptyFields(t *testing.T) {
	db := heapDb()
	defer db.Close()

	db.adm("create tmp (k, u, data) key(k) index unique(u)")
	db.act("insert { k: 1, u: '', data: 'first' } into tmp")
	db.act("insert { k: 2, u: '', data: 'second' } into tmp")
	db.act("insert { k: 3, u: 'x', data: 'third' } into tmp")

	tran := db.NewReadTran(AllPerms)
	q := ParseQuery("tmp where u =~ 'x'", tran, nil)
	q, _, _ = Setup(&Thread{}, q, ReadMode, tran)

	assert.T(t).This(queryAll2(q)).Is("data=third k=3 u=x")
}

func TestSummarizeWhere(t *testing.T) {
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	MakeSuTran = func(qt QueryTran) *SuTran { return nil }
	doAdmin(db, "create tmp (a, b) key(a) key(b)")
	for i := range 1000 {
		t := db.NewUpdateTran(AllPerms)
		var rb RecordBuilder
		rb.Add(IntVal(i))
		rb.Add(IntVal(i))
		t.Output(nil, "tmp", rb.Build())
		t.Commit()
	}
	db.Persist() // flush to btree so RangeFrac works
	strategy := func(query string) string {
		rt := db.NewReadTran(AllPerms)
		q := ParseQuery(query, rt, nil)
		q, _, _ = Setup(&Thread{}, q, ReadMode, rt)
		return String(q)
	}
	assert.T(t).This(strategy("tmp summarize max a")).
		Is("tmp^(a) summarize-idx* max a")
	assert.T(t).This(strategy("tmp summarize max b")).
		Is("tmp^(b) summarize-idx* max b")

	// a > 2 is not selective, so it's better to use the index for summarize
	assert.T(t).This(strategy("tmp where a > 2 summarize max b")).
		Is("tmp^(b) where a > 2 summarize-idx* max b")

	// a < 2 is selective, so it's better to use the index for where
	assert.T(t).This(strategy("tmp where a < 2 summarize max b")).
		Is("tmp^(a) where a < 2 summarize-seq* max b")
}

func TestSummarizeSameNameOutput(t *testing.T) {
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	MakeSuTran = func(qt QueryTran) *SuTran { return nil }
	doAdmin(db, "create sh (k, item, cost, count) key(k) index(item)")
	act(db, "insert {k: 1, item: 'disk', cost: 100, count: 5} into sh")
	act(db, "insert {k: 2, item: 'disk', cost: 200, count: 5} into sh")
	act(db, "insert {k: 3, item: 'pen', cost: 10, count: 1} into sh")
	doAdmin(db, "create sz (k, z) key(k)")
	act(db, "insert {k: 2, z: 'two'} into sz")
	act(db, "insert {k: 3, z: 'three'} into sz")
	test := func(query, expected string) {
		t.Helper()
		assert.T(t).This(queryAll(db, query)).Is(expected)
	}
	// an output column with the same name as a source column
	test("sh summarize item, cost = max cost where cost < 150",
		"cost=10 item=pen")
	test("sh summarize item, count where count > 3", "")
	// whole row (single min or max on a key with no by)
	test("sh summarize max k where item is 'disk'", "")
	test("sh summarize max k project item", "item=pen")
	// Transform must not remove the inner project (adding cost and count)
	test("sh project k, item summarize max k", "item=pen k=3 max_k=3")
	// Select (via join) on a summarize-idx must not go to the source
	test("sz leftjoin (sh summarize max k)",
		"k=2 z=two | cost=10 count=1 item=pen k=3 max_k=3 z=three")
}

// Transform must not change whether a summarize is whole row
// because that changes the columns.
func TestSummarizeWholeRowTransformBug(t *testing.T) {
	db := heapDb()
	defer db.Close()
	db.adm("create tmp (k, a, b) key(k)")
	db.act("insert { k: 1, a: 5, b: 10 } into tmp")
	db.act("insert { k: 2, a: 5, b: 20 } into tmp")
	db.act("insert { k: 3, a: 6, b: 40 } into tmp")
	tran := db.NewReadTran(AllPerms)
	// the where makes the source of the outer summarize a single row,
	// but once it is moved, the inner summarize has key(a) instead of key()
	q := ParseQuery("tmp summarize a, t = total b where a is 5 summarize max t",
		tran, nil)
	cols := slices.Clone(q.Columns())
	assert.T(t).This(cols).Is([]string{"a", "t", "max_t"})
	q, _, _ = Setup(&Thread{}, q, ReadMode, tran)
	assert.T(t).This(q.Columns()).Is(cols)
	assert.T(t).This(queryAll2(q)).Is("a=5 max_t=30 t=30")
}

// When the by columns are all fixed, a join can do a Lookup on a summarize
// using only computed columns.
func TestSummarizeLookupFixedByBug(t *testing.T) {
	db := heapDb()
	defer db.Close()
	db.adm("create tmp (k, a, b) key(k)")
	db.act("insert { k: 1, a: 5, b: 10 } into tmp")
	db.act("insert { k: 2, a: 5, b: 20 } into tmp")
	db.act("insert { k: 3, a: 6, b: 40 } into tmp")
	db.adm("create lin (n, m) key(n)")
	db.act("insert { n: 1, m: 20 } into lin")
	db.act("insert { n: 2, m: 40 } into lin")
	db.act("insert { n: 3, m: 20 } into lin")
	db.act("insert { n: 4, m: 30 } into lin")
	test := func(query, expected string) {
		t.Helper()
		// CursorMode does not allow temp indexes
		for _, mode := range []Mode{ReadMode, CursorMode} {
			tran := db.NewReadTran(AllPerms)
			q := ParseQuery(query, tran, nil)
			q, _, _ = Setup(&Thread{}, q, mode, tran)
			assert.T(t).Msg(String(q)).This(queryAll2(q)).Is(expected)
		}
	}
	// by is not a key of the source
	test("lin join (tmp where a is 5 summarize a, m = max b)",
		"a=5 m=20 n=1 | a=5 m=20 n=3")
	test("lin leftjoin (tmp where a is 5 summarize a, m = max b)",
		"a=5 m=20 n=1 | m=40 n=2 | a=5 m=20 n=3 | m=30 n=4")
	test("lin join (tmp where a is 9 summarize a, m = max b)", "")
	// by is a key of the source
	test("lin join (tmp where a is 5 summarize a, t = total b "+
		"summarize a, m = max t)",
		"a=5 m=30 n=4")
}

// TestMissingRuleKnownBug documents a known bug.
// If only one source of a union (or minus, intersect, or leftjoin) has a rule,
// the optimizer treats it as "" on rows from the other source,
// but it is actually evaluated, so the results can be wrong.
//
// It is not fixed because existing queries could depend on the behavior.
// Treating it as "" often eliminates the other source,
// which makes the query updateable, faster, and able to be used by a cursor.
func TestMissingRuleKnownBug(t *testing.T) {
	t.Skip("known bug")
	Global.TestDef("Rule_reviewrule",
		compile.Constant("function() { return .b }"))
	db := heapDb()
	defer db.Close()
	db.adm("create stored (k, b, reviewrule) key(k)")
	db.act("insert { k: 1, b: 0, reviewrule: 5 } into stored")
	db.adm("create derived (k, b, Reviewrule) key(k)")
	db.act("insert { k: 2, b: 5 } into derived")
	db.adm("create omitted (k, b) key(k)")
	db.act("insert { k: 3, b: 5 } into omitted")
	db.act("insert { k: 4, b: 6 } into omitted")
	test := func(query, expected string) {
		t.Helper()
		testKeys(t, db, query, expected)
	}
	// where moved into the sources
	test("derived union omitted where reviewrule is 5", "2 3")
	test("(stored union derived) union omitted where reviewrule is 5", "1 2 3")
	// fixed
	test("(derived where reviewrule is 5) union omitted where reviewrule is 6",
		"4")
}

func TestUnionRuleWarning(t *testing.T) {
	defer options.WarningsThrow.Store(options.WarningsThrow.Load())
	options.WarningsThrow.Store(regex.Compile("^UNION RULE"))
	db := heapDb()
	defer db.Close()
	db.adm("create stored (k, b, urule) key(k)")
	db.adm("create derived (k, b, Urule) key(k)")
	db.adm("create omitted (k, b, b_lower!) key(k)")
	db.adm("create lin (n, urule) key(n)")
	check := func(query string) {
		q := ParseQuery(query, db.NewReadTran(AllPerms), nil)
		UnionRuleWarning(query, q)
	}
	warns := func(query string) {
		t.Helper()
		assert.T(t).This(func() { check(query) }).
			Panics("UNION RULE on only one source: urule")
	}
	const un = "(derived union omitted) "
	warns(un + "where urule is 5")
	warns("(omitted union derived) where urule is 5")
	warns("(stored union derived) where urule is 5")
	warns("(derived minus omitted) where urule is 5")
	warns("(derived intersect stored) where urule is 5")
	warns(un + "extend x = urule $ b")
	warns(un + "summarize urule, count")
	warns(un + "summarize b, total urule")
	warns(un + "sort urule")
	warns(un + "join by(urule) lin")
	warns("lin leftjoin by(urule) " + un)
	warns(un + "rename b to c where c is 1 and urule is 5")
	warns("(" + un + "union omitted) where urule is 5")
	assert.T(t).This(func() { check(un + "rename urule to r where r is 5") }).
		Panics("UNION RULE on only one source: r ")

	// not used
	check(un)
	check(un + "where b is 5")
	check(un + "remove urule extend urule = 1 where urule is 1")
	check(un + "summarize b, urule = count where urule is 1")
	// not only one source
	check("(derived union derived) where urule is 5")
	check("(derived union (omitted extend urule)) where urule is 5")
	check("(stored union omitted) where urule is 5")
	check("(stored union omitted) where b_lower! is 5")
	// used within a source
	check("(derived where urule is 5) union omitted")
	check(un + "where urule is 5 /* CHECKQUERY SUPPRESS: UNION RULE */")
}

// TestSingletonRuleKnownBug documents a known bug.
// singletonFilter only looks at stored fields,
// so Select on a rule does not match a single row (empty key) table.
//
// It is not fixed because existing queries could depend on the behavior.
func TestSingletonRuleKnownBug(t *testing.T) {
	t.Skip("known bug")
	Global.TestDef("Rule_singlerule",
		compile.Constant("function() { return .k + 3 }"))
	db := heapDb()
	defer db.Close()
	db.adm("create single1 (k, Singlerule) key()")
	db.act("insert { k: 2 } into single1")
	db.adm("create single2 (k, b) key()")
	db.act("insert { k: 3, b: 5 } into single2")
	db.adm("create lin (n, k, singlerule) key(n)")
	db.act("insert { n: 1, k: 2, singlerule: 5 } into lin")
	db.act("insert { n: 2, k: 2, singlerule: 6 } into lin")
	db.act("insert { n: 3, k: 3, singlerule: 6 } into lin")
	testKeys(t, db, "lin join by(k, singlerule) (single1 union single2)", "2 3")
}

// testKeys checks the k values from a query, evaluating rules
func testKeys(t *testing.T, db heapdb, query, expected string) {
	t.Helper()
	tran := db.NewReadTran(AllPerms)
	th := &Thread{}
	q := ParseQuery(query, tran, nil)
	q, _, _ = Setup(&Thread{}, q, ReadMode, tran)
	var ks []string
	for row := q.Get(th, Next); !row.Eof(); row = q.Get(th, Next) {
		ks = append(ks, row.GetVal(q.Header(), "k", th, nil).String())
	}
	slices.Sort(ks)
	assert.T(t).Msg(String(q)).This(strings.Join(ks, " ")).Is(expected)
}

// Extend stores a reference to a rule by name.
// If something else gets that name, the reference must still mean the rule.
func TestExtendRuleRenameBug(t *testing.T) {
	Global.TestDef("Rule_extrule1",
		compile.Constant("function() { return .b }"))
	Global.TestDef("Rule_extrule2",
		compile.Constant("function() { return .c }"))
	db := heapDb()
	defer db.Close()
	db.adm("create stored (k, b, c, extrule1) key(k)")
	db.act("insert { k: 1, b: 0, c: 0, extrule1: 5 } into stored")
	db.adm("create derived (k, b, c, Extrule1, Extrule2) key(k)")
	db.act("insert { k: 2, b: 5, c: 6 } into derived")
	test := func(query, expected string) {
		t.Helper()
		tran := db.NewReadTran(AllPerms)
		q := ParseQuery(query, tran, nil)
		q, _, _ = Setup(&Thread{}, q, ReadMode, tran)
		hdr := q.Header()
		th := &Thread{}
		var rows []string
		for row := q.Get(th, Next); !row.Eof(); row = q.Get(th, Next) {
			s := ""
			for _, col := range hdr.Columns {
				if col == "b" || col == "c" {
					continue
				}
				val := row.GetVal(hdr, col, th, nil)
				s += col + "=" + val.String() + " "
				assert.T(t).Msg("GetRawVal", col).
					This(Unpack(row.GetRawVal(hdr, col, th, nil))).Is(val)
				rec := SuRecordFromRow(row, hdr, "", nil, 0)
				assert.T(t).Msg("SuRecord", col).
					This(rec.Get(th, StrVal(col))).Is(val)
			}
			rows = append(rows, strings.TrimSpace(s))
		}
		slices.Sort(rows)
		assert.T(t).Msg(String(q)).This(strings.Join(rows, " | ")).Is(expected)
	}
	// refers to itself
	const store = "derived remove extrule2 extend x = extrule1 " +
		"remove extrule1 rename x to extrule1"
	test(store, "k=2 extrule1=5")
	test(store+" where extrule1 is 5", "k=2 extrule1=5")
	test(store+" where extrule1 is 6", "")
	test("stored union ("+store+")", "k=1 extrule1=5 | k=2 extrule1=5")
	test("stored union ("+store+") where extrule1 is 5",
		"k=1 extrule1=5 | k=2 extrule1=5")
	test(store+" summarize extrule1, n = count", "extrule1=5 n=1")
	// refer to each other
	test("derived extend x = extrule1, y = extrule2 "+
		"remove extrule1, extrule2 rename x to extrule2, y to extrule1",
		"k=2 extrule2=5 extrule1=6")
	// refers to a column that is gone
	const gone = "derived remove extrule2 extend x = extrule1 remove extrule1"
	test(gone, "k=2 x=5")
	test(gone+" where x is 5", "k=2 x=5")
	test(gone+" extend y = x + 1", "k=2 x=5 y=6")
	test(gone+" summarize t = total x", "t=5")
	test("derived project k, b, extrule1 extend x = extrule1 "+
		"rename extrule1 to extrule3 project k, b, x", "k=2 x=5")
	// refers to a different stored field
	test("derived remove extrule2 extend x = extrule1 "+
		"remove extrule1 extend extrule1 = 9", "k=2 x=5 extrule1=9")
}

// There should be a warning if and only if
// fixing extend of a rule changed the value.
func TestExtendRuleWarning(t *testing.T) {
	defer options.WarningsThrow.Store(options.WarningsThrow.Load())
	options.WarningsThrow.Store(regex.Compile("^query extend forward"))
	Global.TestDef("Rule_warnrule",
		compile.Constant("function() { return .b }"))
	db := heapDb()
	defer db.Close()
	db.adm("create derived (k, j, b, Warnrule) key(k)")
	db.act("insert { k: 1, j: 1, b: 5 } into derived")
	db.adm("create same (j, warnrule) key(j)")
	db.act("insert { j: 1, warnrule: 5 } into same")
	db.adm("create different (j, warnrule) key(j)")
	db.act("insert { j: 1, warnrule: 9 } into different")
	same := func(query string) {
		tran := db.NewReadTran(AllPerms)
		q := ParseQuery(query, tran, nil)
		q, _, _ = Setup(&Thread{}, q, ReadMode, tran)
		th := &Thread{}
		for row := q.Get(th, Next); !row.Eof(); row = q.Get(th, Next) {
			SuRecordFromRow(row, q.Header(), "", nil, 0).Get(th, SuStr("x"))
			for _, col := range q.Header().Columns {
				row.GetRawVal(q.Header(), col, th, nil)
			}
		}
	}
	changed := func(query, expected string) {
		t.Helper()
		assert.T(t).This(func() { same(query) }).Panics(expected)
	}
	const ext = "derived extend x = warnrule "
	const rem = ext + "remove warnrule "
	same(ext)
	same(rem)
	same(ext + "extend y = x + 1")
	same("(" + ext + ") join by(j, warnrule) same")
	same("(" + rem + ") join by(j) same")
	same("derived extend x = (warnrule) $ '' remove warnrule extend y = x")
	changed(rem+"extend y = x + 1",
		"query extend forward: x = warnrule, was: \"\", now: 5")
	changed("("+rem+") join by(j) different",
		"query extend forward: x = warnrule, was: 9, now: 5")
	changed(rem+"rename x to warnrule",
		"query extend forward: warnrule = warnrule, was: \"\", now: 5")
	// the target name is reused by a stored field that is empty
	db.adm("create empty (j, warnrule) key(j)")
	db.act("insert { j: 1 } into empty")
	changed("("+rem+") join by(j) empty extend y = x + 1",
		"query extend forward: x = warnrule, was: \"\", now: 5")
}

func TestProjectNoneHashProject(t *testing.T) {
	// ProjectNone must pass the thread to its source,
	// a hash project (project-map) requires it
	db := testDb()
	defer db.Close()
	tran := sizeTran{db.NewReadTran(AllPerms)}
	q := ParseQuery("(customer times inven) project city, qty project city",
		tran, nil)
	q, _, _ = Setup(&Thread{}, q, ReadMode, tran)
	assert.T(t).That(queryAll2(q) != "")
}

// A project of a summarize must not discard the summarize
// if it is what makes a rule column physical.
func TestProjectSummarizeRuleBug(t *testing.T) {
	Global.TestDef("Rule_sumrule",
		compile.Constant("function() { return .b }"))
	db := heapDb()
	defer db.Close()
	db.adm("create tmp (k, b, c, Sumrule) key(k)")
	db.act("insert { k: 1, b: 5, c: 7 } into tmp")
	db.act("insert { k: 2, b: 6, c: 7 } into tmp")
	db.act("insert { k: 3, b: 6, c: 7 } into tmp")
	test := func(query, expected string) {
		t.Helper()
		tran := db.NewReadTran(AllPerms)
		q := ParseQuery(query, tran, nil)
		q, _, _ = Setup(&Thread{}, q, ReadMode, tran)
		hdr := q.Header()
		th := &Thread{}
		var rows []string
		for row := q.Get(th, Next); !row.Eof(); row = q.Get(th, Next) {
			s := ""
			for _, col := range hdr.Columns {
				s += col + "=" + row.GetVal(hdr, col, th, nil).String() + " "
			}
			rows = append(rows, strings.TrimSpace(s))
		}
		slices.Sort(rows)
		assert.T(t).Msg(String(q)).This(strings.Join(rows, " | ")).Is(expected)
	}
	const sum = "tmp summarize sumrule, c, min k project "
	test(sum+"sumrule, c rename sumrule to r", "r=5 c=7 | r=6 c=7")
	test(sum+"sumrule", "sumrule=5 | sumrule=6")
	// no rule in the project so the summarize can still be discarded
	test(sum+"c", "c=7")
	// extend of a rule is a field, but it holds a reference to the rule
	const ext = "tmp extend x = sumrule "
	test(ext+"summarize x, c, min k project x, c", "x=5 c=7 | x=6 c=7")
	test(ext+"summarize x, c, min k project x", "x=5 | x=6")
	test(ext+"rename x to y summarize y, c, min k project y", "y=5 | y=6")
	test(ext+"where c is 7 extend z = x summarize z, c, min k project z",
		"z=5 | z=6")
	test("("+ext+"remove sumrule) join by(k) (tmp project k) "+
		"summarize x, c, min k project x", "x=5 | x=6")
}

// TestProjectSummarizeMerge checks that a project of a summarize
// is combined into a single operation when possible.
func TestProjectSummarizeMerge(t *testing.T) {
	Global.TestDef("Rule_mergerule",
		compile.Constant("function() { return .b }"))
	Global.TestDef("Rule_unusedrule",
		compile.Constant("function() { throw 'should not be evaluated' }"))
	db := heapDb()
	defer db.Close()
	db.adm("create tmp (k, b, c, Mergerule, Unusedrule) key(k)")
	db.act("insert { k: 1, b: 5, c: 7 } into tmp")
	db.act("insert { k: 2, b: 6, c: 7 } into tmp")
	db.act("insert { k: 3, b: 6, c: 8 } into tmp")
	test := func(query, strategy, expected string) {
		t.Helper()
		tran := db.NewReadTran(AllPerms)
		q := ParseQuery(query, tran, nil)
		q, _, _ = Setup(&Thread{}, q, ReadMode, tran)
		assert.T(t).This(String(q)).Is(strategy)
		hdr := q.Header()
		th := &Thread{}
		var rows []string
		for row := q.Get(th, Next); !row.Eof(); row = q.Get(th, Next) {
			s := ""
			for _, col := range hdr.Columns {
				s += col + "=" + row.GetVal(hdr, col, th, nil).String() + " "
			}
			rows = append(rows, strings.TrimSpace(s))
		}
		slices.Sort(rows)
		assert.T(t).Msg(query).This(strings.Join(rows, " | ")).Is(expected)
	}
	// no totals, with a rule
	test("tmp summarize mergerule, unusedrule, min k project mergerule",
		"tmp^(k) summarize-map mergerule",
		"mergerule=5 | mergerule=6")
	test("tmp summarize k, mergerule, unusedrule, min c project k, mergerule",
		"tmp^(k) summarize-seq k, mergerule",
		"k=1 mergerule=5 | k=2 mergerule=6 | k=3 mergerule=6")
	// no totals, no rule
	test("tmp summarize b, unusedrule, min k project b",
		"tmp^(k) project-map b",
		"b=5 | b=6")
	// the remaining by columns contain a key
	test("tmp summarize k, b, unusedrule, count, min c project k, min_c",
		"tmp^(k) summarize-seq k, min c",
		"k=1 min_c=7 | k=2 min_c=7 | k=3 min_c=8")
	// the omitted by columns do affect the grouping
	test("tmp summarize b, c, count project b, count",
		"tmp^(k) summarize-map b, c, count project-map b, count",
		"b=5 count=1 | b=6 count=1")
	// must not become a whole row summarize
	test("tmp where k is 2 summarize k, count, min c project min_c",
		"tmp^(k) where*1 k is 2 summarize-seq k, count, min c project-copy min_c",
		"min_c=7")
}

func TestProjectSummarizeRuleWarning(t *testing.T) {
	defer options.WarningsThrow.Store(options.WarningsThrow.Load())
	options.WarningsThrow.Store(regex.Compile("^query project summarize rule"))
	db := heapDb()
	defer db.Close()
	db.adm("create tmp (k, b, c, Sumrule) key(k)")
	setup := func(query string) {
		tran := db.NewReadTran(AllPerms)
		Setup(&Thread{}, ParseQuery(query, tran, nil), ReadMode, tran)
	}
	warns := func(query string) {
		t.Helper()
		assert.T(t).This(func() { setup(query) }).
			Panics("query project summarize rule: tmp")
	}
	warns("tmp summarize sumrule, c, min k project sumrule")
	warns("tmp extend x = sumrule summarize x, c, min k project x")
	// no rule in the project
	setup("tmp summarize sumrule, c, min k project c")
	// the summarize was never discarded
	setup("tmp summarize sumrule, c, min k project sumrule, min_k")
	setup("tmp summarize sumrule, c, min k")
}
