// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	"slices"
	"sync/atomic"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19/index/iface"
	"github.com/apmckinlay/gsuneido/util/set"
	"github.com/apmckinlay/gsuneido/util/shmap"
	"github.com/apmckinlay/gsuneido/util/slc"
	"github.com/apmckinlay/gsuneido/util/str"
	"github.com/apmckinlay/gsuneido/util/tsc"
)

type SemiJoin struct {
	Query2
	qt          QueryTran
	st          *SuTran
	lookupCache lookupCache
	by          []string
	prevFixed1  Fixed
	prevFixed2  Fixed
	joinType    joinType
	optimized   bool
	reverse     bool
	sels1       Sels // from incoming Select, added to source1 probe in reverse mode

	revState  iface.State
	indexed   bool
	row2      Row
	lookupRow Row
	dedup     *mapType
	warned    bool
	th        *Thread
}

type semiJoinApproach struct {
	reverse bool
	req1    Require
	req2    Require
}

var (
	semiJoinCacheProbes atomic.Int64
	semiJoinCacheMisses atomic.Int64
	semiJoin11Count     atomic.Int64
	semiJoin1nCount     atomic.Int64
	semiJoinn1Count     atomic.Int64
	semiJoinnnCount     atomic.Int64
)

var _ = AddInfo("query.semijoin.cacheProbes", &semiJoinCacheProbes)
var _ = AddInfo("query.semijoin.cacheMisses", &semiJoinCacheMisses)
var _ = AddInfo("query.semijoin.11", &semiJoin11Count)
var _ = AddInfo("query.semijoin.1n", &semiJoin1nCount)
var _ = AddInfo("query.semijoin.n1", &semiJoinn1Count)
var _ = AddInfo("query.semijoin.nn", &semiJoinnnCount)

func NewSemiJoin(src1, src2 Query, by []string, t QueryTran) *SemiJoin {
	b := set.Intersect(src1.Columns(), src2.Columns())
	if len(b) == 0 {
		panic("semijoin: common columns required")
	}
	if by == nil {
		by = b
	} else if !set.HasSubset(b, by) {
		panic("semijoinjoin: by must be a subset of the common columns")
	}
	sj := &SemiJoin{qt: t, st: MakeSuTran(t), by: by}
	sj.lookupCache.SetCounters(&semiJoinCacheProbes, &semiJoinCacheMisses)
	sj.joinType = getJoinType(by, src1, src2)
	sj.source1, sj.source2 = src1, src2
	sj.header = src1.Header()
	sj.keys = src1.Keys()
	sj.indexes = src1.Indexes()
	sj.fixed = src1.Fixed()
	sj.setNrows(sj.getNrows())
	sj.rowSiz.Set(src1.rowSize())
	sj.fast1.Set(src1.fastSingle())
	return sj
}

func (sj *SemiJoin) With(src1, src2 Query) *SemiJoin {
	q := NewSemiJoin(src1, src2, sj.by, sj.qt)
	q.prevFixed1 = sj.prevFixed1
	q.prevFixed2 = sj.prevFixed2
	return q
}

func (sj *SemiJoin) String() string {
	op := "semijoin"
	if sj.optimized {
		if sj.reverse {
			op += "-rev"
		}
		op += " " + sj.joinType.String()
	} else if sj.joinType == many_to_many {
		op += " /*MANY TO MANY*/"
	}
	return op + " by" + str.Join("(,)", sj.by)
}

func (sj *SemiJoin) SetTran(t QueryTran) {
	sj.qt = t
	sj.st = MakeSuTran(t)
	sj.lookupCache.Reset()
	sj.Query2.SetTran(t)
	// don't need to clear dedup since it's only used in ReadMode
	// which doesn't use SetTran
}

func (sj *SemiJoin) getNrows() (int, int) {
	n1, p1 := sj.source1.Nrows()
	n2, p2 := sj.source2.Nrows()
	if n1 == 0 || n2 == 0 || p2 == 0 {
		return 0, p1
	}
	est := min(n1*n2/p2, n1)
	return est, p1
}

func (sj *SemiJoin) Transform(th *Thread) Query {
	sj.optimized = true
	src1 := sj.source1.Transform(th)
	if _, ok := src1.(*Nothing); ok {
		return NewNothing(sj)
	}
	src2 := sj.source2.Transform(th)
	if _, ok := src2.(*Nothing); ok {
		return NewNothing(sj)
	}
	fix1, fix2 := src1.Fixed(), src2.Fixed()
	if !fix1.Equal(sj.prevFixed1) || !fix2.Equal(sj.prevFixed2) {
		src1 = copyFixed(fix2, fix1, src1, sj.by, sj.qt)
		src2 = copyFixed(fix1, fix2, src2, sj.by, sj.qt)
		sj.prevFixed1, sj.prevFixed2 = fix1, fix2
	}
	if src1 != sj.source1 || src2 != sj.source2 {
		return sj.With(src1, src2).Transform(th)
	}
	return sj
}

func (sj *SemiJoin) optimize(mode Mode, req Require) (Cost, Cost, any) {
	fwdFix, fwdVar, fwdApp := sj.optForward(mode, req)
	revFix, revVar, revApp := sj.optReverse(mode, req)
	if revFix+revVar < fwdFix+fwdVar {
		return revFix, revVar, revApp
	}
	return fwdFix, fwdVar, fwdApp
}

func (sj *SemiJoin) optForward(mode Mode, req Require) (Cost, Cost, any) {
	fixcost1, varcost1 := Optimize(sj.source1, mode, req)
	nrows1, _ := sj.source1.Nrows()
	nrows2, _ := sj.source2.Nrows()
	nseeks := req.SeekCount(nrows1)
	if nseeks <= 0 {
		nseeks = 1
	}
	var req2 Require
	if sj.joinType.toOne() {
		req2 = UniqueReq(sj.by, nseeks)
	} else {
		frac2 := min(float32(1), float32(nseeks)/float32(max(1, nrows2)))
		req2 = GroupReq(sj.by, frac2, nseeks)
	}
	fixcost2, varcost2 := Optimize(sj.source2, mode, req2)
	if fixcost2+varcost2 >= impossible {
		return impossible, impossible, nil
	}
	return fixcost1 + fixcost2, varcost1 + varcost2,
		&semiJoinApproach{req2: req2}
}

// optReverse evaluates the cost of running the semijoin in "reverse" mode,
// where source2 drives the iteration instead of source1. In this strategy:
//   - Source2 is iterated (or seeked) according to the incoming request
//   - For each source2 row, the "by" columns are projected and used to lookup
//     or select matching rows from source1
//   - Source1 rows that match are returned as the semijoin result
//
// This can be more efficient than forward mode when source2 is smaller or has
// better access paths (indexes) for the incoming request pattern. However, it
// requires duplicate elimination for one_to_many and many_to_many join types,
// since multiple source2 rows can share the same "by" values, which would
// otherwise cause the same source1 row to be returned multiple times.
//
// The duplicate elimination uses a map (like Project) to track which source2
// rows have been seen, ensuring each distinct "by" value group is processed
// only once. This adds overhead proportional to the number of source2 rows
// scanned, so reverse mode is only chosen when its total cost (including
// deduplication) is lower than forward mode.
func (sj *SemiJoin) optReverse(mode Mode, req Require) (Cost, Cost, any) {
	if req.use == ReqUnique {
		// Lookup never benefits from reverse: it's always just
		// "source1.Lookup then source2Has" (see Lookup), which is
		// exactly forward's approach and is sound for every join type.
		// Reverse only helps choose a cheaper iteration order for Get,
		// so it's never worth considering for a point Lookup.
		return impossible, impossible, nil
	}
	if sj.fastSingle() {
		// source1 yields at most one row, so forward just scans that one
		// row and probes source2 - always cheaper than scanning source2.
		// Also, reverse would Select source2, but when a fastSingle query's
		// Require is cleared (see optimize), source2 is set up for ReqNone
		// and does not support Select.
		return impossible, impossible, nil
	}
	if !set.HasSubset(sj.by, req.cols) {
		// Rows are returned from source1 in the order of source2.
		// Only the by columns are known to be equal, any other common columns
		// can differ, so source2 cannot satisfy a requirement on them.
		return impossible, impossible, nil
	}
	fixcost2, varcost2 := Optimize(sj.source2, mode, req)
	if fixcost2+varcost2 >= impossible {
		return impossible, impossible, nil
	}
	nrows2, pop2 := sj.source2.Nrows()
	nseeks := req.SeekCount(nrows2)
	if nseeks <= 0 {
		nseeks = 1
	}
	var req1 Require
	if sj.joinType == one_to_one || sj.joinType == one_to_many {
		req1 = UniqueReq(sj.by, nseeks)
	} else { // many_to_one, many_to_many
		// Use the population, not nrows2, because source2 being filtered
		// means only that fraction of the source1 groups will be read.
		frac1 := min(float32(1), float32(nseeks)/float32(max(1, pop2)))
		req1 = GroupReq(sj.by, frac1, nseeks)
	}
	fixcost1, varcost1 := Optimize(sj.source1, mode, req1)
	if fixcost1+varcost1 >= impossible {
		return impossible, impossible, nil
	}
	varcost := varcost1 + varcost2
	if sj.joinType == one_to_many || sj.joinType == many_to_many {
		if mode != ReadMode || nrows2 > mapThreshold {
			return impossible, impossible, nil
		}
		// duplicate elimination cost, proportional to source2 rows scanned
		varcost += Cost(nseeks) * mapCost
	}
	return fixcost1 + fixcost2 + outOfOrder, varcost,
		&semiJoinApproach{reverse: true, req1: req1, req2: req}
}

func (sj *SemiJoin) setApproach(req Require, approach any, tran QueryTran) {
	ap := approach.(*semiJoinApproach)
	sj.reverse = ap.reverse
	switch sj.joinType {
	case one_to_one:
		semiJoin11Count.Add(1)
	case one_to_many:
		semiJoin1nCount.Add(1)
	case many_to_one:
		semiJoinn1Count.Add(1)
	case many_to_many:
		semiJoinnnCount.Add(1)
	}
	if sj.reverse {
		sj.source1 = SetApproach(sj.source1, ap.req1, tran)
		sj.source2 = SetApproach(sj.source2, ap.req2, tran)
	} else {
		sj.source1 = SetApproach(sj.source1, req, tran)
		sj.source2 = SetApproach(sj.source2, ap.req2, tran)
	}
	sj.header = sj.source1.Header()
}

func (sj *SemiJoin) Rewind() {
	sj.source1.Rewind()
	sj.source2.Rewind()
	sj.row2 = Row{}
	sj.lookupRow = Row{}
	sj.revState = iface.Rewound
	// NOTE: sj.dedup and sj.indexed are NOT reset here - like Project,
	// the dedup map remains valid for the underlying data across Rewind,
	// only the cursor position (state) is reset.
}

func (sj *SemiJoin) Get(th *Thread, dir Dir) Row {
	if sj.timing {
		defer sj.addTime(tsc.Read())
	}
	if sj.reverse {
		if sj.revState.Eof() {
			return Row{}
		}
		row := sj.getReverse(th, dir)
		if !row.Eof() {
			sj.revState = iface.Within
		} else {
			sj.revState = iface.Eof
		}
		return row
	}
	for {
		row := sj.source1.Get(th, dir)
		if row.Eof() {
			return Row{}
		}
		if sj.source2Has(th, row, dir) {
			sj.ngets++
			return row
		}
	}
}

// getReverse iterates source2 and looks up/selects source1 by the by
// columns, returning source1 rows. For one_to_many and many_to_many, by is
// not a key of source2, so multiple source2 rows can share the same by
// values; those duplicates must be eliminated (like Project) before doing
// the lookup on source1, otherwise the same source1 row would be returned
// more than once. (one_to_one and many_to_one can't produce duplicates
// since by is a key of source2, so every source2 row is distinct by
// definition.)
//
// The duplicate elimination is keyed on source2's own rows (not the
// resulting source1 row), because - just like Project's source - each
// physical source2 row corresponds to exactly one position in source2's
// own bidirectional sequence, visited at most once per direction traversal.
// That lets us reuse Project's exact technique (canonical-row-by-identity)
// to keep Get(Prev) the precise reverse of Get(Next): duplicate elimination
// always keeps the row encountered first when scanning source2 in Next
// order. If the very first call after a Rewind is a Prev, we must build
// the map (scanning forward) before starting the actual Prev-directed scan.
func (sj *SemiJoin) getReverse(th *Thread, dir Dir) Row {
	sj.th = th
	defer func() { sj.th = nil }()
	needDedup := sj.joinType == one_to_many || sj.joinType == many_to_many
	if needDedup {
		if sj.dedup == nil {
			hdr2 := sj.source2.Header()
			hfn := func(k rowHash) uint64 { return k.hash }
			eqfn := func(x, y rowHash) bool {
				return x.hash == y.hash &&
					equalCols(x.row, y.row, hdr2, sj.by, sj.th, sj.st)
			}
			sj.dedup = shmap.NewMapFuncs[rowHash, struct{}](hfn, eqfn)
		}
		if sj.revState.Rewound() && dir == Prev && !sj.indexed {
			sj.buildDedup(th)
		}
	}
	for {
		if sj.row2.Eof() {
			row2 := sj.source2.Get(th, dir)
			if row2.Eof() {
				if dir == Next {
					sj.indexed = true
				}
				return Row{}
			}
			if needDedup {
				oldRow2, existed := sj.dedupRow(row2)
				if existed && !row2.EqualRecs(oldRow2) {
					continue // duplicate by values, not the canonical row2
				}
			}
			sj.row2 = row2
			sels := slc.With(sj.sels1, sj.projectRow2(th, sj.row2)...)
			if sj.joinType == one_to_one || sj.joinType == one_to_many {
				// no benefit to lookup cache here due to dedup
				sj.lookupRow = lookup(sj.source1, sels, th, sj.st)
			} else { // many_to_one, many_to_many
				sj.source1.Select(sels)
			}
		}
		var row1 Row
		if sj.joinType == one_to_one || sj.joinType == one_to_many {
			row1 = sj.lookupRow
			sj.lookupRow = Row{}
			sj.row2 = Row{}
		} else { // many_to_one, many_to_many
			row1 = sj.source1.Get(th, dir)
			if row1.Eof() {
				sj.row2 = Row{}
				continue
			}
		}
		if !row1.Eof() {
			sj.ngets++
			return row1
		}
	}
}

// buildDedup does a full forward (Next) scan of source2, recording the
// canonical (first encountered) row2 for each distinct by-values group.
// This establishes, once and for all, which physical source2 row
// represents each group, so that a subsequent scan in either direction
// (Get Next or Prev) can consistently decide which occurrences to keep
// or skip.
func (sj *SemiJoin) buildDedup(th *Thread) {
	for {
		row2 := sj.source2.Get(th, Next)
		if row2.Eof() {
			break
		}
		sj.dedupRow(row2)
	}
	sj.source2.Rewind()
	sj.indexed = true
}

// dedupRow returns the old row2 and true if its by values already existed,
// else the new row2 and false
func (sj *SemiJoin) dedupRow(row2 Row) (Row, bool) {
	hdr2 := sj.source2.Header()
	rh := rowHash{row: row2, hash: hashCols(row2, hdr2, sj.by, sj.th, sj.st)}
	k, existed := sj.dedup.GetInit(rh)
	if existed {
		return k.row, true
	}
	if !sj.warned && sj.dedup.Size() > mapWarn {
		sj.warned = true
		Warning("semijoin-map large >", mapWarn)
	}
	return row2, false
}

func (sj *SemiJoin) projectRow2(th *Thread, row Row) Sels {
	return makeSels(sj.source2.Header(), row, sj.by, th, sj.st)
}

func (sj *SemiJoin) source2Has(th *Thread, row Row, dir Dir) bool {
	sels := makeSels(sj.source1.Header(), row, sj.by, th, sj.st)
	if sj.joinType == one_to_one {
		return !lookup(sj.source2, sels, th, sj.st).Eof()
	} else if sj.joinType == many_to_one {
		return !sj.lookupCache.Lookup(sj.source2, sels, th, sj.st).Eof()
	}
	sj.source2.Select(sels)
	return !sj.source2.Get(th, dir).Eof()
}

func (sj *SemiJoin) Select(sels Sels) {
	sj.nsels++
	if sj.reverse {
		// iterate source2, so apply by columns to it
		// and save the rest to add to source1 probe
		sj.sels1 = nil
		var sel2 Sels
		for _, sel := range sels {
			if slices.Contains(sj.by, sel.col) {
				sel2 = append(sel2, sel)
			} else {
				sj.sels1 = append(sj.sels1, sel)
			}
		}
		sj.source2.Select(sel2)
		if sj.dedup != nil {
			sj.dedup.Clear()
			sj.warned = false
		}
		sj.indexed = false
	} else {
		// iterate source1, so apply all sels to source1
		sj.source1.Select(sels)
		sj.source2.Select(nil)
	}
	sj.Rewind()
}

// Lookup uses source1.Lookup directly (source1 is always optimized with
// the same req as the semijoin itself, see optForward, so it supports
// Lookup whenever the semijoin does), then checks source2Has to confirm
// the join condition. This works for all join types and, importantly,
// never needs Select on source1, which would not be supported if source1
// was set up for ReqUnique.
//
// This is always the forward approach, regardless of sj.reverse: reverse
// only chooses a cheaper iteration order for Get, it's never chosen for
// ReqUnique (see optReverse), so Lookup is never called while reverse.
func (sj *SemiJoin) Lookup(th *Thread, sels Sels) Row {
	sj.nlooks++
	row1 := sj.source1.Lookup(th, sels)
	if row1.Eof() || !sj.source2Has(th, row1, Next) {
		return Row{}
	}
	return row1
}

func (sj *SemiJoin) Simple(th *Thread) []Row {
	rows1 := sj.source1.Simple(th)
	rows2 := sj.source2.Simple(th)
	dst := 0
	for _, row1 := range rows1 {
		for _, row2 := range rows2 {
			if sj.equalBy(th, row1, row2) {
				rows1[dst] = row1
				dst++
				break
			}
		}
	}
	return rows1[:dst]
}

func (sj *SemiJoin) equalBy(th *Thread, row1, row2 Row) bool {
	return EqualRows(sj.source1.Header(), row1, sj.source2.Header(), row2, sj.by, th, sj.st)
}
