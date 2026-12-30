// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	"slices"
	"strconv"
	"testing"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/set"
	"github.com/apmckinlay/gsuneido/util/slc"
)

// ncosting is the number of random queries for each test
func ncosting() int {
	if testing.Short() {
		return 200
	}
	return 1000
}

func TestCosting_Table(t *testing.T) {
	for range ncosting() {
		ft := testFT()
		q := ft.NewFuzzTable()
		q, fixcost, varcost := SetupReq(nil, q, ReadMode, ft.rt, NoneReq(1))
		q.SetTran(ft.rt)
		iterate(q)
		tbl := q.(*Table)
		assert.This(tbl.ngets).Is(tbl.info.Nrows)
		assert.This(fixcost + varcost).Is(tableCost(tbl))
		ft.db.Close()
	}
}

func TestCosting_Times(t *testing.T) {
	for range ncosting() {
		ft := testFT()
		q := fuzzTimes(ft)
		src1 := q.(*Times).source1.(*Table)
		q, fixcost, varcost := costingSetup(q, ft)
		tbl1 := q.(*Times).source1.(*Table)
		tbl2 := q.(*Times).source2.(*Table)
		actualCost := tableCost(tbl1) + tableCost(tbl2)
		if tbl1 != src1 { // reversed
			actualCost += outOfOrder
		}
		assert.This(fixcost + varcost).Is(actualCost)
		ft.db.Close()
	}
}

func TestCosting_Project(t *testing.T) {
	for range ncosting() {
		ft := testFT()
		q := fuzzProjectForCosting(ft)
		q, fixcost, varcost := costingSetup(q, ft)
		proj := q.(*Project)
		tbl := proj.source.(*Table)
		actualCost := tableCost(tbl)
		if proj.strat == projMap {
			actualCost += Cost(tbl.ngets * 20)
		}
		assert.This(fixcost + varcost).Is(actualCost)
		ft.db.Close()
	}
}

// fuzzProjectForCosting creates a randomized Project
// that exercises both projSeq and projMap strategies,
// with data structured to have projDupDiv duplicates per group.
func fuzzProjectForCosting(ft *FT) Query {
	for { // loop is so we can reject unusable and restart
		b := ft.newFT().Sizes(ftMaxRows, 1, ftMaxIndexes).NoEmptyKey().construct()

		// truncate to make len(data) divisible by projDupDiv
		b.data = b.data[:len(b.data)-len(b.data)%projGrpDiv]

		projCols := randomProjectCols(ft.rnd, b.columns(), b.indexes, b.ruleDeps)

		if set.Equal(projCols, b.columns()) {
			continue // Transform would eliminate
		}

		if !indexContainsKey(projCols, b.keys) {
			if slices.ContainsFunc(b.keys,
				func(key []string) bool { return !set.Disjoint(key, projCols) }) {
				// can't alter key fields so we can't make groups duplicate
				continue
			}
			if hasUniqueIndexOverlap(b, projCols) {
				// can't alter unique index fields, that would violate uniqueness
				continue
			}
			projIdxs := make([]int, len(projCols))
			for i, col := range projCols {
				projIdxs[i] = b.fldIndex(col)
			}
			for ri := range b.data {
				g := ri / projGrpDiv
				for i, ci := range projIdxs {
					b.data[ri][ci] = projCols[i] + "_" + strconv.Itoa(g)
				}
			}
			slc.Shuffle(ft.rnd, b.data)
		}

		src := b.finish()
		return NewProject(src, projCols)
	}
}

// isSingleColUniqueIndex returns true if col by itself is a unique index.
func isSingleColUniqueIndex(b *buildFT, col string) bool {
	for _, idx := range b.indexes {
		if b.uniqueIdx[indexKey(idx)] && len(idx) == 1 && idx[0] == col {
			return true
		}
	}
	return false
}

// hasUniqueIndexOverlap returns true if projCols overlaps any column
// of a "unique index" - such columns can't be forced to duplicate values
// without violating the table's unique index constraint.
func hasUniqueIndexOverlap(b *buildFT, projCols []string) bool {
	for _, idx := range b.indexes {
		if b.uniqueIdx[indexKey(idx)] && !set.Disjoint(idx, projCols) {
			return true
		}
	}
	return false
}

// indexContainsKey returns a key from keys if the index contains all fields
// of that key, otherwise nil.
// See also [hasKey]
func indexContainsKey(index []string, keys [][]string) bool {
	for _, key := range keys {
		if set.HasSubset(index, key) {
			return true
		}
	}
	return false
}

func TestCosting_Summarize(t *testing.T) {
	for range ncosting() {
		ft := testFT()
		q := fuzzSummarizeForCosting(ft)
		q, fixcost, varcost := costingSetup(q, ft)
		su := q.(*Summarize)
		tbl, ok := su.source.(*Table)
		if !ok {
			ft.db.Close()
			continue
		}
		var actualCost Cost
		switch su.strat {
		case sumTbl:
			actualCost = 1
		case sumSeq:
			actualCost = tableCost(tbl)
		case sumIdx:
			actualCost = tableCost(tbl)
		case sumMap:
			actualCost = tableCost(tbl) + Cost(tbl.ngets)*20
		}
		diff := fixcost + varcost - actualCost
		if diff < -1 || diff > 1 {
			t.Fatalf("strat: %d, fixcost+varcost: %d, actualCost: %d", su.strat, fixcost+varcost, actualCost)
		}
		ft.db.Close()
	}
}

func fuzzSummarizeForCosting(ft *FT) Query {
	for { // loop is so we can reject unusable and restart
		b := ft.newFT().Sizes(ftMaxRows, 1, ftMaxIndexes).NoEmptyKey().construct()
		if len(b.columns()) == 0 {
			continue
		}

		switch ft.rnd.IntN(5) {
		case 0: // sumTbl: no by, single count
			return NewSummarize(b.finish(), "", nil,
				[]string{""}, []string{"count"}, []string{""})

		case 1: // sumIdx: no by, single min/max
			var col string
			if len(b.indexes) > 0 && ft.rnd.IntN(2) == 0 {
				col = random(b.indexes, ft.rnd)[0]
			} else {
				col = random(b.columns(), ft.rnd)
			}
			op := "min"
			if ft.rnd.IntN(2) == 0 {
				op = "max"
			}
			return NewSummarize(b.finish(), "", nil,
				[]string{""}, []string{op}, []string{col})

		case 2: // sumSeq with no by: total or average
			col := random(b.columns(), ft.rnd)
			op := "total"
			if ft.rnd.IntN(2) == 0 {
				op = "average"
			}
			return NewSummarize(b.finish(), "", nil,
				[]string{""}, []string{op}, []string{col})

		case 3: // sumSeq with by as index prefix
			if len(b.indexes) == 0 {
				continue
			}
			idx := random(b.indexes, ft.rnd)
			if len(idx) == 0 {
				continue
			}
			prefixLen := 1 + ft.rnd.IntN(len(idx))
			by := slices.Clone(idx[:prefixLen])
			if slices.ContainsFunc(b.keys,
				func(key []string) bool { return !set.Disjoint(key, by) }) {
				continue
			}
			if b.uniqueIdx[indexKey(idx)] && prefixLen == len(idx) {
				// forcing dups over the full unique index would violate it
				continue
			}
			const sumDupDiv = 10
			b.data = b.data[:len(b.data)-len(b.data)%sumDupDiv]
			if len(b.data) == 0 {
				continue
			}
			byIdxs := make([]int, len(by))
			for i, col := range by {
				byIdxs[i] = b.colIndex[col]
			}
			for ri := range b.data {
				g := ri / sumDupDiv
				for i, ci := range byIdxs {
					b.data[ri][ci] = by[i] + "_" + strconv.Itoa(g)
				}
			}
			slc.Shuffle(ft.rnd, b.data)
			return NewSummarize(b.finish(), "", by,
				[]string{""}, []string{"count"}, []string{""})

		case 4: // sumMap: by not an index prefix and not a key
			col := random(b.columns(), ft.rnd)
			by := []string{col}
			isIdxPrefix := false
			for _, idx := range b.indexes {
				if len(idx) > 0 && idx[0] == col {
					isIdxPrefix = true
					break
				}
			}
			if isIdxPrefix {
				continue
			}
			if hasKey(by, b.keys, nil) {
				continue
			}
			if slices.ContainsFunc(b.keys,
				func(key []string) bool { return slices.Contains(key, col) }) {
				continue
			}
			if isSingleColUniqueIndex(b, col) {
				// forcing dups on a single-column unique index would violate it
				continue
			}
			b.data = b.data[:len(b.data)-len(b.data)%sumGrpDiv]
			if len(b.data) == 0 {
				continue
			}
			ci := b.fldIndex(col)
			for ri := range b.data {
				g := ri / sumGrpDiv
				b.data[ri][ci] = col + "_" + strconv.Itoa(g)
			}
			slc.Shuffle(ft.rnd, b.data)
			return NewSummarize(b.finish(), "", by,
				[]string{""}, []string{"count"}, []string{""})
		}
	}
}

func costingSetup(q Query, ft *FT) (Query, Cost, Cost) {
	q, fixcost, varcost := SetupReq(nil, q, ReadMode, ft.rt, NoneReq(1))
	q.SetTran(ft.rt)
	iterate(q)
	return q, fixcost, varcost
}

func tableCost(tbl *Table) Cost {
	if tbl.info.Nrows == 0 {
		return 0
	}
	isPhysicalOrder := slices.Equal(tbl.index, tbl.indexes[0])
	// costFor gives the cost of one full iteration; scale by the number of
	// times the table was actually iterated (ngets / Nrows), matching the
	// way the cost model scales by the requirement fraction.
	perIter := scanCost(tbl.info.Nrows, tbl.info.Size, isPhysicalOrder) +
		tbl.info.Nrows*len(tbl.index)*tableColCost
	return int(tbl.ngets) * perIter / tbl.info.Nrows
}

func iterate(q Query) {
	th := &Thread{}
	for row := q.Get(th, Next); !row.Eof(); row = q.Get(th, Next) {
	}
}
