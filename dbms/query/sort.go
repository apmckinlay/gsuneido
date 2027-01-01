// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	"slices"
	"strings"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/set"
	"github.com/apmckinlay/gsuneido/util/str"
	"github.com/apmckinlay/gsuneido/util/tsc"
)

type Sort struct {
	Query1
	order     []string
	reverse   bool
	optimized bool
}

func NewSort(src Query, reverse bool, order []string) *Sort {
	if !set.HasSubset(src.Columns(), order) {
		panic("sort: nonexistent columns: " +
			str.Join(", ", set.Difference(order, src.Columns())))
	}
	sort := Sort{reverse: reverse,
		source: src,
		order:  order,
		header: src.Header(),
		fixed:  src.Fixed()}
	sort.rowSiz.Set(src.rowSize())
	return &sort
}

func (sort *Sort) String() string {
	r := ""
	if sort.reverse {
		r = "reverse"
	}
	if sort.optimized {
		return r
	}
	return "sort " + str.Opt(r, " ") + str.Join(", ", sort.order)
}

func (sort *Sort) Order() []string {
	return sort.order
}

// Keys, Nrows, and fastSingle are set from source on first use
// instead of being set by NewSort (which is called while parsing)
// because they run Where.optInit, and Transform may discard that Where.

func (sort *Sort) Keys() [][]string {
	if sort.keys == nil {
		sort.keys = sort.source.Keys()
	}
	return sort.keys
}

func (sort *Sort) Nrows() (int, int) {
	if sort.nNrows.NotSet() {
		sort.setNrows(sort.source.Nrows())
	}
	return sort.nNrows.Get(), sort.pNrows.Get()
}

func (sort *Sort) fastSingle() bool {
	if sort.fast1.NotSet() {
		sort.fast1.Set(sort.source.fastSingle())
	}
	return sort.fast1.Get()
}

func (*Sort) Indexes() [][]string {
	panic(assert.ShouldNotReachHere())
}

func (sort *Sort) knowExactNrows() bool {
	return sort.source.knowExactNrows()
}

func (sort *Sort) Transform(th *Thread) Query {
	src := sort.source.Transform(th)
	if _, ok := src.(*Nothing); ok {
		return src
	}
	if src != sort.source {
		return NewSort(src, sort.reverse, sort.order)
	}
	return sort
}

func (sort *Sort) optimize(mode Mode, req Require) (Cost, Cost, any) {
	assert.That(req.use == ReqNone)
	srcReq := OrderReq(sort.order, req.frac)
	fixcost, varcost := Optimize(sort.source, mode, srcReq)
	return fixcost, varcost, nil
}

func (sort *Sort) setApproach(req Require, _ any, tran QueryTran) {
	srcReq := OrderReq(sort.order, req.frac)
	sort.source = SetApproach(sort.source, srcReq, tran)
	sort.header = sort.source.Header()
	sort.optimized = true
}

// execution --------------------------------------------------------

// Only implements reverse.
// The actual sorting is done with a TempIndex

func (sort *Sort) Get(th *Thread, dir Dir) Row {
	if sort.timing {
		defer sort.addTime(tsc.Read())
	}
	if sort.reverse {
		dir = dir.Reverse()
	}
	row := sort.source.Get(th, dir)
	if !row.Eof() {
		sort.ngets++
	}
	return row
}

func (sort *Sort) Select(sels Sels) {
	panic(assert.ShouldNotReachHere())
}

func (*Sort) Lookup(*Thread, Sels) Row {
	panic(assert.ShouldNotReachHere())
}

func (sort *Sort) Simple(th *Thread) []Row {
	rev := 1
	if sort.reverse {
		rev = -1
	}
	rows := sort.source.Simple(th)
	cmp := func(xrow, yrow Row) int {
		xrr := NewRowRec(xrow, sort.header, th, nil)
		yrr := NewRowRec(yrow, sort.header, th, nil)
		for _, col := range sort.order {
			x := xrr.GetRawVal(col)
			y := yrr.GetRawVal(col)
			if c := strings.Compare(x, y); c != 0 {
				return c * rev
			}
		}
		return 0
	}
	slices.SortFunc(rows, cmp)
	return rows
}
