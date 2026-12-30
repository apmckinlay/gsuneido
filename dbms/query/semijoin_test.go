// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	"fmt"
	"testing"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
)

// TestSemiJoin_reverseCost checks that reverse is chosen
// when source2 selects a small part of its table
func TestSemiJoin_reverseCost(t *testing.T) {
	db := syncHeapDb() // deterministic costs
	defer db.Close()
	db.adm("create partners (partner, status) key(partner)")
	db.adm("create orders (order, partner, status) key(order) index(partner)")
	const npartners = 1500
	const norders = 9000 // writeMax is 10000 per transaction
	ut := db.NewUpdateTran(AllPerms)
	for i := range npartners {
		var rb RecordBuilder
		rb.Add(IntVal(i))
		rb.Add(IntVal(i % 3))
		ut.Output(nil, "partners", rb.Build())
	}
	db.CommitMerge(ut)
	ut = db.NewUpdateTran(AllPerms)
	for i := range norders {
		var rb RecordBuilder
		rb.Add(IntVal(i))
		rb.Add(IntVal(i * 7 % npartners))
		rb.Add(IntVal(i % 4))
		ut.Output(nil, "orders", rb.Build())
	}
	db.CommitMerge(ut)
	tran := db.NewReadTran(AllPerms)
	defer tran.Complete()

	test := func(orders string, limit int, reverse bool) {
		t.Helper()
		query := fmt.Sprintf("(%s) semijoin by(partner) "+
			"(partners where partner < %d)", orders, limit)
		q, _, _ := Setup(nil, ParseQuery(query, tran, nil), ReadMode, tran)
		assert.T(t).Msg(query).This(q.(*SemiJoin).reverse).Is(reverse)
	}
	const filtered = "orders where status isnt 2"
	test("orders", npartners/10, true)
	test(filtered, npartners/10, true)
	test(filtered, npartners, false)

	// Both tables have status but it is not in by, so the order of source2
	// says nothing about the order of the result.
	const semi = "orders semijoin by(partner) (partners where partner < 150)"
	ordered := func(sort string) {
		t.Helper()
		q, _, _ := Setup(nil, ParseQuery(semi+" sort "+sort, tran, nil), ReadMode, tran)
		th := &Thread{}
		n, prev := 0, -1
		for row := q.Get(th, Next); !row.Eof(); row = q.Get(th, Next) {
			val := ToInt(row.GetVal(q.Header(), sort, th, nil))
			assert.T(t).Msg("sort", sort).That(prev <= val)
			prev = val
			n++
		}
		assert.T(t).This(n).Is(norders / 10)
	}
	ordered("status")
	ordered("partner")

	// reverse is only valid for requirements on by columns
	sj := ParseQuery(semi, tran, nil).Transform(nil).(*SemiJoin)
	possible := func(req Require, expected bool) {
		t.Helper()
		fixcost, varcost, _ := sj.optReverse(ReadMode, req)
		assert.T(t).Msg(req).This(fixcost+varcost < impossible).Is(expected)
	}
	partner, status := []string{"partner"}, []string{"status"}
	both := []string{"partner", "status"}
	possible(NoneReq(1), true)
	possible(OrderReq(partner, 1), true)
	possible(GroupReq(partner, .1, 10), true)
	possible(OrderReq(status, 1), false)
	possible(OrderReq(both, 1), false)
	possible(GroupReq(status, .1, 10), false)
	possible(GroupReq(both, .1, 10), false)
}
