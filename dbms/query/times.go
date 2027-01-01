// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19/index/iface"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/set"
	"github.com/apmckinlay/gsuneido/util/slc"
	"github.com/apmckinlay/gsuneido/util/str"
	"github.com/apmckinlay/gsuneido/util/tsc"
)

type Times struct {
	joinLike
	row1  Row
	state iface.State
}

func NewTimes(src1, src2 Query) *Times {
	if !set.Disjoint(src1.Columns(), src2.Columns()) {
		panic("times: common columns not allowed: " + str.Join(", ",
			set.Intersect(src1.Columns(), src2.Columns())))
	}
	t := &Times{joinLike: newJoinLike(src1, src2)}
	t.fixed = t.getFixed()
	return t
}

// Keys, Indexes, Nrows, and fastSingle are set on first use
// instead of being set by NewTimes (which is called while parsing)
// because they run Where.optInit, and Transform may discard that Where.

func (t *Times) Keys() [][]string {
	if t.keys == nil {
		t.keys = t.getKeys()
	}
	return t.keys
}

func (t *Times) Indexes() [][]string {
	if t.indexes == nil {
		t.indexes = t.getIndexes()
	}
	return t.indexes
}

func (t *Times) Nrows() (int, int) {
	if t.nNrows.NotSet() {
		t.setNrows(t.getNrows())
	}
	return t.nNrows.Get(), t.pNrows.Get()
}

func (t *Times) fastSingle() bool {
	if t.fast1.NotSet() {
		t.fast1.Set(t.source1.fastSingle() && t.source2.fastSingle())
	}
	return t.fast1.Get()
}

func (t *Times) String() string {
	return "times"
}

func (t *Times) getKeys() [][]string {
	// no columns in common so no keys in common
	// so there won't be any duplicates in the result
	return t.keypairs()
}

func (t *Times) getIndexes() [][]string {
	idx1 := t.source1.Indexes()
	idx2 := t.source2.Indexes()
	if isEmptyKey(idx1) {
		return idx2
	} else if isEmptyKey(idx2) {
		return idx1
	}
	// no columns in common so no indexes in common
	return slc.With(idx1, idx2...)
}

func (t *Times) getFixed() Fixed {
	// no common columns so no overlap
	return slc.With(t.source1.Fixed(), t.source2.Fixed()...)
}

func (t *Times) Transform(th *Thread) Query {
	src1 := t.source1.Transform(th)
	if _, ok := src1.(*Nothing); ok {
		return NewNothing(t)
	}
	src2 := t.source2.Transform(th)
	if _, ok := src2.(*Nothing); ok {
		return NewNothing(t)
	}
	if src1 != t.source1 || src2 != t.source2 {
		return NewTimes(src1, src2)
	}
	return t
}

func (t *Times) optimize(mode Mode, req Require) (Cost, Cost, any) {
	opt := func(src1, src2 Query) (Cost, Cost) {
		req1, req2 := reqsForTimes(src1, src2, req)
		fixcost1, varcost1 := Optimize(src1, mode, req1)
		fixcost2, varcost2 := Optimize(src2, mode, req2)
		return fixcost1 + fixcost2, varcost1 + varcost2
	}
	fixFwd, varFwd := opt(t.source1, t.source2)
	// Unique lookups use the same source requirements in either direction.
	if req.use == ReqUnique {
		return fixFwd, varFwd, false
	}
	fixRev, varRev := opt(t.source2, t.source1)
	fixRev += outOfOrder
	if fixFwd+varFwd < fixRev+varRev {
		return fixFwd, varFwd, false
	}
	return fixRev, varRev, true
}

func (t *Times) setApproach(req Require, approach any, tran QueryTran) {
	if approach.(bool) {
		t.Keys() // set before swapping so the order doesn't depend on strategy
		t.source1, t.source2 = t.source2, t.source1
	}
	req1, req2 := reqsForTimes(t.source1, t.source2, req)
	t.source1 = SetApproach(t.source1, req1, tran)
	t.source2 = SetApproach(t.source2, req2, tran)
	t.header = t.getHeader()
}

func reqsForTimes(src1, src2 Query, req Require) (Require, Require) {
	if req.use == ReqUnique {
		return UniqueReq(set.Intersect(req.cols, src1.Columns()), req.nseeks),
			UniqueReq(set.Intersect(req.cols, src2.Columns()), req.nseeks)
	}
	nrows1, _ := src1.Nrows()
	nrows2, _ := src2.Nrows()
	req1 := req
	// frac2 may be > 1 since we read source2 nrows1 times
	req2 := NoneReq(req.frac * float32(nrows1))
	if nrows1 == 0 || nrows2 == 0 {
		// Get probes both sources once before detecting an empty product.
		req1.frac = float32(1) / float32(max(1, nrows1))
		req2.frac = float32(1) / float32(max(1, nrows2))
	}
	return req1, req2
}

func (t *Times) getNrows() (int, int) {
	n1, p1 := t.source1.Nrows()
	n2, p2 := t.source2.Nrows()
	return n1 * n2, p1 * p2
}

// execution --------------------------------------------------------

func (t *Times) Rewind() {
	t.state = iface.Rewound
	t.source1.Rewind()
	t.source2.Rewind()
}

func (t *Times) Get(th *Thread, dir Dir) Row {
	if t.timing {
		defer t.addTime(tsc.Read())
	}
	if t.state.Eof() {
		return Row{}
	}
	row2 := t.source2.Get(th, dir)
	if t.state.Rewound() {
		t.state = iface.Within
		t.row1 = t.source1.Get(th, dir)
		if t.row1.Eof() || row2.Eof() {
			t.state = iface.Eof
			return Row{}
		}
	}
	if !row2.Eof() && t.row1.Eof() {
		t.row1 = t.source1.Get(th, dir)
		if t.row1.Eof() {
			t.state = iface.Eof
			return Row{}
		}
	}
	if row2.Eof() {
		t.row1 = t.source1.Get(th, dir)
		if t.row1.Eof() {
			t.state = iface.Eof
			return Row{}
		}
		t.source2.Rewind()
		row2 = t.source2.Get(th, dir)
		if row2.Eof() {
			t.state = iface.Eof
			return Row{}
		}
	}
	t.ngets++
	return JoinRows(t.row1, row2)
}

func (t *Times) Select(sels Sels) {
	t.nsels++
	t.Rewind()
	sel1, sel2 := t.splitSelect(sels)
	t.source1.Select(sel1)
	t.source2.Select(sel2)
}

func (t *Times) Lookup(th *Thread, sels Sels) Row {
	t.nlooks++
	sel1, sel2 := t.splitSelect(sels)
	row1 := t.source1.Lookup(th, sel1)
	if row1.Eof() {
		return Row{}
	}
	row2 := t.source2.Lookup(th, sel2)
	if row2.Eof() {
		return Row{}
	}
	return JoinRows(row1, row2)
}

func (t *Times) Simple(th *Thread) []Row {
	rows1 := t.source1.Simple(th)
	rows2 := t.source2.Simple(th)
	assert.That(len(rows1)*len(rows2) < maxSimple)
	rows := make([]Row, 0, len(rows1)*len(rows2))
	for _, row1 := range rows1 {
		for _, row2 := range rows2 {
			rows = append(rows, JoinRows(row1, row2))
		}
	}
	return rows
}
