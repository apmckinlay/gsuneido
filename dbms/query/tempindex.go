// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	"log"
	"slices"
	"strings"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19/index/iface"
	"github.com/apmckinlay/gsuneido/db19/index/ixkey"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/multi"
	"github.com/apmckinlay/gsuneido/util/sortlist"
	"github.com/apmckinlay/gsuneido/util/str"
	"github.com/apmckinlay/gsuneido/util/tsc"
)

// TempIndex is inserted by SetApproach as required.
// It builds a sortlist of either record pointers or Row.
// Keys are not constructed for the index or Lookup/Select
// so there are no size limits.
type TempIndex struct {
	Query1
	tran   QueryTran
	iter   rowIter
	st     *SuTran
	th     *Thread
	order  []string
	selOrg []string
	selEnd []string
	state  iface.State
}

var selMin []string
var selMax = []string{ixkey.Max}

const tempindexWarn = 200_000 // ???

func NewTempIndex(src Query, order []string, tran QueryTran) *TempIndex {
	order = src.Fixed().RemoveFrom(order)
	ti := TempIndex{order: order, tran: tran, selOrg: selMin, selEnd: selMax,
		source: src,
		header: src.Header().Dup(), // dup because sortlist is concurrent
		keys:   src.Keys(),
		fixed:  src.Fixed()}
	ti.setNrows(src.Nrows())
	ti.rowSiz.Set(src.rowSize())
	ti.fast1.Set(src.fastSingle())
	ti.indexes = [][]string{order}
	return &ti
}

func (ti *TempIndex) String() string {
	return "tempindex" + str.Join("(,)", ti.order)
}

func (ti *TempIndex) Transform() Query {
	panic(assert.ShouldNotReachHere())
}

// optimize is only used by fuzz_test.go
func (ti *TempIndex) optimize(mode Mode, req Require) (Cost, Cost, any) {
	panic(assert.ShouldNotReachHere())
}

// setApproach is only used by fuzz_test.go
func (ti *TempIndex) setApproach(req Require, _ any, tran QueryTran) {
	panic(assert.ShouldNotReachHere())
}

// execution --------------------------------------------------------

func (ti *TempIndex) SetTran(tran QueryTran) {
	ti.tran = tran
	ti.source.SetTran(tran)
}

func (ti *TempIndex) Rewind() {
	if ti.iter != nil {
		ti.iter.Rewind()
	}
	ti.state = iface.Rewound
}

func (ti *TempIndex) Select(sels Sels) {
	// similar to Where Select
	ti.nsels++
	ti.Rewind()
	if sels == nil { // clear select
		ti.selOrg, ti.selEnd = selMin, selMax
		return
	}
	satisfied, conflict := ti.source.Fixed().Match(sels)
	if conflict {
		ti.selOrg, ti.selEnd = selMax, selMin
		return
	}
	if satisfied {
		ti.selOrg, ti.selEnd = selMin, selMax
		return
	}
	ti.selOrg = ti.makeKey(sels, false)
	ti.selEnd = append(ti.selOrg, ixkey.Max)
}

func (ti *TempIndex) Lookup(th *Thread, sels Sels) Row {
	ti.nlooks++
	if ti.source.Fixed().Conflicts(sels) {
		return Row{}
	}
	ti.th = th
	defer func() { ti.th = nil }()
	if ti.iter == nil {
		ti.iter = ti.makeIndex()
	}
	key := ti.makeKey(sels, true)
	row := ti.iter.Seek(key)
	if row.Eof() || !ti.matches(row, key) {
		return Row{}
	}
	return row
}

func (ti *TempIndex) makeKey(sels Sels, full bool) []string {
	key := make([]string, 0, len(ti.order))
	for _, col := range ti.order {
		val, ok := sels.Get(col)
		if !ok {
			if full {
				panic("TempIndex makeKey not full")
			}
			break
		}
		key = append(key, val)
	}
	return key
}

func (ti *TempIndex) matches(row Row, key []string) bool {
	rr := NewRowRec(row, ti.header, ti.th, ti.st)
	for i, col := range ti.order {
		x := rr.GetRawVal(col)
		y := key[i]
		if x != y {
			return false
		}
	}
	return true
}

func (ti *TempIndex) Get(th *Thread, dir Dir) Row {
	if ti.timing {
		defer ti.addTime(tsc.Read())
	}
	ti.th = th
	defer func() { ti.th = nil }()
	if ti.conflict() || ti.state.Eof() {
		return Row{}
	}
	if ti.iter == nil {
		ti.iter = ti.makeIndex()
	}
	var row Row
	if ti.state.Rewound() {
		if dir == Next {
			row = ti.iter.Seek(ti.selOrg)
		} else { // Prev
			row = ti.iter.Seek(ti.selEnd)
			if row.Eof() {
				ti.iter.Rewind()
			}
			row = ti.iter.Get(dir)
		}
		ti.state = iface.Within
	} else {
		row = ti.iter.Get(dir)
	}
	if row.Eof() || !ti.selected(row) {
		ti.state = iface.Eof
		return Row{}
	}
	ti.ngets++
	return row
}

type rowIter interface {
	Get(Dir) Row
	Rewind()
	Seek(key []string) Row
}

func (ti *TempIndex) makeIndex() rowIter {
	ti.st = MakeSuTran(ti.tran)
	// need to copy header to avoid data race from concurrent sortlist
	ti.header = ti.source.Header().Dup()
	if len(ti.source.Header().Fields) == 1 {
		return ti.single()
	}
	return ti.multi()
}

func (ti *TempIndex) selected(row Row) bool {
	if ti.satisfied() {
		return true
	}
	rr := NewRowRec(row, ti.header, ti.th, ti.st)
	for i, sel := range ti.selOrg {
		col := ti.order[i]
		x := rr.GetRawVal(col)
		if x != sel {
			return false
		}
	}
	return true
}

func (ti *TempIndex) satisfied() bool {
	return len(ti.selOrg) == 1 && ti.selOrg[0] == ixkey.Min &&
		len(ti.selEnd) == 1 && ti.selEnd[0] == ixkey.Max
}

func (ti *TempIndex) conflict() bool {
	return len(ti.selOrg) == 1 && ti.selOrg[0] == ixkey.Max &&
		len(ti.selEnd) == 1 && ti.selEnd[0] == ixkey.Min
}

//-------------------------------------------------------------------
// single is for ti.source.Header().Fields len == 1.
// Since there is only one table,
// we can store just the record pointer in the sortlist.
// This is half the size of a Record or Row.
// The length is not needed because Row gets it from the record.

type singleIter struct {
	iter *sortlist.Iter[*byte]
}

func singleRow(p *byte) Row {
	return Row{Ptrs: multi.New(p)}
}

func (ti *TempIndex) single() rowIter {
	th2 := ti.th.NewChild() // sortlist runs in the background
	defer th2.Close()
	b := sortlist.NewSorting(
		func(p *byte) bool { return p == nil },
		func(x, y *byte) bool {
			return ti.less(th2, singleRow(x), singleRow(y))
		})
	defer b.Abort() // end the worker if source.Get panics (before th2.Close)
	nrows := 0
	warned := false
	for {
		row := ti.source.Get(ti.th, Next)
		if row.Eof() {
			break
		}
		b.Add(row.Ptrs.Get(0))
		nrows++
		if nrows > tempindexWarn && !warned {
			Warning("temp index large >", tempindexWarn)
			warned = true
		}
	}
	if nrows > 2*tempindexWarn {
		log.Println("temp index large =", nrows)
	}
	// NOTE: the closure captures ti not ti.th
	lt := func(p *byte, key []string) bool {
		return ti.less2(ti.th, singleRow(p), key)
	}
	return singleIter{b.Finish().Iter(lt)}
}

func (ti *TempIndex) less(th *Thread, xrow, yrow Row) bool {
	xrr := NewRowRec(xrow, ti.header, th, ti.st)
	yrr := NewRowRec(yrow, ti.header, th, ti.st)
	for _, col := range ti.order {
		x := xrr.GetRawVal(col)
		y := yrr.GetRawVal(col)
		if cmp := strings.Compare(x, y); cmp != 0 {
			return cmp < 0
		}
	}
	return false
}

// less2 is used for Seek
func (ti *TempIndex) less2(th *Thread, row Row, key []string) bool {
	n := max(len(ti.order), len(key))
	rr := NewRowRec(row, ti.header, th, ti.st)
	for i := range n {
		if i >= len(key) {
			return false
		}
		if i >= len(ti.order) {
			return true
		}
		x := rr.GetRawVal(ti.order[i])
		y := key[i]
		if cmp := strings.Compare(x, y); cmp != 0 {
			return cmp < 0
		}
	}
	return false
}

func (it singleIter) Seek(key []string) Row {
	it.iter.Seek(key)
	return it.get()
}

func (it singleIter) Rewind() {
	it.iter.Rewind()
}

func (it singleIter) Get(dir Dir) Row {
	if dir == Next {
		it.iter.Next()
	} else {
		it.iter.Prev()
	}
	return it.get()
}

func (it singleIter) get() Row {
	if it.iter.Eof() {
		return Row{}
	}
	return singleRow(it.iter.Cur())
}

//-------------------------------------------------------------------
// multi is when we have multiple records (ti.source.Header().Fields len > 1).
// So we store the Row's in the sortlist.

type multiIter struct {
	iter *sortlist.Iter[Row]
}

func (ti *TempIndex) multi() rowIter {
	th2 := ti.th.NewChild() // sortlist runs in the background
	defer th2.Close()
	b := sortlist.NewSorting(
		func(row Row) bool { return row.Eof() },
		func(xrow, yrow Row) bool {
			return ti.less(th2, xrow, yrow)
		})
	defer b.Abort() // end the worker if source.Get panics (before th2.Close)
	nrows := 0
	warned := false
	for {
		row := ti.source.Get(ti.th, Next)
		if row.Eof() {
			break
		}
		nrows++
		if nrows > tempindexWarn && !warned {
			Warning("temp index large >", tempindexWarn)
			warned = true
		}
		b.Add(row)
	}
	if nrows > 2*tempindexWarn {
		log.Println("temp index large =", nrows)
	}
	// NOTE: the closure captures ti not ti.th
	lt := func(row Row, key []string) bool {
		return ti.less2(ti.th, row, key)
	}
	return multiIter{b.Finish().Iter(lt)}
}

func (it multiIter) Seek(key []string) Row {
	it.iter.Seek(key)
	return it.get()
}

func (it multiIter) Rewind() {
	it.iter.Rewind()
}

func (it multiIter) Get(dir Dir) Row {
	if dir == Next {
		it.iter.Next()
	} else {
		it.iter.Prev()
	}
	return it.get()
}

func (it multiIter) get() Row {
	if it.iter.Eof() {
		return Row{}
	}
	return it.iter.Cur()
}

func (ti *TempIndex) knowExactNrows() bool {
	return ti.source.knowExactNrows()
}

func (ti *TempIndex) Simple(th *Thread) []Row {
	rows := ti.source.Simple(th)
	slices.SortFunc(rows, func(a, b Row) int {
		arr := NewRowRec(a, ti.header, th, ti.st)
		brr := NewRowRec(b, ti.header, th, ti.st)
		for _, col := range ti.order {
			x := arr.GetRawVal(col)
			y := brr.GetRawVal(col)
			if x < y {
				return -1
			}
			if x > y {
				return 1
			}
		}
		return 0
	})
	return rows
}
