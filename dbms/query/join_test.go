// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	"strings"
	"testing"

	"github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestJoin_nrows(t *testing.T) {
	test := func(n1, p1, n2, p2, expected int) {
		t.Helper()
		j1n := Join{joinType: one_to_many}
		jn1 := Join{joinType: many_to_one}
		assert.T(t).Msg(n1, "/", p1, one_to_many, n2, "/", p2, "=>", expected).
			This(j1n.nrows(n1, p1, n2, p2)).Is(expected)
		assert.T(t).Msg(n1, "/", p1, many_to_one, n2, "/", p2, "=>", expected).
			This(jn1.nrows(n2, p2, n1, p1)).Is(expected)
	}
	test(0, 100, 2000, 2000, 0)
	test(1, 100, 2000, 2000, 20)
	test(2, 100, 2000, 2000, 40)
	test(90, 100, 2000, 2000, 1800)
	test(100, 100, 2000, 2000, 2000)

	test(100, 100, 0, 2000, 0)
	test(100, 100, 1, 2000, 1)
	test(100, 100, 10, 2000, 10)
	test(100, 100, 200, 2000, 200)
	test(100, 100, 1800, 2000, 1800)

	test(2, 100, 200, 2000, 40)
	test(2, 100, 10, 2000, 10)
}

func TestLeftJoin_nrows(t *testing.T) {
	test := func(jt joinType, n1, p1, n2, p2, nrows, pop int) {
		t.Helper()
		var lj LeftJoin
		lj.joinType = jt
		assert.T(t).Msg(jt, n1, "/", p1, n2, "/", p2, "nrows").
			This(lj.nrows(n1, p1, n2, p2)).Is(nrows)
		assert.T(t).Msg(jt, p1, p2, "pop").This(lj.pop(p1, p2)).Is(pop)
	}
	// a leftjoin outputs every source1 row at least once,
	// so neither estimate may fall below source1
	test(one_to_many, 1000, 1000, 10, 1000, 1000, 1000)
	test(one_to_many, 100, 100, 1800, 2000, 1800, 2000)
	test(one_to_many, 100, 100, 0, 2000, 100, 2000)
	test(one_to_many, 2, 100, 200, 2000, 40, 2000)
	test(one_to_many, 1000, 1000, 500, 500, 1000, 1000)
	test(one_to_many, 0, 100, 2000, 2000, 0, 2000)
	test(one_to_one, 100, 100, 10, 2000, 100, 100)
	test(many_to_one, 100, 100, 10, 2000, 100, 100)
	test(many_to_many, 100, 100, 0, 2000, 100, 100000)
}

func TestLeftJoin_nmatch(t *testing.T) {
	test := func(jt joinType, n1, p1, n2, p2, nmatch int) {
		t.Helper()
		var lj LeftJoin
		lj.joinType = jt
		assert.T(t).Msg(jt, n1, "/", p1, n2, "/", p2).
			This(lj.nmatch(n1, p1, n2, p2)).Is(nmatch)
	}
	// unmatched source1 rows must not inflate the source2 reads,
	// one_to_many can't read more than all of source2
	test(one_to_many, 1000, 1000, 10, 10, 10)
	test(one_to_many, 1000, 1000, 10, 1000, 10)
	test(one_to_many, 100, 100, 0, 2000, 0)
	test(one_to_many, 2, 100, 200, 2000, 40)
	test(many_to_many, 100, 100, 0, 2000, 0)
	test(many_to_many, 100, 100, 20, 20, 1000)
}

func TestLeftJoin_optimize_frac2(t *testing.T) {
	test := func(jt joinType, n1, n2 int, frac2 float32) {
		t.Helper()
		var lj LeftJoin
		lj.source1 = &QueryMock{ColumnsResult: []string{"a"},
			NrowsN: n1, NrowsP: n1, FastSingleResult: true}
		lj.source2 = &QueryMock{ColumnsResult: []string{"a", "b"},
			NrowsN: n2, NrowsP: n2, FastSingleResult: true}
		lj.by = []string{"a"}
		lj.joinType = jt
		lj.setNrows(lj.getNrows())
		_, _, ap := lj.optimize(ReadMode, NoneReq(1))
		assert.T(t).This(ap.(*joinApproach).req2.frac).Is(frac2)
	}
	test(one_to_many, 1000, 10, 1) // was 100 when based on the output rows
	test(one_to_many, 10, 1000, 1)
	test(many_to_many, 10, 10, 5)
}

func TestJoin_SelectFixedBug(t *testing.T) {
	// Without handleFixed this test should give:
	// 		ASSERT FAILED: msg:  selEnd no data
	db := heapDb()
	db.adm("create cus (c3, ck) key(c3, ck)")
	db.act("insert { c3: 4 } into cus")
	db.adm("create ivc (ck, ik) key(ik)")
	db.adm("create bln (bk, ik) key (ik,bk)")
	query := `
			((cus extend bk = c3)
		join by(ck,bk)
				(bln
			join by(ik)
				(ivc where ik is 4)))
		where ck is "" `
	joinRev = impossible
	defer func() { joinRev = 0 }()
	tran := sizeTran{db.NewReadTran(core.AllPerms)}
	q := ParseQuery(query, tran, nil)
	q, _, _ = Setup(nil, q, ReadMode, tran)
	// TODO: tempindex(bk) may not be needed once Where is migrated to v2
	// v2 Join can't see that ck is fixed by Where (v1 bestLookupIndex could)
	assert.This(Strategy2(q)).Like(`
			cus^(c3,ck)
			where ck is ""
			extend bk = c3
		join n:1 by(ck,bk)
				bln^(ik,bk)
				where ik is 4
			join n:1 by(ik)
				ivc^(ik)
				where*1 ik is 4 and ck is ""
			tempindex(bk)`)
	assert.This(queryAll2(q)).Is("")
}

func TestJoin_EmptyTempIndexBug(t *testing.T) {
	db := heapDb()
	db.adm("create ivc (ck, ik) key(ik)")
	// db.act("insert { c3: 4 } into cus")
	db.adm("create bln (bk, ik) key (ik,bk)")
	query := `
			(bln
		join by(ik)
			(ivc where ik is 4 and ck is ""))`
	joinRev = impossible
	defer func() { joinRev = 0 }()
	tran := sizeTran{db.NewReadTran(core.AllPerms)}
	q := ParseQuery(query, tran, nil)
	idx := []string{"ck", "ik"}
	q = setupIndex(q, ReadMode, tran, idx)
	// fmt.Println(Strategy(q))
	assert.T(t).Msg("empty TempIndex").
		That(!strings.Contains(Strategy(q), "TEMPINDEX()"))
	q.Select(Sels{{"ck", ""}, {"ik", ""}})
}

func TestJoin_LookupBug(t *testing.T) {
	db := heapDb()
	db.adm("create tmp1 (a) key(a)")
	db.act("insert { a: 1 } into tmp1")
	db.adm("create tmp2 (a,b) index(a) in tmp1 key(a,b)")
	db.act("insert { a: 1, b: 2 } into tmp2")
	query := `
			tmp1
		leftjoin by(a) // leftjoin to prevent reversal
			(tmp2
			where b is 2
			project a)`
	assert.This(queryAll(db.Database, query)).Is("a=1")
}
