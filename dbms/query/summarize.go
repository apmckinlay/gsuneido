// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	"fmt"
	"log"
	"slices"
	"sort"
	"strings"
	"sync/atomic"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19/index/iface"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/dbg"
	"github.com/apmckinlay/gsuneido/util/set"
	"github.com/apmckinlay/gsuneido/util/shmap"
	"github.com/apmckinlay/gsuneido/util/slc"
	"github.com/apmckinlay/gsuneido/util/str"
	"github.com/apmckinlay/gsuneido/util/tsc"
)

// NOTE: Summarize should return 0 rows if the source has 0 rows.

type Summarize struct {
	Query1
	get func(th *Thread, su *Summarize, dir Dir) Row
	st  *SuTran
	by  []string
	// cols, ops, and ons are parallel
	cols []string
	ops  []string
	ons  []string
	sels Sels
	summarizeApproach
	wholeRow bool
	state    iface.State
	unique   bool
	hint     sumHint
	th       *Thread
}

type summarizeApproach struct {
	index []string
	strat sumStrategy
	req   Require
}

type sumStrategy int

type sumHint string

// sortForTest controls whether to sort for deterministic results in tests.
// Set to true in test files.
var sortForTest bool

const (
	sumSmall sumHint = "small"
	sumLarge sumHint = "large"
)

const (
	// sumSeq reads in order of 'by', and groups consecutive, like projSeq
	sumSeq sumStrategy = iota + 1
	// sumMap uses a map to accumulate results. It is not incremental -
	// it must process all the source before producing any results.
	sumMap
	// sumIdx uses an index to get an overall min or max
	sumIdx
	// sumTbl optimizes <table> summarize count
	sumTbl
)

var (
	sumSeqCount      atomic.Int64
	sumMapCount      atomic.Int64
	sumIdxCount      atomic.Int64
	sumTblCount      atomic.Int64
	sumUniqueCount   atomic.Int64
	sumWholeRowCount atomic.Int64
)

var _ = AddInfo("query.summarize.seq", &sumSeqCount)
var _ = AddInfo("query.summarize.map", &sumMapCount)
var _ = AddInfo("query.summarize.idx", &sumIdxCount)
var _ = AddInfo("query.summarize.tbl", &sumTblCount)
var _ = AddInfo("query.summarize.unique", &sumUniqueCount)
var _ = AddInfo("query.summarize.wholerow", &sumWholeRowCount)

func NewSummarize(src Query, hint sumHint, by, cols, ops, ons []string) *Summarize {
	if !set.HasSubset(src.Columns(), by) {
		panic("summarize: nonexistent columns: " +
			str.Join(", ", set.Difference(by, src.Columns())))
	}
	su := &Summarize{hint: hint, by: by, cols: cols, ops: ops, ons: ons}
	// if single min or max, and on is a key, then we can give the whole row
	// Keys can't be deferred (like Extend) because wholeRow affects the columns
	su.wholeRow = su.minmax1() &&
		(slc.ContainsFn(src.Keys(), ons, set.Equal[string]) || isEmptyKey(src.Keys()))
	return su.init(src)
}

// withSource returns a new Summarize with a transformed source.
// It keeps wholeRow because that determines the output columns,
// and transforming the source can change its keys.
func (su *Summarize) withSource(src Query) *Summarize {
	su2 := &Summarize{hint: su.hint, by: su.by,
		cols: su.cols, ops: su.ops, ons: su.ons, wholeRow: su.wholeRow}
	return su2.init(src)
}

func (su *Summarize) init(src Query) *Summarize {
	su.source = src
	su.checkOnColumns()
	su.unique = hasKey(su.by, src.Keys(), src.Fixed())
	su.checkSummarize()
	sort.Stable(su)
	su.header = su.getHeader()
	su.keys = projectKeys(src.Keys(), su.by)
	su.indexes = projectIndexes(src.Indexes(), su.by)
	su.fixed = projectFixed(src.Fixed(), su.by)
	su.setNrows(su.getNrows())
	su.rowSiz.Set(su.source.rowSize() + len(su.cols)*8) // ???
	su.fast1.Set(src.fastSingle())
	return su
}

func (su *Summarize) checkOnColumns() {
	var missing []string
	for _, on := range su.ons {
		if on != "" && !slices.Contains(su.source.Columns(), on) {
			missing = append(missing, on)
		}
	}
	if len(missing) > 0 {
		panic("summarize: nonexistent columns: " + str.Join(", ", missing))
	}
}

func (su *Summarize) minmax1() bool {
	return len(su.by) == 0 &&
		len(su.ops) == 1 && (su.ops[0] == "min" || su.ops[0] == "max")
}

func (su *Summarize) checkSummarize() {
	checkLower(su.by)
	checkLower(su.ons)
	for i, col := range su.by {
		if slices.Contains(su.by[:i], col) {
			panic("summarize: duplicate by column: " + col)
		}
	}
	seen := make(map[string]struct{}, len(su.cols))
	for i := range len(su.cols) {
		if su.cols[i] == "" {
			su.cols[i] = defaultColName(su.ops[i], su.ons[i])
		}
		if _, dup := seen[su.cols[i]]; dup {
			panic("summarize: duplicate output column: " + su.cols[i])
		}
		seen[su.cols[i]] = struct{}{}
	}
	if conflict := set.Intersect(su.by, su.cols); len(conflict) > 0 {
		panic("summarize: output columns conflict with by: " +
			str.Join(", ", conflict))
	}
	// whole row output carries the source columns, so a computed column with
	// the same name would be shadowed by a source column
	if su.wholeRow && !set.Disjoint(su.cols, su.source.Columns()) {
		panic("summarize: output columns conflict with source columns: " +
			str.Join(", ", set.Intersect(su.cols, su.source.Columns())))
	}
}

func checkLower(cols []string) {
	for _, c := range cols {
		if strings.HasSuffix(c, "_lower!") {
			panic("can't summarize _lower! fields")
		}
	}
}

func defaultColName(op, on string) string {
	if op == "count" {
		return "count"
	}
	return op + "_" + on
}

// Len / Less / Swap implement sort.Interface
func (su *Summarize) Len() int {
	return len(su.cols)
}
func (su *Summarize) Less(i, j int) bool {
	return su.ons[i] < su.ons[j]
}
func (su *Summarize) Swap(i, j int) {
	su.ons[i], su.ons[j] = su.ons[j], su.ons[i]
	su.cols[i], su.cols[j] = su.cols[j], su.cols[i]
	su.ops[i], su.ops[j] = su.ops[j], su.ops[i]
}

func (su *Summarize) SetTran(t QueryTran) {
	su.st = MakeSuTran(t)
	su.source.SetTran(t)
}

func (su *Summarize) String() string {
	s := "summarize"
	switch su.strat {
	case 0:
		s += str.Opt("/*", string(su.hint), "*/")
	case sumSeq:
		s += "-seq"
	case sumMap:
		s += "-map"
	case sumIdx:
		s += "-idx"
	case sumTbl:
		s += "-tbl"
	default:
		assert.ShouldNotReachHere()
	}
	if su.strat != 0 && su.wholeRow {
		s += "*"
	}
	return s + su.string2()
}

func (su *Summarize) string2() string {
	var sb strings.Builder
	if len(su.by) > 0 {
		sb.WriteString(" ")
		sb.WriteString(str.Join(", ", su.by))
		if len(su.cols) > 0 { // none if a project removed them
			sb.WriteString(",")
		}
	}
	sep := " "
	for i := range su.cols {
		sb.WriteString(sep)
		sep = ", "
		if su.cols[i] != defaultColName(su.ops[i], su.ons[i]) {
			sb.WriteString(su.cols[i])
			sb.WriteString(" = ")
		}
		sb.WriteString(su.ops[i])
		if su.ops[i] != "count" {
			sb.WriteString(" ")
			sb.WriteString(su.ons[i])
		}
	}
	return sb.String()
}

func (su *Summarize) getNrows() (int, int) {
	nr, pop := su.source.Nrows()
	if len(su.by) == 0 {
		nr = 1
	} else if !su.unique {
		nr /= sumGrpDiv
	}
	return nr, pop
}

func (su *Summarize) Updateable() string {
	return ""
}

func (*Summarize) Output(*Thread, Record) {
	panic("can't output to this query")
}

func (su *Summarize) Transform(th *Thread) Query {
	src := su.source.Transform(th)
	if _, ok := src.(*Nothing); ok {
		return NewNothing(su)
	}
	if p, ok := src.(*Project); ok && p.unique && !su.wholeRow {
		// remove project-copy
		// (not for wholeRow, its output includes all the source columns)
		return su.withSource(p.source)
	}
	if src != su.source {
		return su.withSource(src)
	}
	return su
}

func (su *Summarize) optimize(mode Mode, req Require) (Cost, Cost, any) {
	if su.source.knowExactNrows() &&
		len(su.by) == 0 && len(su.ops) == 1 && su.ops[0] == "count" {
		fixcost, varcost := Optimize(su.source, mode, NoneReq(0))
		if fixcost+varcost >= impossible {
			return impossible, impossible, nil
		}
		return 0, 1, &summarizeApproach{strat: sumTbl, req: NoneReq(0)}
	}
	seqFix, seqVar, seqApp := su.optSeq(mode, req)
	idxFix, idxVar, idxApp := su.optIdx(mode)
	mapFix, mapVar, mapApp := su.optMap(mode, req)
	return min3(
		seqFix, seqVar, seqApp,
		idxFix, idxVar, idxApp,
		mapFix, mapVar, mapApp)
}

func (su *Summarize) optSeq(mode Mode, req Require) (Cost, Cost, any) {
	if len(su.by) == 0 {
		fixcost, varcost := Optimize(su.source, mode, NoneReq(1))
		return fixcost, varcost, &summarizeApproach{strat: sumSeq, req: NoneReq(1)}
	}
	// Computed output columns (su.cols) don't exist in the source and
	// can't constrain a source seek. For ReqUnique they're residual — a
	// group is identified by its by columns, the computed columns are
	// derived from it and verified by filter at runtime (like Extend).
	// Drop them so the source sees only columns it actually has.
	if req.use == ReqUnique {
		req.cols = set.Difference(req.cols, su.cols)
		if len(req.cols) == 0 {
			// The by columns are all fixed so there is at most one group.
			// There is nothing to seek on so each Lookup reads the source
			// (frac may be > 1) and filters on the computed columns.
			dbg.Assert(func() bool { return su.source.Fixed().All(su.by) })
			srcReq := NoneReq(float32(max(1, req.nseeks)))
			fixcost, varcost := Optimize(su.source, mode, srcReq)
			return fixcost, varcost, &summarizeApproach{strat: sumSeq, req: srcReq}
		}
	}
	if su.unique {
		if req.use != ReqUnique && !set.Disjoint(req.cols, su.cols) {
			// an output column can have the same name as a source column
			// (e.g. cost = max cost) so the source order doesn't apply
			return impossible, impossible, nil
		}
		// by is a key of the source: pass req through unchanged (like
		// Project's projCopy). When req.use == ReqUnique, req.cols (already
		// stripped of su.cols above) is a valid Summarize key and therefore
		// also indexCovered by a source key, so Lookup can delegate directly
		// to source.Lookup using those same cols.
		fixcost, varcost := Optimize(su.source, mode, req)
		// Setting index=by lets Select() push sels on by-columns down to
		// the source seek; sels on computed columns are filtered at runtime.
		return fixcost, varcost, &summarizeApproach{strat: sumSeq, index: su.by, req: req}
	}
	fixed := su.source.Fixed()
	nColsUnfixed := countUnfixed(su.by, fixed)
	nrows, _ := su.Nrows()
	srcReq := GroupReq(su.by, req.SelectFrac(nrows), req.nseeks)
	if nColsUnfixed == 0 {
		srcReq = NoneReq(1)
	}
	switch req.use {
	case ReqNone:
		fixcost, varcost := Optimize(su.source, mode, srcReq)
		return fixcost, varcost, &summarizeApproach{strat: sumSeq, req: srcReq}
	case ReqOrder:
		if grouped(req.cols, su.by, nColsUnfixed, fixed) {
			fixcost, varcost := Optimize(su.source, mode, req)
			return fixcost, varcost, &summarizeApproach{strat: sumSeq, req: req}
		}
	case ReqUnique:
		// by must be a key: its columns must be covered by req.cols or fixed
		// (fixed columns of su.by need not appear in req.cols)
		dbg.Assert(func() bool { return indexCovered(su.by, req.cols, su.Fixed()) })
		// use GroupReq because Lookup is implemented by Select + Get
		srcReq := GroupReq(su.by, req.SelectFrac(nrows), req.nseeks)
		fixcost, varcost := Optimize(su.source, mode, srcReq)
		return fixcost, varcost, &summarizeApproach{strat: sumSeq, req: srcReq}
	case ReqGroup:
		if set.Equal(req.cols, su.by) {
			fixcost, varcost := Optimize(su.source, mode, srcReq)
			return fixcost, varcost, &summarizeApproach{strat: sumSeq, req: srcReq}
		}
	}
	return impossible, impossible, nil
}

func (su *Summarize) optIdx(mode Mode) (Cost, Cost, any) {
	if !su.minmax1() {
		return impossible, impossible, nil
	}
	nrows, _ := su.source.Nrows()
	frac := float32(1.)
	if nrows > 0 {
		frac = 1 / float32(nrows)
	}
	srcReq := OrderReq(su.ons, frac)
	fixcost, varcost := Optimize(su.source, mode, srcReq)
	return fixcost, varcost,
		// no index, Select must not pass sels on to the source,
		// the result is a single row from the whole source
		&summarizeApproach{strat: sumIdx, req: srcReq}
}

func (su *Summarize) optMap(mode Mode, req Require) (Cost, Cost, any) {
	nrows, _ := su.Nrows()
	// Without grouping, seq reads the same source without the map overhead.
	if len(su.by) == 0 || req.use != ReqNone || su.hint == sumLarge ||
		(nrows > mapThreshold && su.hint != sumSmall) {
		return impossible, impossible, nil
	}
	srcReq := NoneReq(1)
	srcFixcost, srcVarcost := Optimize(su.source, mode, srcReq)
	srcNrows, _ := su.source.Nrows()
	// unlike Project, we don't multiply by req.frac
	// because we have to process the entire source
	// regardless of how much the parent needs
	mapBuild := srcNrows * mapCost
	// since the map has to be built up front, we add it to fixcost
	fixcost := srcFixcost + srcVarcost + mapBuild
	return fixcost, 0, &summarizeApproach{strat: sumMap, req: srcReq}
}

func (su *Summarize) setApproach(_ Require, approach any, tran QueryTran) {
	if su.unique {
		sumUniqueCount.Add(1)
	}
	if su.wholeRow {
		sumWholeRowCount.Add(1)
	}
	su.summarizeApproach = *approach.(*summarizeApproach)
	switch su.strat {
	case sumTbl:
		sumTblCount.Add(1)
		su.get = getTbl
	case sumIdx:
		sumIdxCount.Add(1)
		su.get = getIdx
	case sumMap:
		sumMapCount.Add(1)
		t := sumMapT{}
		su.get = t.getMap
	case sumSeq:
		sumSeqCount.Add(1)
		t := sumSeqT{}
		su.get = t.getSeq
	default:
		assert.ShouldNotReachHere()
	}
	su.source = SetApproach(su.source, su.summarizeApproach.req, tran)
	su.state = iface.Rewound
	su.header = su.getHeader()
}

// execution --------------------------------------------------------

func (su *Summarize) getHeader() *Header {
	if su.wholeRow {
		flds := su.source.Header().Fields
		flds = slc.With(flds, su.cols)
		return NewHeader(flds, su.getColumns())
	}
	flds := append(su.by, su.cols...)
	return NewHeader([][]string{flds}, flds)
}

func (su *Summarize) getColumns() []string {
	if su.wholeRow {
		return set.Union(su.source.Columns(), su.cols)
	}
	return set.Union(su.by, su.cols)
}

func (su *Summarize) Rewind() {
	su.source.Rewind()
	su.state = iface.Rewound
}

func (su *Summarize) Get(th *Thread, dir Dir) Row {
	if su.timing {
		defer su.addTime(tsc.Read())
	}
	if su.state.Eof() {
		return Row{}
	}
	for {
		row := su.get(th, su, dir)
		if row.Eof() {
			su.state = iface.Eof
			return Row{}
		}
		su.state = iface.Within
		if su.filter(row, th) {
			su.ngets++
			return row
		}
	}
}

func getTbl(_ *Thread, su *Summarize, dir Dir) Row {
	if su.state.Within() {
		return Row{}
	}
	su.state = iface.Within
	nr := currentNrows(su.source)
	if nr == 0 {
		return Row{}
	}
	var rb RecordBuilder
	rb.Add(IntVal(nr))
	return NewRow(rb.Build())
}

// currentNrows returns the actual current number of rows.
// Nrows is not suitable because it may be from when the query was planned.
// It is only valid if knowExactNrows.
func currentNrows(q Query) int {
	switch q := q.(type) {
	case *Table:
		return q.tran.GetInfo(q.name).Nrows
	case *Nothing:
		return 0
	case *ProjectNone:
		return min(1, currentNrows(q.source))
	default:
		return currentNrows(q.(q1i).Source())
	}
}

func getIdx(th *Thread, su *Summarize, _ Dir) Row {
	if su.state.Within() {
		return Row{}
	}
	su.state = iface.Within
	dir := Prev // max
	if str.EqualIgnoreCase(su.ops[0], "min") {
		dir = Next
	}
	su.source.Rewind()
	row := su.source.Get(th, dir)
	if row.Eof() {
		return Row{}
	}
	var rb RecordBuilder
	rb.AddRaw(row.GetRawVal(su.source.Header(), su.ons[0], th, su.st))
	rec := rb.Build()
	if su.wholeRow {
		return row.With(rec)
	}
	return NewRow(rec)
}

func (su *Summarize) Lookup(th *Thread, sels Sels) Row {
	su.nlooks++
	if su.unique {
		// by is a key, so the source row uniquely determines the group,
		// like Project Lookup does when projCopy.
		var bySels Sels
		for _, sel := range sels {
			if slices.Contains(su.by, sel.col) {
				bySels = append(bySels, sel)
			}
		}
		if len(bySels) == 0 { // by is all fixed, see optSeq
			return lookupViaSelectGet(su, th, sels)
		}
		srcRow := su.source.Lookup(th, bySels)
		if srcRow.Eof() {
			return Row{}
		}
		sums := su.newSums()
		su.addToSums(sums, srcRow, th, su.st)
		return su.seqRow(th, srcRow, sums)
	}
	return lookupViaSelectGet(su, th, sels)
}

//-------------------------------------------------------------------

type sumMapT struct {
	mapList []mapPair
	mapPos  int
}

type mapPair struct {
	row Row
	ops []sumOp
}

func (t *sumMapT) getMap(th *Thread, su *Summarize, dir Dir) Row {
	su.th = th
	defer func() { su.th = nil }()
	if su.state.Rewound() {
		assert.That(!su.wholeRow)
		su.state = iface.Within // before buildMap (Get loop might call getMap again)
		t.mapList = su.buildMap()
		if dir == Next {
			t.mapPos = -1
		} else { // Prev
			t.mapPos = len(t.mapList)
		}
	}
	if dir == Next {
		t.mapPos++
	} else { // Prev
		t.mapPos--
	}
	if t.mapPos < 0 || len(t.mapList) <= t.mapPos {
		return Row{}
	}
	row := t.mapList[t.mapPos].row
	rr := NewRowRec(row, su.source.Header(), th, su.st)
	var rb RecordBuilder
	for _, col := range su.by {
		rb.AddRaw(rr.GetRawVal(col))
	}
	ops := t.mapList[t.mapPos].ops
	for i := range ops {
		val, _ := ops[i].result()
		rb.Add(val.(Packable))
	}
	return NewRow(rb.Build())
}

func (su *Summarize) buildMap() []mapPair {
	hdr := su.source.Header()
	hfn := func(k rowHash) uint64 { return k.hash }
	eqfn := func(x, y rowHash) bool {
		return x.hash == y.hash &&
			equalCols(x.row, y.row, hdr, su.by, su.th, su.st)
	}
	sumMap := shmap.NewMapFuncs[rowHash, []sumOp](hfn, eqfn)
	warned := false
	for {
		row := su.source.Get(su.th, Next)
		if row.Eof() {
			break
		}
		rh := rowHash{hash: hashCols(row, hdr, su.by, su.th, su.st), row: row}
		sums, ok := sumMap.Get(rh)
		if !ok {
			sums = su.newSums()
			sumMap.Put(rh, sums)
			if !warned && sumMap.Size() > mapWarn {
				// log inside loop in case we run out of memory
				warned = true
				Warning("summarize-map large >", mapWarn)
			}
		}
		su.addToSums(sums, row, su.th, su.st)
	}
	if sumMap.Size() > 2*mapWarn {
		log.Println("summarize-map large =", sumMap.Size())
	}
	i := 0
	list := make([]mapPair, sumMap.Size())
	iter := sumMap.Iter()
	for rh, ops, ok := iter(); ok; rh, ops, ok = iter() {
		list[i] = mapPair{row: rh.row, ops: ops}
		i++
	}
	if sortForTest {
		sort.Slice(list, func(i, j int) bool {
			rri := NewRowRec(list[i].row, hdr, su.th, su.st)
			rrj := NewRowRec(list[j].row, hdr, su.th, su.st)
			for _, col := range su.by {
				xi := rri.GetRawVal(col)
				xj := rrj.GetRawVal(col)
				if xi != xj {
					return xi < xj
				}
			}
			return false
		})
	}
	return list
}

//-------------------------------------------------------------------

type sumSeqT struct {
	curRow  Row
	nextRow Row
	sums    []sumOp
	curDir  Dir
}

func (t *sumSeqT) getSeq(th *Thread, su *Summarize, dir Dir) Row {
	if su.state.Rewound() {
		su.state = iface.Within // clear before source.Get (filter loop might call getSeq again)
		t.sums = su.newSums()
		t.curDir = dir
		t.curRow = Row{}
		t.nextRow = su.source.Get(th, dir)
	}

	// if direction changes, have to skip over previous result
	if dir != t.curDir {
		returnedEmpty := t.curRow.Eof() // did previous call return an empty row?
		if returnedEmpty {
			// previous call returned an empty row, just get first row in new direction
			su.source.Rewind()
			t.nextRow = su.source.Get(th, dir)
		} else {
			// skip over previous group
			if t.nextRow.Eof() {
				su.source.Rewind()
			}
			for {
				t.nextRow = su.source.Get(th, dir)
				if t.nextRow.Eof() || !su.sameBy(th, su.st, t.curRow, t.nextRow) {
					break
				}
			}
		}
		t.curDir = dir
	}

	if t.nextRow.Eof() {
		t.curRow = Row{} // mark that we're returning an empty row
		return Row{}
	}
	t.curRow = t.nextRow
	for i := range t.sums {
		t.sums[i].reset()
	}
	for {
		su.addToSums(t.sums, t.nextRow, th, su.st)
		t.nextRow = su.source.Get(th, dir)
		if t.nextRow.Eof() || !su.sameBy(th, su.st, t.curRow, t.nextRow) {
			break
		}
	}
	// output after each group
	return su.seqRow(th, t.curRow, t.sums)
}

func (su *Summarize) addToSums(sums []sumOp, row Row, th *Thread, st *SuTran) {
	rr := NewRowRec(row, su.source.Header(), th, st)
	for i := 0; i < len(su.ons); {
		raw := "*uninit*"
		var val Value
		for col := su.ons[i]; i < len(su.ons) && su.ons[i] == col; i++ {
			switch su.ops[i] {
			case "count":
				sums[i].add("", nil, row)
			case "list", "min", "max":
				if raw == "*uninit*" {
					raw = rr.GetRawVal(col)
				}
				sums[i].add(raw, nil, row)
			default: // total, average
				if val == nil {
					val = row.GetVal(su.source.Header(), col, th, st)
				}
				sums[i].add("", val, row)
			}
		}
	}
}

func (su *Summarize) sameBy(th *Thread, st *SuTran, row1, row2 Row) bool {
	rr1 := NewRowRec(row1, su.source.Header(), th, st)
	rr2 := NewRowRec(row2, su.source.Header(), th, st)
	for _, f := range su.by {
		if rr1.GetRawVal(f) != rr2.GetRawVal(f) {
			return false
		}
	}
	return true
}

func (su *Summarize) seqRow(th *Thread, curRow Row, sums []sumOp) Row {
	var rb RecordBuilder
	if !su.wholeRow {
		rr := NewRowRec(curRow, su.source.Header(), th, su.st)
		for _, fld := range su.by {
			rb.AddRaw(rr.GetRawVal(fld))
		}
	}
	for _, sum := range sums {
		val, _ := sum.result()
		rb.Add(val.(Packable))
	}
	row := NewRow(rb.Build())
	if su.wholeRow {
		_, wholeRow := sums[0].result()
		row = wholeRow.With(row.Get(0))
	}
	return row
}

func (su *Summarize) Select(sels Sels) {
	su.nsels++
	isels, osels := Split(false, sels, su.index)
	su.sels = osels
	su.source.Select(isels)
	su.state = iface.Rewound
}

func (su *Summarize) filter(row Row, th *Thread) bool {
	rr := NewRowRec(row, su.header, th, su.st)
	for _, sel := range su.sels {
		x := rr.GetRawVal(sel.col)
		if x != sel.val {
			return false
		}
	}
	return true
}

func (su *Summarize) Simple(th *Thread) []Row {
	srcRows := su.source.Simple(th)
	if len(srcRows) == 0 {
		return nil
	}
	hdr := su.source.Header()
	type group struct {
		row  Row
		sums []sumOp
	}
	groups := make(map[string]*group)
	for _, row := range srcRows {
		var sb strings.Builder
		rr := NewRowRec(row, hdr, th, su.st)
		for _, col := range su.by {
			sb.WriteString(rr.GetRawVal(col))
			sb.WriteString("\x00")
		}
		key := sb.String()
		g, ok := groups[key]
		if !ok {
			g = &group{row: row, sums: su.newSums()}
			groups[key] = g
		}
		su.addToSums(g.sums, row, th, nil)
	}
	result := make([]Row, 0, len(groups))
	for _, g := range groups {
		// Use seqRow to ensure consistent behavior between Simple and Get methods
		row := su.seqRow(th, g.row, g.sums)
		result = append(result, row)
	}
	return result
}

// operations -------------------------------------------------------

func (su *Summarize) newSums() []sumOp {
	sums := make([]sumOp, len(su.ops))
	for i, op := range su.ops {
		sums[i] = newSumOp(op)
	}
	return sums
}

func newSumOp(op string) sumOp {
	switch op {
	case "count":
		return &sumCount{}
	case "total":
		return &sumTotal{total: Zero}
	case "average":
		return &sumAverage{total: Zero}
	case "min":
		return &sumMin{}
	case "max":
		return &sumMax{}
	case "list":
		return sumList(make(map[string]struct{}))
	}
	panic(assert.ShouldNotReachHere())
}

type sumOp interface {
	add(raw string, val Value, row Row)
	result() (Value, Row)
	reset()
}

type sumCount struct {
	count int
}

func (sum *sumCount) add(_ string, _ Value, _ Row) {
	sum.count++
}
func (sum *sumCount) result() (Value, Row) {
	return IntVal(sum.count), Row{}
}
func (sum *sumCount) reset() {
	sum.count = 0
}

type sumTotal struct {
	total Value
}

func (sum *sumTotal) add(_ string, val Value, _ Row) {
	defer func() { recover() }() // ignore panics
	sum.total = OpAdd(sum.total, val)
}
func (sum *sumTotal) result() (Value, Row) {
	return sum.total, Row{}
}
func (sum *sumTotal) reset() {
	sum.total = Zero
}

type sumAverage struct {
	total Value
	count int
}

func (sum *sumAverage) add(_ string, val Value, _ Row) {
	sum.count++
	defer func() { recover() }()
	sum.total = OpAdd(sum.total, val)
}
func (sum *sumAverage) result() (Value, Row) {
	return OpDiv(sum.total, IntVal(sum.count)), Row{}
}
func (sum *sumAverage) reset() {
	sum.count = 0
	sum.total = Zero
}

type sumMin struct {
	raw string
	row Row
}

func (sum *sumMin) add(raw string, _ Value, row Row) {
	if sum.row.Eof() || raw < sum.raw {
		sum.raw, sum.row = raw, row
	}
}
func (sum *sumMin) result() (Value, Row) {
	return Unpack(sum.raw), sum.row
}
func (sum *sumMin) reset() {
	sum.raw = ""
	sum.row = Row{}
}

type sumMax struct {
	raw string
	row Row
}

func (sum *sumMax) add(raw string, _ Value, row Row) {
	if sum.row.Eof() || raw > sum.raw {
		sum.raw, sum.row = raw, row
	}
}
func (sum *sumMax) result() (Value, Row) {
	return Unpack(sum.raw), sum.row
}
func (sum *sumMax) reset() {
	sum.raw = ""
	sum.row = Row{}
}

type sumList map[string]struct{}

const sumListLimit = 16384 // ???

func (sum sumList) add(raw string, _ Value, _ Row) {
	sum[raw] = struct{}{}
	if len(sum) > sumListLimit {
		panic(fmt.Sprintf("summarize list too large (> %d)", sumListLimit))
	}
}
func (sum sumList) result() (Value, Row) {
	list := make([]Value, len(sum))
	i := 0
	for raw := range sum {
		list[i] = Unpack(raw)
		i++
	}
	if sortForTest || len(list) <= 3 { // for tests
		sort.Slice(list,
			func(i, j int) bool { return list[i].Compare(list[j]) < 0 })
	}
	return NewSuObject(list), Row{}
}
func (sum sumList) reset() {
	for k := range sum {
		delete(sum, k)
	}
}
