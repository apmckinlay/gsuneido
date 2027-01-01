// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/set"
	"github.com/apmckinlay/gsuneido/util/tsc"
)

type Minus struct {
	Compatible1
	qt         QueryTran
	prevFixed1 Fixed
	prevFixed2 Fixed
}

type minusApproach struct {
	cols       []string
	req1, req2 Require
}

func NewMinus(src1, src2 Query, t QueryTran) *Minus {
	return newMinus(src1, src2, t, nil, nil)
}

func newMinus(src1, src2 Query, t QueryTran, prevFixed1, prevFixed2 Fixed) *Minus {
	m := Minus{qt: t, prevFixed1: prevFixed1, prevFixed2: prevFixed2,
		Compatible: *newCompatible(src1, src2)}
	m.header = src1.Header()
	m.fixed = src1.Fixed()
	m.rowSiz.Set(src1.rowSize())
	return &m
}

// Keys, Indexes, Nrows, and fastSingle are set on first use
// instead of being set by newMinus (which is called while parsing)
// because they run Where.optInit, and Transform may discard that Where.

func (m *Minus) Keys() [][]string {
	if m.keys == nil {
		m.keys = m.source1.Keys()
	}
	return m.keys
}

func (m *Minus) Indexes() [][]string {
	if m.indexes == nil {
		m.indexes = m.source1.Indexes()
	}
	return m.indexes
}

func (m *Minus) Nrows() (int, int) {
	if m.nNrows.NotSet() {
		m.setNrows(m.getNrows())
	}
	return m.nNrows.Get(), m.pNrows.Get()
}

func (m *Minus) fastSingle() bool {
	if m.fast1.NotSet() {
		m.fast1.Set(m.source1.fastSingle())
	}
	return m.fast1.Get()
}

func (m *Minus) String() string {
	return "minus"
}

func (m *Minus) getNrows() (int, int) {
	n1, p1 := m.source1.Nrows()
	n2, p2 := m.source2.Nrows()
	calc := func(n1, n2 int) int {
		min := max(0, n1-n2) // all common
		max := n1            // none common
		return (min + max) / 2
	}
	return calc(n1, n2), calc(p1, p2)
}

func (m *Minus) Transform(th *Thread) Query {
	src1 := m.source1.Transform(th)
	if m.disjoint != "" {
		return src1
	}
	if _, ok := src1.(*Nothing); ok {
		return NewNothing(m)
	}
	src2 := m.source2.Transform(th)
	if _, ok := src2.(*Nothing); ok {
		return src1
	}
	fix1, fix2 := src1.Fixed(), src2.Fixed()
	if !fix1.Equal(m.prevFixed1) || !fix2.Equal(m.prevFixed2) {
		src2 = compatCopyFixed(fix1, fix2, src2, m.qt)
		if src2 == nil {
			return src1
		}
		m.prevFixed1, m.prevFixed2 = fix1, fix2
	}
	if src1 != m.source1 || src2 != m.source2 {
		return newMinus(src1, src2, m.qt, m.prevFixed1, m.prevFixed2).Transform(th)
	}
	return m
}

func (m *Minus) optimize(mode Mode, req Require) (Cost, Cost, any) {
	assert.That(m.disjoint == "")
	fixcost1, varcost1 := Optimize(m.source1, mode, req)
	nrows1, _ := m.source1.Nrows()
	nseeks := req.SeekCount(nrows1)
	req2 := UniqueReq(m.source2.Columns(), nseeks)
	fc2, vc2 := Optimize(m.source2, mode, req2)
	if fc2+vc2 >= impossible {
		return impossible, impossible, nil
	}
	return fixcost1 + fc2, varcost1 + vc2,
		&minusApproach{cols: req2.cols, req1: req, req2: req2}
}

func (m *Minus) setApproach(req Require, approach any, tran QueryTran) {
	ap := approach.(*minusApproach)
	m.lookupCols = ap.cols
	m.source1 = SetApproach(m.source1, ap.req1, tran)
	m.source2 = SetApproach(m.source2, ap.req2, tran)
	m.header = m.source1.Header()
	m.src1Only = set.Difference(m.source1.Columns(), m.source2.Columns())
}

func (m *Minus) Get(th *Thread, dir Dir) Row {
	if m.timing {
		defer m.addTime(tsc.Read())
	}
	for {
		row := m.source1.Get(th, dir)
		if row.Eof() {
			return Row{}
		}
		if !m.source2Has(th, row) {
			m.ngets++
			return row
		}
	}
}

func (m *Minus) Lookup(th *Thread, sels Sels) Row {
	m.nlooks++
	row := m.source1.Lookup(th, sels)
	if row.Eof() || !m.source2Has(th, row) {
		return row
	}
	return Row{}
}

// COULD have a "merge" strategy (like Union)

func (m *Minus) Simple(th *Thread) []Row {
	rows1 := m.source1.Simple(th)
	rows2 := m.source2.Simple(th)
	dst := 0
outer:
	for _, row1 := range rows1 {
		for _, row2 := range rows2 {
			if m.equal(th, row1, row2) {
				continue outer
			}
		}
		rows1[dst] = row1
		dst++
	}
	return rows1[:dst]
}
