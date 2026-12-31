// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	"encoding/binary"
	"log"
	"slices"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19/index/iface"
	"github.com/apmckinlay/gsuneido/db19/index/ixkey"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/multi"
	"github.com/apmckinlay/gsuneido/util/slc"
	"github.com/apmckinlay/gsuneido/util/sortlist"
	"github.com/apmckinlay/gsuneido/util/str"
	"github.com/apmckinlay/gsuneido/util/tsc"
)

// TempIndex is inserted by SetApproach as required.
// It builds a sortlist of record pointers (single), multiRow, or ruleRow.
// Keys are not constructed for the index or Lookup/Select
// so there are no size limits.
type TempIndex struct {
	Query1
	tran    QueryTran
	iter    rowIter
	st      *SuTran
	th      *Thread
	order   []string
	orderAt []FieldAt // the locations of order, set by makeIndex
	selOrg  []string
	selEnd  []string
	state   iface.State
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

func (ti *TempIndex) Transform(th *Thread) Query {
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

// matches returns whether the first order columns of row are equal to key.
// row must be the current row of ti.iter.
func (ti *TempIndex) matches(row Row, key []string) bool {
	if it, ok := ti.iter.(ruleIter); ok {
		return it.matches(key)
	}
	for i, val := range key {
		if ti.orderVal(nil, row, i, nil) != val {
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
	ti.orderAt = ti.header.FieldsAt(ti.order)
	row := ti.source.Get(ti.th, Next)
	vals, rules := ti.ruleVals(ti.header, row)
	// multi can't check for rules if there are too many records for nilRecs
	tooMany := len(ti.header.Fields) > maxNilRecs && len(ti.order) > 0
	if !rules && !tooMany {
		if len(ti.header.Fields) == 1 {
			return ti.single(row)
		}
		if iter := ti.multi(row); iter != nil {
			return iter
		}
		// a later row required a rule, so start over
		ti.source.Rewind()
		row = ti.source.Get(ti.th, Next)
		vals, _ = ti.ruleVals(ti.header, row)
	}
	return ti.ruled(row, vals)
}

// warnLarge is called for each row by single, multi, and ruled.
// The loops are not shared because an extra call per row was measurably slower.
func warnLarge(nrows int) {
	if nrows == tempindexWarn+1 {
		Warning("temp index large >", tempindexWarn)
	}
}

func logLarge(nrows int) {
	if nrows > 2*tempindexWarn {
		log.Println("temp index large =", nrows)
	}
}

func (ti *TempIndex) selected(row Row) bool {
	return ti.satisfied() || ti.matches(row, ti.selOrg)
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

func (ti *TempIndex) single(row Row) rowIter {
	b := sortlist.NewSorting(
		func(p *byte) bool { return p == nil },
		func(x, y *byte) bool {
			return ti.less(singleRow(x), singleRow(y))
		})
	defer b.Abort() // end the worker if source.Get panics
	nrows := 0
	for ; !row.Eof(); row = ti.source.Get(ti.th, Next) {
		b.Add(row.Ptrs.Get(0))
		nrows++
		warnLarge(nrows)
	}
	logLarge(nrows)
	lt := func(p *byte, key []string) bool {
		return ti.less2(singleRow(p), key)
	}
	return singleIter{b.Finish().Iter(lt)}
}

// less is used for building.
// It calls GetRawAt directly because that is faster than going through orderVal.
// It does not handle rules, see ruled.
func (ti *TempIndex) less(xrow, yrow Row) bool {
	for i, at := range ti.orderAt {
		x, xok := xrow.GetRawAt(at)
		y, yok := yrow.GetRawAt(at)
		if !xok || !yok {
			x = ti.orderVal(nil, xrow, i, nil)
			y = ti.orderVal(nil, yrow, i, nil)
		}
		if x != y {
			return x < y
		}
	}
	return false
}

// less2 is used for Seek. Like less, it does not handle rules.
func (ti *TempIndex) less2(row Row, key []string) bool {
	for i, y := range key {
		if i >= len(ti.order) {
			return true
		}
		if x := ti.orderVal(nil, row, i, nil); x != y {
			return x < y
		}
	}
	return false
}

// orderVal returns the raw value of the i'th order column.
// Stored fields use the location from makeIndex.
// rec is shared by the columns of a row so that if several of them are rules,
// any rules they have in common are only evaluated once.
// If th is nil then rules are not evaluated, and rec is not used.
func (ti *TempIndex) orderVal(th *Thread, row Row, i int, rec **SuRecord) string {
	if x, ok := row.GetRawAt(ti.orderAt[i]); ok {
		return x
	}
	return row.GetRawValRec(ti.header, ti.order[i], th, ti.st, rec)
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
// All the rows have the same number of records so we don't store the length.
// Instead, we store the key head, the start of the first order column.
// This makes most comparisons (building and Seek) just an integer compare,
// without accessing the records, which are often not in the cpu cache.

// multiRow is what multi stores in the sortlist. It is the same size as Row.
type multiRow struct {
	head uint64
	recs multi.Unsized[byte]
}

type multiIter struct {
	iter     *sortlist.Iter[multiRow]
	recSizer multi.Sizer[byte]
}

// keyHead returns the first 8 bytes of s, zero padded, as a big endian integer.
// If keyHead(x) < keyHead(y) then x < y.
// If they are equal, then the complete strings must be compared.
func keyHead(s string) uint64 {
	var buf [8]byte
	copy(buf[:], s)
	return binary.BigEndian.Uint64(buf[:])
}

// multi returns nil if it finds a row that requires evaluating a rule.
// The first row did not (see makeIndex) but with union or leftjoin
// a column can be stored in some rows and a rule in others.
func (ti *TempIndex) multi(row Row) rowIter {
	recSizer := multi.NewSizer[byte](len(ti.header.Fields))
	toRow := func(x multiRow) Row {
		return Row{Ptrs: recSizer.Sized(x.recs)}
	}
	b := sortlist.NewSorting(
		func(x multiRow) bool { return x.recs == multi.Unsized[byte]{} },
		func(x, y multiRow) bool {
			if x.head != y.head {
				return x.head < y.head
			}
			return ti.less(toRow(x), toRow(y))
		})
	defer b.Abort() // end the worker if source.Get panics
	if len(ti.order) > 0 {
		b.BeforeSort = func(block []multiRow) {
			for i := range block {
				block[i].head = keyHead(ti.orderVal(nil, toRow(block[i]), 0, nil))
			}
		}
	}
	nrows := 0
	prev := nilRecs(row)
	checked := []uint64{prev}
	for ; !row.Eof(); row = ti.source.Get(ti.th, Next) {
		// rows with the same nil records are from the same sources
		// so only one of them needs to be checked for rules
		if nils := nilRecs(row); nils != prev {
			prev = nils
			if !slices.Contains(checked, nils) {
				// Dup because the worker may be using ti.header
				// and Header has a cache that is not thread safe
				if _, rules := ti.ruleVals(ti.header.Dup(), row); rules {
					return nil
				}
				checked = append(checked, nils)
			}
		}
		b.Add(multiRow{recs: recSizer.Unsize(row.Ptrs)}) // head is set by BeforeSort
		nrows++
		warnLarge(nrows)
	}
	logLarge(nrows)
	lt := func(x multiRow, key []string) bool {
		if len(ti.order) > 0 && len(key) > 0 {
			if kh := keyHead(key[0]); x.head != kh {
				return x.head < kh
			}
		}
		return ti.less2(toRow(x), key)
	}
	return multiIter{iter: b.Finish().Iter(lt), recSizer: recSizer}
}

// maxNilRecs is the maximum number of records per row that nilRecs can handle
const maxNilRecs = 64

// nilRecs returns a bit set of which records in a row are nil.
// Union and leftjoin use nil records for the source a row did not come from.
// It ignores records past maxNilRecs, see makeIndex.
func nilRecs(row Row) uint64 {
	nils := uint64(0)
	for i := range row.Len() {
		if row.Ptrs.Get(i) == nil {
			nils |= 1 << i
		}
	}
	return nils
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
	return Row{Ptrs: it.recSizer.Sized(it.iter.Cur().recs)}
}

//-------------------------------------------------------------------
// ruled is when the order includes rules, for one or more records.
// Rules can be slow (e.g. do queries) so we evaluate them once per row
// and keep the values, instead of evaluating them for every comparison.
//
// They are evaluated by the caller's thread, as the rows are read,
// not by the sortlist worker, because rules can depend on the thread
// e.g. dynamic variables or Database.SessionId.
// Also, rules can do queries, and a transaction is not thread safe.

// ruleRow is what ruled stores in the sortlist.
type ruleRow struct {
	head uint64 // the keyHead of the first value
	recs multi.Unsized[byte]
	// vals is the packed values of all the order columns.
	// It is Unsized to keep ruleRow small.
	vals slc.Unsized[string]
}

type ruleIter struct {
	iter     *sortlist.Iter[ruleRow]
	recSizer multi.Sizer[byte]
	valSizer slc.Sizer[string]
}

// ruleVals returns the values of the order columns
// and whether getting them required evaluating a rule.
// This is checked with an actual row, rather than just the header,
// to handle PackForward.
// It only uses the hdr it is passed, not ti.header, see multi.
func (ti *TempIndex) ruleVals(hdr *Header, row Row) ([]string, bool) {
	if row.Eof() {
		return nil, false
	}
	var rec *SuRecord
	vals := make([]string, len(ti.order))
	for i, col := range ti.order {
		vals[i] = row.GetRawValRec(hdr, col, ti.th, ti.st, &rec)
	}
	return vals, rec != nil
}

// ruled is passed the first row and its order values (from ruleVals)
// so that its rules are not evaluated again.
func (ti *TempIndex) ruled(row Row, vals []string) rowIter {
	recSizer := multi.NewSizer[byte](len(ti.header.Fields))
	nvals := len(ti.order)
	valSizer := slc.NewSizer[string](nvals)
	b := sortlist.NewSorting(
		func(x ruleRow) bool { return x.recs == multi.Unsized[byte]{} },
		func(x, y ruleRow) bool {
			if x.head != y.head {
				return x.head < y.head
			}
			return slices.Compare(x.values(valSizer), y.values(valSizer)) < 0
		})
	defer b.Abort() // end the worker if source.Get or a rule panics
	b.BeforeSort = func(block []ruleRow) {
		for i := range block {
			block[i].head = keyHead(block[i].values(valSizer)[0])
		}
	}
	const maxChunk = 256 // rows
	var space []string   // for vals, to reduce the number of allocations
	nrows := 0
	for ; !row.Eof(); row = ti.source.Get(ti.th, Next) {
		if nrows > 0 { // not the first row
			if len(space) == 0 {
				space = make([]string, nvals*min(nrows, maxChunk))
			}
			vals, space = space[:nvals:nvals], space[nvals:]
			var rec *SuRecord
			for i := range vals {
				vals[i] = ti.orderVal(ti.th, row, i, &rec)
			}
		}
		// head is set by BeforeSort
		b.Add(ruleRow{recs: recSizer.Unsize(row.Ptrs), vals: valSizer.Unsize(vals)})
		nrows++
		warnLarge(nrows)
	}
	logLarge(nrows)
	lt := func(x ruleRow, key []string) bool {
		return slices.Compare(x.values(valSizer), key) < 0
	}
	return ruleIter{iter: b.Finish().Iter(lt), recSizer: recSizer, valSizer: valSizer}
}

func (x ruleRow) row(recSizer multi.Sizer[byte]) Row {
	return Row{Ptrs: recSizer.Sized(x.recs)}
}

func (x ruleRow) values(valSizer slc.Sizer[string]) []string {
	return valSizer.Sized(x.vals)
}

// matches returns whether the first values of the current row are equal to key
func (it ruleIter) matches(key []string) bool {
	return slices.Equal(it.iter.Cur().values(it.valSizer)[:len(key)], key)
}

func (it ruleIter) Seek(key []string) Row {
	it.iter.Seek(key)
	return it.get()
}

func (it ruleIter) Rewind() {
	it.iter.Rewind()
}

func (it ruleIter) Get(dir Dir) Row {
	if dir == Next {
		it.iter.Next()
	} else {
		it.iter.Prev()
	}
	return it.get()
}

func (it ruleIter) get() Row {
	if it.iter.Eof() {
		return Row{}
	}
	return it.iter.Cur().row(it.recSizer)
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
