// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	"fmt"
	"math"
	"sync/atomic"

	"slices"

	"github.com/apmckinlay/gsuneido/compile/ast"
	tok "github.com/apmckinlay/gsuneido/compile/tokens"
	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/core/trace"
	"github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/index/iface"
	"github.com/apmckinlay/gsuneido/db19/index/ixkey"
	"github.com/apmckinlay/gsuneido/util/ascii"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/blkbloom"
	"github.com/apmckinlay/gsuneido/util/set"
	"github.com/apmckinlay/gsuneido/util/slc"
	"github.com/apmckinlay/gsuneido/util/str"
	"github.com/apmckinlay/gsuneido/util/tsc"
)

// NOTE: Where source and expr should NOT be modified,
// instead, construct a new one with NewWhere

type Where struct {
	Query1
	t QueryTran

	// results of perField, called by NewWhere
	colSpans      map[string][]span
	unspanable    []string
	dataExprCount int // count of where exprs not tied to a single column

	mergeSpans map[string][]span // reusable map for mergeColSpans
	// tbl will be set if the source is a table, nil otherwise
	tbl *Table
	// idxSel is for the chosen index
	idxSelBase   *idxSel
	idxSelActive *idxSel
	bloomSel     *idxSel
	bloomFilter  ast.Expr
	bloomCtx     ixContext
	bloom        blkbloom.Bloom
	selConflict  bool      // conflict from Select
	expr         *ast.Nary // And

	// curPtrng is w.idxSelActive.prefixRanges[w.idxSelPos]
	curPtrng pointRange

	rowCtx ast.RowContext

	// singleSels are set by Select when singleton
	singleSels Sels

	idxSels       []*idxSel // from optInit, result of perIndex
	colFracs      []colFrac
	combinedFracs map[[2]*idxSel]float64
	// idxSelPos is the current index in w.idxSelActive.prefixRanges
	idxSelPos int
	// eof is set when advance returns false (past end or past beginning)
	// to enforce "plain stick" cursor behavior: once past eof, stay past eof
	eof bool

	nIn  int
	nOut int

	// conflict is true if the expression conflicts and selects nothing
	conflict bool
	// singleton is true if we know the result is at most one record
	// because there is a single point select on a key
	// e.g. key(a,b) where a = 1 and b = 2
	// NOTE: this does NOT mean source.fastSingle
	singleton bool

	optInited      // used by optinit
	optimized bool // set by setApproach, used by String

	ixCtx       ixContext
	indexFilter ast.Expr
	dataFilter  ast.Expr

	srcIndex []string // set by setApproach, used by Lookup
	wFixed   Fixed

	wfrac   float64
	minFrac float64 // smallest idxSel indexRangeFrac
}

type optInited byte

const (
	optInitNo optInited = iota
	optInitInProgress
	optInitYes
)

type whereApproach struct {
	index []string
	*idxSel
	bloomSel *idxSel
	cost     Cost
	mode     Mode
}

var whereSingletonCount atomic.Int64
var _ = AddInfo("query.where.singleton", &whereSingletonCount)

func NewWhere(src Query, expr ast.Expr, t QueryTran) *Where {
	if !set.HasSubset(src.Columns(), expr.Columns()) {
		panic("where: nonexistent columns: " + str.Join(", ",
			set.Difference(expr.Columns(), src.Columns())))
	}
	if nary, ok := expr.(*ast.Nary); !ok || nary.Tok != tok.And {
		expr = &ast.Nary{Tok: tok.And, Exprs: []ast.Expr{expr}}
	}
	w := &Where{source: src, expr: expr.(*ast.Nary), t: t}
	// by default filter the data by the whole expression,
	// setApproach may split it into indexFilter and dataFilter
	w.dataFilter = expr.(*ast.Nary)
	w.header = src.Header()
	w.rowSiz.Set(src.rowSize())
	w.calcFixed()
	if !w.conflict {
		w.conflict = w.exprFalse()
	}
	if !w.conflict {
		fields := w.source.Header().Physical()
		w.expr.CanEvalRaw(fields)
		w.colSpans, w.unspanable, w.dataExprCount = perField(w.expr.Exprs, fields)
		w.conflict = (w.colSpans == nil)
	}
	return w
}

func (w *Where) SetTran(t QueryTran) {
	if w.t != t {
		w.bloom = nil
	}
	w.t = t
	w.source.SetTran(t)
	w.rowCtx.Tran = nil
}

func (w *Where) String() string {
	s := "where"
	if w.bloomSel != nil {
		s += "+" + str.Join("(,)", w.bloomSel.index)
	}
	if w.conflict {
		s += " /*NOTHING*/"
		if w.optimized {
			return s
		}
	}
	if w.optimized && w.singleton {
		s += "*1"
	}
	if len(w.expr.Exprs) > 0 {
		s += " " + w.expr.Echo()
	}
	if w.slow() {
		s += fmt.Sprintf(" /*SLOW %d->%d*/", w.nIn, w.nOut)
	}
	return s
}

// calcFixed sets w.fixed and may set w.conflict
func (w *Where) calcFixed() {
	efixed, conflict := w.exprsToFixed()
	if conflict {
		w.conflict = true
		return
	}
	w.wFixed = efixed
	fixed, none := w.source.Fixed().Combine(efixed)
	if none {
		w.conflict = true
		return
	}
	w.fixed = fixed
}

func (w *Where) exprsToFixed() (fixed Fixed, conflict bool) {
	for _, e := range w.expr.Exprs {
		fixed, conflict = addFixed(fixed, e)
		if conflict {
			return nil, true
		}
	}
	return fixed, false
}

func addFixed(fixed Fixed, e ast.Expr) (Fixed, bool) {
	// MAYBE: handle OR, could use colSpans
	if b, ok := e.(*ast.Binary); ok && (b.Tok == tok.Is || b.Tok == tok.Lte) {
		if id, ok := b.Lhs.(*ast.Ident); ok {
			if c, ok := b.Rhs.(*ast.Constant); ok {
				if b.Tok == tok.Is || IsEmptyStr(c.Val) {
					return fixedAnd(fixed, id.Name, c.Val)
				}
			}
		}
	} else if col, vals := inToFixed(e); col != "" {
		return fixedAnd(fixed, col, vals...)
	}
	return fixed, false
}

func inToFixed(e ast.Expr) (col string, vals []Value) {
	in, ok := e.(*ast.In)
	if !ok {
		return "", nil
	}
	id, ok := in.E.(*ast.Ident)
	if !ok {
		return "", nil
	}
	for _, e2 := range in.Exprs {
		if c, ok := e2.(*ast.Constant); ok {
			vals = append(vals, c.Val)
		} else {
			return "", nil
		}
	}
	return id.Name, vals
}

// fixedAnd adds col,vals to fixed, handling if col already exists
func fixedAnd(fixed Fixed, col string, vals ...Value) (Fixed, bool) {
	vs := make([]string, len(vals))
	for i, v := range vals {
		vs[i] = Pack(v.(Packable))
	}
	for i, f := range fixed {
		if f.col == col {
			v := set.Intersect(f.values, vs)
			if len(v) == 0 {
				return nil, true // conflict
			}
			if len(v) == len(f.values) {
				return fixed, false // no change
			}
			fixed2 := slc.Clone(fixed)
			fixed2[i].values = v
			return fixed2, false
		}
	}
	// col not found
	return append(fixed, Fix{col: col, values: vs}), false
}

func (w *Where) Keys() [][]string {
	if w.keys == nil {
		w.optInit()
		if w.singleton || w.conflict {
			w.keys = emptyKey // intentionally {} not nil
		} else {
			//TODO treat unique indexes with a where != "" as keys
			w.keys = w.source.Keys()
			// logically, we should remove fixed from the keys
			// but it causes problems for operations choosing a key index
		}
		assert.That(w.keys != nil) // once only
	}
	return w.keys
}

func (w *Where) fastSingle() bool {
	if w.fast1.NotSet() {
		if w.source.fastSingle() {
			w.fast1.Set(true)
		} else {
			w.optInit()
			w.fast1.Set(w.singleton || w.conflict)
		}
	}
	return w.fast1.Get()
}

func (w *Where) Indexes() [][]string {
	w.optInit() // sets indexes
	return w.indexes
}

func (w *Where) Nrows() (int, int) {
	w.optInit() // calls calcNrows
	return w.nNrows.Get(), w.pNrows.Get()
}

func (w *Where) calcNrows() (int, int) {
	assert.That(w.optInited == optInitInProgress)
	// Note: Nrows uses wfrac directly, while WhereCost uses
	// the per-stage fractions (prefixFrac, skipFrac, etc.).
	// These are only consistent when a dataFilter is present;
	// otherwise the cost model is intentionally pessimistic.
	// This is acceptable since cost is used for index selection.
	srcNrows, srcPop := w.source.Nrows()
	if w.conflict || srcPop == 0 {
		return 0, srcPop
	}
	if w.singleton {
		return 1, srcPop
	}
	frac := w.wfrac
	if len(w.idxSels) == 0 && w.tbl == nil { // perIndex was not run
		frac = unknownFrac
	}
	est := int(math.Round(frac * float64(srcNrows)))
	return max(1, est), srcPop
}

func (w *Where) Transform(th *Thread) Query {
	if w.conflict {
		return NewNothing(w)
	}
	// Fold before transforming the source or moving the where.
	// Otherwise expressions could be copied and evaluated multiple times.
	exprs, isFalse := foldTerms(th, w.expr.Exprs, w.source.Columns())
	if isFalse {
		return NewNothing(w)
	}
	if len(exprs) == 0 {
		// remove empty where
		return w.source.Transform(th)
	}
	if !slc.Same(exprs, w.expr.Exprs) {
		// need a new Where so fixed, spans, and conflict use the constants
		w = NewWhere(w.source, &ast.Nary{Tok: tok.And, Exprs: exprs}, w.t)
		if w.conflict {
			return NewNothing(w)
		}
	}
	src := w.source.Transform(th)
	switch q := src.(type) {
	case *Nothing:
		return NewNothing(w)
	case *Where:
		// combine consecutive where's
		exprs := slc.With(q.expr.Exprs, w.expr.Exprs...)
		e := &ast.Nary{Tok: tok.And, Exprs: exprs}
		return NewWhere(q.source, e, w.t).Transform(th)
	case *Project:
		// move where before project
		return newProject(NewWhere(q.source, w.expr, w.t), q.columns).Transform(th)
	case *Rename:
		// move where before rename
		newExpr := renameExpr(w.expr, q)
		src := NewWhere(q.source, newExpr, w.t)
		return NewRename(src, q.from, q.to).Transform(th)
	case *Extend:
		return w.transformExtend(th, q)
	case *Summarize:
		return w.transformSummarize(th, q)
	case *Intersect:
		// distribute where over intersect
		// no project because Intersect Columns are the intersection
		src1 := NewWhere(q.source1, w.expr, w.t)
		src2 := NewWhere(q.source2, w.expr, w.t)
		return NewIntersect(src1, src2, w.t).Transform(th)
	case *Minus:
		// distribute where over minus
		// need project because Minus Columns are just the left side's
		src1 := NewWhere(q.source1, w.expr, w.t)
		src2 := NewWhere(q.source2, w.project(q.source2), w.t)
		return NewMinus(src1, src2, w.t).Transform(th)
	case *Union:
		// distribute where over union
		// need project because Union Columns is the union
		// BUG: project replaces missing columns with ""
		// but a missing rule is still evaluated on the union's rows,
		// see TestMissingRuleKnownBug
		src1 := NewWhere(q.source1, w.project(q.source1), w.t)
		src2 := NewWhere(q.source2, w.project(q.source2), w.t)
		return NewUnion(src1, src2).Transform(th)
	case *Times:
		// split where over times
		return w.split(th, q, func(src1, src2 Query) Query {
			return NewTimes(src1, src2)
		})
	case *Join:
		// split where over join
		return w.split(th, q, func(src1, src2 Query) Query {
			return q.With(src1, src2)
		})
	case *LeftJoin:
		if w.leftJoinToJoin(q) {
			return w.split(th, q, func(src1, src2 Query) Query {
				return NewJoin(src1, src2, q.by, w.t)
			})
		}
		return w.transformLeftJoin(th, q)
	case *SemiJoin:
		// move where before semijoin
		src1 := NewWhere(q.source1, w.expr, w.t)
		return q.With(src1, q.source2).Transform(th)
	default:
		return w.transform(src)
	}
}

func (w *Where) transformExtend(th *Thread, q *Extend) Query {
	// move where before extend, unless it depends on rules
	var before, after []ast.Expr
	for _, e := range w.expr.Exprs {
		if q.needRule(e.Columns()) {
			after = append(after, e)
		} else {
			before = append(before, replaceExpr(e, q.cols, q.exprs, false))
		}
	}
	if before == nil { // no split
		return w.transform(q)
	}
	src := NewWhere(q.source,
		&ast.Nary{Tok: tok.And, Exprs: before}, w.t)
	q2 := NewExtend(src, q.cols, q.exprs)
	if after == nil {
		return q2.Transform(th)
	}
	e := &ast.Nary{Tok: tok.And, Exprs: after}
	return NewWhere(q2, e, w.t).Transform(th)
}

func (w *Where) transformSummarize(th *Thread, q *Summarize) Query {
	// split where before & after summarize
	// Only expressions on the by columns can move before the summarize.
	// An output column can have the same name as a source column
	// (e.g. cost = max cost, or count) and a whole row summarize
	// outputs the source columns of a single row,
	// so the source columns are not a safe test.
	var before, after []ast.Expr
	for _, e := range w.expr.Exprs {
		if set.HasSubset(q.by, e.Columns()) {
			before = append(before, e)
		} else {
			after = append(after, e)
		}
	}
	if before == nil { // no split
		return w.transform(q)
	}
	src := NewWhere(q.source,
		&ast.Nary{Tok: tok.And, Exprs: before}, w.t)
	q2 := q.withSource(src)
	if after == nil {
		return q2.Transform(th)
	}
	e := &ast.Nary{Tok: tok.And, Exprs: after}
	return NewWhere(q2, e, w.t).Transform(th)
}

func (w *Where) transformLeftJoin(th *Thread, q *LeftJoin) Query {
	// split where over leftjoin (left side only)
	cols1 := q.source1.Columns()
	var common, exprs1 []ast.Expr
	for _, e := range w.expr.Exprs {
		if set.HasSubset(cols1, e.Columns()) {
			exprs1 = append(exprs1, e)
		} else {
			common = append(common, e)
		}
	}
	if exprs1 == nil { // no split
		return w.transform(q)
	}
	src1 := NewWhere(q.source1,
		&ast.Nary{Tok: tok.And, Exprs: exprs1}, w.t)
	q2 := q.With(src1, q.source2).Transform(th)
	if common == nil {
		return q2
	}
	e := &ast.Nary{Tok: tok.And, Exprs: common}
	return NewWhere(q2, e, w.t).Transform(th)
}

func (w *Where) transform(src Query) Query {
	if src != w.source {
		return NewWhere(src, w.expr, w.t)
	}
	return w
}

func (w *Where) leftJoinToJoin(lj *LeftJoin) bool {
	flds := lj.source2.Header().Physical()
	flds = set.Difference(flds, lj.by)
	for _, e := range w.expr.Exprs {
		if set.HasSubset(flds, e.Columns()) && !ast.CanBeEmpty(e) {
			return true
		}
	}
	return false
}

func (w *Where) project(q Query) *ast.Nary {
	srcCols := q.Columns()
	exprCols := w.expr.Columns()
	missing := set.Difference(exprCols, srcCols)
	expr := replaceExpr(w.expr, missing, nEmpty(len(missing)), false)
	if nary, ok := expr.(*ast.Nary); !ok || nary.Tok != tok.And {
		expr = &ast.Nary{Tok: tok.And, Exprs: []ast.Expr{expr}}
	}
	return expr.(*ast.Nary)
}

func nEmpty(n int) []ast.Expr {
	list := make([]ast.Expr, n)
	for i := range list {
		list[i] = &ast.Constant{Val: EmptyStr}
	}
	return list
}

type query2i interface {
	Query
	q2i
}

func (w *Where) split(th *Thread, src query2i, newQ2 func(Query, Query) Query) Query {
	src1 := src.Source()
	src2 := src.Source2()
	cols1 := src1.Columns()
	cols2 := src2.Columns()
	var common, exprs1, exprs2 []ast.Expr
	for _, e := range w.expr.Exprs {
		used := false
		eCols := e.Columns()
		if set.HasSubset(cols1, eCols) {
			exprs1 = append(exprs1, e)
			used = true
		}
		if set.HasSubset(cols2, eCols) {
			if used {
				e = replaceExpr(e, nil, nil, true) // clone
			}
			exprs2 = append(exprs2, e)
			used = true
		}
		if !used {
			common = append(common, e)
		}
	}
	if exprs1 == nil && exprs2 == nil {
		return w.transform(src)
	}
	if exprs1 != nil {
		src1 = NewWhere(src1, &ast.Nary{Tok: tok.And, Exprs: exprs1}, w.t)
	}
	if exprs2 != nil {
		src2 = NewWhere(src2, &ast.Nary{Tok: tok.And, Exprs: exprs2}, w.t)
	}
	q2 := newQ2(src1, src2).Transform(th)
	if common != nil {
		e := &ast.Nary{Tok: tok.And, Exprs: common}
		return NewWhere(q2, e, w.t)
	}
	return q2
}

// optimize ---------------------------------------------------------

func (w *Where) optimize(mode Mode, req Require) (Cost, Cost, any) {
	w.optInit()
	if trace.WhereOpt.On() {
		trace.WhereOpt.Println(mode, req, String(w))
	}
	if w.tbl != nil && w.tbl.modeNotSupported(mode) {
		trace.WhereOpt.Println("    schema table not supported by cursor")
		return impossible, impossible, nil
	}
	if w.conflict {
		trace.WhereOpt.Println("    conflict, cost", 0)
		return 0, 0, nil
	}
	if w.tbl == nil || w.tbl.isSingleton() {
		fixcost, varcost := Optimize(w.source, mode, req)
		trace.WhereOpt.Println("    source filtering, cost", fixcost, varcost)
		return fixcost, varcost, nil
	}
	if req.use == ReqUnique {
		return w.optWhereLookup(mode, req)
	}
	// trackIndexUsage is deliberately called in optimize
	// (i.e. for each approach strategy considered)
	// to make it insensitive to the current physical index
	// and its resulting approach strategy.
	// Only tracking the chosen approach strategy e.g. in SetApproach
	// tends to lock in the current physical index.
	w.trackIndexUsage(req)
	return w.optWhereIdx(mode, req)
}

func (w *Where) trackIndexUsage(req Require) {
	if w.singleton || w.tbl.info.Size < smallTable || len(w.tbl.indexes) == 1 {
		return
	}
	nrows := int(float64(req.frac) * w.minFrac * float64(w.tbl.info.Nrows))
	if nrows <= 2 {
		return
	}
	for i, idx := range w.source.Indexes() {
		if len(req.cols) > 0 && req.SatisfiedByWithFixed(idx, w.fixed) {
			w.t.BusyAddScan(w.tbl.name, i, nrows)
			continue
		}
		isel := w.getIdxSel(idx)
		if isel != nil &&
			isel.indexRangeFrac < 1 && isel.indexRangeFrac <= 4*w.minFrac {
			w.t.BusyAddScan(w.tbl.name, i, nrows)
		}
	}
}

func (w *Where) optWhereIdx(mode Mode, req Require) (Cost, Cost, any) {
	if w.singleton {
		// here singleton == fastSingle
		// because source is a Table and Table keys are a subset of indexes
		isel := w.idxSels[0]
		cost := w.tbl.lookupCost(isel.index)
		trace.WhereOpt.Println("    singleton, use first index",
			isel.index, "cost", cost)
		return 0, cost, &whereApproach{index: isel.index, cost: cost, idxSel: isel, mode: mode}
	}
	type bestIdx struct {
		index    []string
		idxSel   *idxSel
		bloomSel *idxSel
	}
	best := newBest[bestIdx]()
	scanRank := func(isel *idxSel) (skip bool, prefix int) {
		if isel != nil {
			return isel.skipLen > 0, isel.prefixLen
		}
		return false, 0
	}
	// Near-ties are broken by structural coverage, which is more reliable
	// than small differences in estimated cost.
	// Bloom filters are probabilistic and have a build cost that only pays off
	// if the selectivity estimates are right, so they never win a near-tie
	// against a plain index plan (they must be strictly cheaper).
	// Only the main index's coverage counts, not the Bloom's.
	best.prefer = func(next, cur bestIdx) bool {
		if (next.bloomSel != nil) != (cur.bloomSel != nil) {
			return next.bloomSel == nil
		}
		nc := next.idxSel.coveredCount()
		cc := cur.idxSel.coveredCount()
		if nc != cc {
			return nc > cc
		}
		ns, np := scanRank(next.idxSel)
		cs, cp := scanRank(cur.idxSel)
		if ns != cs {
			return !ns
		}
		return np > cp
	}
	nrows, _ := w.tbl.Nrows()
	for _, idx := range w.source.Indexes() {
		if !req.SatisfiedByWithFixed(idx, w.fixed) {
			trace.WhereOpt.Println("    index", idx, "does not satisfy requirement")
			continue
		}
		varCost := w.tbl.costFor(idx, NoneReq(1.0))
		irFrac := 1.0
		ifFrac := 1.0
		df := true
		kf := false
		isel := w.getIdxSel(idx)
		if isel != nil {
			irFrac = isel.indexRangeFrac
			ifFrac = isel.indexFilterFrac
			df = isel.hasDataFilter
			kf = isel.hasIndexFilter
		}
		cost := WhereCost(nrows, float64(varCost), float64(req.frac), irFrac, ifFrac, kf, df)
		cost += Cost(req.nseeks) * w.tbl.lookupCost(idx)
		if trace.WhereOpt.On() {
			trace.WhereOpt.Println("    candidate", idx, "scanCost", varCost,
				"inFrac", float64(req.frac), "indexRangeFrac", irFrac,
				"indexFilterFrac", ifFrac, "hasDataFilter", df,
				"nseeks", req.nseeks, "cost", cost)
		}
		best.update(0, cost, bestIdx{index: idx, idxSel: isel})
		// Cursors would have to rebuild the bloom on each transaction change.
		// Group Selects may read too little to justify a full bloom build.
		if mode == CursorMode || req.use == ReqGroup {
			trace.WhereOpt.Println("    bloom not applicable to", mode, req)
			continue
		}
		for _, bloomSel := range w.idxSels {
			if slices.Equal(idx, bloomSel.index) {
				continue
			}
			fixcost, varcost := WhereCost2(nrows, float64(varCost),
				float64(req.frac), bloomSel.indexRangeFrac, bloomSel.indexFilterFrac,
				irFrac, ifFrac, w.combinedIndexFrac(isel, bloomSel), bloomSel.hasIndexFilter, kf, df)
			varcost += Cost(req.nseeks) * w.tbl.lookupCost(idx)
			if trace.WhereOpt.On() {
				trace.WhereOpt.Println("    candidate", idx,
					"bloom", bloomSel.index, "buildKeyFilter", bloomSel.hasIndexFilter,
					"bloom indexRangeFrac", bloomSel.indexRangeFrac,
					"bloom indexFilterFrac", bloomSel.indexFilterFrac,
					"cost", fixcost, varcost, "total", fixcost+varcost)
			}
			best.update(fixcost, varcost,
				bestIdx{index: idx, idxSel: isel, bloomSel: bloomSel})
		}
	}
	if best.none() {
		trace.WhereOpt.Println("    no index satisfies requirement")
		return impossible, impossible, nil
	}
	if trace.WhereOpt.On() {
		var bloom []string
		if best.data.bloomSel != nil {
			bloom = best.data.bloomSel.index
		}
		trace.WhereOpt.Println("    chosen", best.data.index, "bloom", bloom,
			"cost", best.fixcost, best.varcost, "total", best.cost())
	}
	return best.fixcost, best.varcost, &whereApproach{index: best.data.index,
		cost: best.fixcost + best.varcost, idxSel: best.data.idxSel,
		bloomSel: best.data.bloomSel, mode: mode}
}

func (w *Where) optWhereLookup(mode Mode, req Require) (Cost, Cost, any) {
	best := newBest[[]string]()
	for idxi, idx := range w.tbl.indexes {
		if w.tbl.uniqueForLookup(idxi) && indexCovered(idx, req.cols, w.fixed) {
			varcost := Cost(req.nseeks) * w.tbl.lookupCostI(idxi)
			trace.WhereOpt.Println("    lookup candidate", idx, "nseeks", req.nseeks,
				"cost", varcost)
			best.update(0, varcost, idx)
		} else {
			trace.WhereOpt.Println("    lookup index", idx, "not unique or not covered")
		}
	}
	if best.none() {
		trace.WhereOpt.Println("    no lookup index satisfies requirement")
		return impossible, impossible, nil
	}
	trace.WhereOpt.Println("    chosen lookup", best.data, "cost", best.varcost)
	return 0, best.varcost, &whereApproach{index: best.data, cost: best.varcost, mode: mode}
}

// exprFalse checks if any expressions folded to false
func (w *Where) exprFalse() bool {
	//TODO also check for always true
	for _, expr := range w.expr.Exprs {
		if c, ok := expr.(*ast.Constant); ok && c.Val == False {
			return true
		}
	}
	return false
}

func (w *Where) optInit() {
	if w.optInited == optInitYes {
		return
	}
	assert.That(w.optInited == optInitNo)
	w.optInited = optInitInProgress
	w.tbl, _ = w.source.(*Table)
	if !w.conflict && w.tbl != nil {
		if weight, _ := w.source.Nrows(); weight > 0 {
			for col := range w.colSpans {
				w.t.BusyAdd(w.tbl.Name()+"."+col, weight)
			}
		}
		w.idxSels = w.perIndex()
	}
	// detect singleton when fixed covers a key (for non-Table sources).
	// Required so we don't pick an index with extra columns
	// that sels can't cover at Lookup time
	if !w.singleton && !w.conflict && w.tbl == nil {
		if slices.ContainsFunc(w.source.Keys(), w.fixed.All) {
			w.singleton = true
		}
	}
	w.setNrows(w.calcNrows())
	if w.singleton {
		w.indexes = emptyKey
	} else {
		w.indexes = w.source.Indexes()
	}
	w.optInited = optInitYes
}

func WhereCost(nrows int, cost, inFrac, irFrac, ifFrac float64, kf, df bool) Cost {
	// Model the cost of reading via a particular index.
	// We have 3 potential filter stages:
	// 1. Index Range (irFrac)
	// 2. Index Filter (ifFrac)
	// 3. Data Filter (dataFilter)

	// this is necessary because some places e.g. LookupCost pass 0 frac
	if inFrac == 0 {
		return 0
	}

	// The full scan already includes offset iteration. Only record access
	// is reduced by index filtering; key materialization is additional.
	indexCost := float64(nrows) * whereOffsetCost
	dataCost := max(0, cost-indexCost) * ifFrac
	if kf {
		indexCost = float64(nrows) * whereKeyCost
	}
	cost = irFrac * (indexCost + dataCost)

	// data filter (df) does NOT affect cost (other than pessimism)
	// because you still have to read everything

	// apply inFrac
	if ifFrac < 1 || df {
		inFrac = wherePessimisticGuard(inFrac)
	}
	cost *= inFrac

	return int(math.Round(cost))
}

// combinedIndexFrac counts predicates shared by the two indexes only once.
func (w *Where) combinedIndexFrac(main, bloom *idxSel) float64 {
	bloomFrac := bloom.indexRangeFrac * bloom.indexFilterFrac
	if main == nil {
		return bloomFrac
	}
	pair := [2]*idxSel{main, bloom}
	if frac, ok := w.combinedFracs[pair]; ok {
		return frac
	}
	mainFrac := main.indexRangeFrac * main.indexFilterFrac
	overlap := false
	for _, col := range main.index {
		if slices.Contains(bloom.index, col) &&
			(w.colSpans[col] != nil || slices.Contains(w.unspanable, col)) {
			overlap = true
			break
		}
	}
	if !overlap {
		return damp2(bloomFrac, mainFrac)
	}
	// Keep the more selective index's probe estimate, and use column stats
	// for the remaining predicates in the union of the indexes.
	minFracSel, maxFracSel := main, bloom
	if bloomFrac < mainFrac {
		minFracSel, maxFracSel = maxFracSel, minFracSel
	}
	addsFilter := false
	for _, col := range maxFracSel.index {
		if (w.colSpans[col] != nil || slices.Contains(w.unspanable, col)) &&
			!slices.Contains(minFracSel.index, col) {
			addsFilter = true
			break
		}
	}
	if !addsFilter {
		// The more selective index already covers all predicates in both indexes.
		return min(bloomFrac, mainFrac)
	}
	combined := *minFracSel
	combined.index = set.Union(minFracSel.index, maxFracSel.index)
	combined.calcFracs(w.colFracs, w.colSpans, w.unspanable, 0)
	frac := min(bloomFrac, mainFrac, combined.indexRangeFrac*combined.indexFilterFrac)
	if w.combinedFracs == nil {
		w.combinedFracs = make(map[[2]*idxSel]float64)
	}
	w.combinedFracs[pair] = frac
	return frac
}

// WhereCost2 separates the full Bloom filter build from the second scan.
// combinedFrac is the selectivity of both indexes with shared predicates counted once.
func WhereCost2(nrows int, cost2, inFrac, irFrac1, ifFrac1, irFrac2, mainIfFrac,
	combinedFrac float64, kf1, kf2, df bool) (Cost, Cost) {
	if inFrac == 0 {
		return 0, 0
	}
	entryCost := float64(whereOffsetCost)
	if kf1 {
		entryCost = whereKeyCost
	}
	fixcost := Cost(math.Round(float64(nrows) * entryCost * irFrac1))
	nOffsets := float64(nrows) * irFrac1 * ifFrac1
	fixcost += bloomBaseCost + Cost(math.Round(bloomAddCost*nOffsets))
	ifFrac2 := 1.0
	if irFrac2 > 0 {
		ifFrac2 = combinedFrac / irFrac2
	}
	varcost := WhereCost(nrows, cost2, inFrac, irFrac2, ifFrac2, false, df)
	if ifFrac2 < 1 || df {
		inFrac = wherePessimisticGuard(inFrac)
	}
	// Has runs before the main index filter, even for offsets it rejects.
	nProbes := float64(nrows) * irFrac2 * inFrac
	if kf2 && irFrac2*mainIfFrac > 0 {
		// Estimate Bloom survivors before the main key filter, retaining
		// combined selectivity's treatment of overlapping predicates.
		bloomPassFrac := min(1.0, combinedFrac/(irFrac2*mainIfFrac))
		varcost += Cost(math.Round((whereKeyCost - whereOffsetCost) * nProbes * bloomPassFrac))
	}
	varcost += Cost(math.Round(bloomHasCost * nProbes))
	return fixcost, varcost
}

func (w *Where) getIdxSel(index []string) *idxSel {
	for _, isel := range w.idxSels {
		if slices.Equal(index, isel.index) {
			return isel
		}
	}
	return nil
}

func (w *Where) setApproach(req Require, approach any, tran QueryTran) {
	w.optimized = true
	if w.singleton {
		whereSingletonCount.Add(1)
	}
	if w.conflict {
		return
	}
	if approach == nil {
		w.source = SetApproach(w.source, req, tran)
		w.srcIndex = req.cols
		w.tbl = nil
	} else {
		w.setApproachTable(approach, req)
	}
	w.header = w.source.Header()
	w.rowCtx.Hdr = w.header
}

func (w *Where) setApproachTable(approach any, req Require) {
	ap := approach.(*whereApproach)
	if trace.WhereOpt.On() {
		var bloom []string
		if ap.bloomSel != nil {
			bloom = ap.bloomSel.index
		}
		trace.WhereOpt.Println("    setApproach", w.tbl.Name(), ap.mode, req,
			"index", ap.index, "Bloom", bloom, "cost", ap.cost)
	}
	w.tbl.SetIndex(ap.index, ap.mode)
	w.srcIndex = ap.index
	w.bloomSel = ap.bloomSel
	w.bloom = nil
	isel := ap.idxSel
	if w.bloomSel != nil {
		w.bloomCtx = ixContext{cols: w.bloomSel.index,
			encodes: w.tbl.IndexEncodes(w.bloomSel.index)}
		w.bloomFilter, _ = w.splitExpr(w.bloomSel)
		if isel == nil {
			isel = &idxSel{index: ap.index,
				encoded:      w.tbl.IndexEncodes(ap.index),
				mode:         w.tbl.schema.Indexes[w.tbl.iIndex].Mode,
				prefixRanges: []pointRange{pointRange(iface.All)}, indexRangeFrac: 1}
		}
	}
	if isel != nil {
		w.ixCtx.cols = ap.index
		w.ixCtx.encodes = w.tbl.IndexEncodes(ap.index)
		w.idxSelBase = isel
		w.idxSelActive = w.idxSelBase
		// Bloom filters have false positives, so retain their expressions.
		w.indexFilter, w.dataFilter = w.splitExpr(isel)
		w.tbl.setCost(float64(req.frac)*isel.indexRangeFrac, 0, ap.cost)
		w.idxSelPos = -1
	} else {
		w.tbl.setCost(float64(req.frac), 0, ap.cost)
	}
}

func (w *Where) splitExpr(is *idxSel) (indexFilter, dataFilter ast.Expr) {
	index := is.index
	rangeCols := is.RangeCols()

	var ie, de []ast.Expr
	for _, e := range w.expr.Exprs {
		ecols := e.Columns()
		if len(ecols) == 1 &&
			slices.Contains(rangeCols, ecols[0]) &&
			!slices.Contains(w.unspanable, ecols[0]) {
			continue // covered by index range (prefix and skip scan)
		}
		if !set.HasSubset(index, ecols) {
			de = append(de, e)
		} else {
			ie = append(ie, e)
		}
	}
	return andExpr(ie), andExpr(de)
}

// setIndexCoverage mirrors splitExpr without building the filter expressions.
// exprCols is Columns() for each w.expr.Exprs.
// It may set coveredExprs and hasIndexFilter.
func (w *Where) setIndexCoverage(is *idxSel, exprCols [][]string) {
	for ei, ecols := range exprCols {
		if len(ecols) == 1 && !slices.Contains(w.unspanable, ecols[0]) {
			if i := slices.Index(is.index, ecols[0]); i >= 0 &&
				(i < is.prefixLen ||
					(i >= is.skipStart && i < is.skipStart+is.skipLen)) {
				is.coveredExprs = append(is.coveredExprs, ei)
				continue // covered by index range
			}
		}
		if set.HasSubset(is.index, ecols) {
			is.coveredExprs = append(is.coveredExprs, ei)
			is.hasIndexFilter = true
		}
	}
}

func andExpr(exprs []ast.Expr) ast.Expr {
	if len(exprs) == 0 {
		return nil
	} else if len(exprs) == 1 {
		return exprs[0]
	}
	return &ast.Nary{Tok: tok.And, Exprs: exprs}
}

// execution --------------------------------------------------------

// MakeSuTran is injected by dbms to avoid import cycle
var MakeSuTran func(qt QueryTran) *SuTran

func (w *Where) Get(th *Thread, dir Dir) Row {
	if w.timing {
		defer w.addTime(tsc.Read())
	}
	if w.selConflict || w.eof {
		return Row{}
	}
	if w.bloomSel != nil && w.bloom == nil {
		w.buildBloom(th)
	}
	// apply the non-indexed filtering
	for {
		row := w.get(th, dir)
		if w.filter(th, row) {
			w.nOut++
			if row.Eof() {
				w.eof = true
				w.slowQueries()
				return Row{}
			}
			w.ngets++
			return row
		}
	}
}

func (w *Where) get(th *Thread, dir Dir) Row {
	if w.idxSelActive == nil {
		w.nIn++
		assert.That(w.indexFilter == nil)
		return w.source.Get(th, dir)
	}
	// loop over the prefix index ranges/points
	for {
		if w.idxSelPos != -1 && w.idxSelPos < len(w.idxSelActive.prefixRanges) &&
			w.curPtrng.isRange() {
			if row := w.getFilter(th, dir); !row.Eof() {
				w.nIn++
				return row
			}
		}
		if !w.advance(dir) {
			return Row{} // eof
		}
		if w.curPtrng.isRange() {
			if w.idxSelActive.skipLen > 0 {
				w.tbl.SelectSkipScan(iface.Range(w.curPtrng),
					iface.Range(w.idxSelActive.skipRange),
					w.idxSelActive.skipStart)
			} else {
				w.tbl.SelectRaw(w.curPtrng.Org, w.curPtrng.End)
			}
		} else { // point
			// points bypass GetFilter, so apply the indexFilter to the key here
			// (only if the key exists, otherwise it may be malformed garbage
			// from sels that the index expression cannot evaluate)
			if row := w.tbl.LookupRaw(w.curPtrng.Org); !row.Eof() &&
				(w.bloom == nil ||
					w.bloom.Has(db19.RecToOff(w.t.GetStore(), row.Get(0)))) &&
				(w.indexFilter == nil || w.ixFilter(th, w.curPtrng.Org)) {
				w.nIn++
				return row
			}
		}
	}
}

// ixFilter evaluates the indexFilter against an index key
func (w *Where) ixFilter(th *Thread, key string) bool {
	w.ixCtx.th = th
	w.ixCtx.key = key
	return w.indexFilter.Eval(&w.ixCtx) == True
}

func (w *Where) getFilter(th *Thread, dir Dir) Row {
	var filterFunc func(string, uint64) bool
	if w.indexFilter != nil {
		filterFunc = func(key string, _ uint64) bool {
			return w.ixFilter(th, key)
		}
	}
	var offFilter func(uint64) bool
	if w.bloom != nil {
		offFilter = w.bloom.Has
	}
	return w.tbl.GetFilter(dir, offFilter, filterFunc)
}

func (w *Where) buildBloom(th *Thread) {
	tbl := w.tbl.Clone()
	tbl.iter = nil // the bloom scan must not move the ordered scan's cursor
	tbl.SetIndex(w.bloomSel.index, ReadMode)
	nrows, _ := tbl.Nrows()
	sizeHint := int(math.Ceil(float64(nrows) * w.bloomSel.indexRangeFrac *
		w.bloomSel.indexFilterFrac))
	bloom := blkbloom.New(sizeHint)
	w.bloomCtx.th = th
	defer func() { w.bloomCtx.th = nil }()
	for _, pr := range w.bloomSel.prefixRanges {
		if pr.isPoint() {
			tbl.SelectRaw(pr.Org, pr.Org+"\x00")
		} else if w.bloomSel.skipLen > 0 {
			tbl.SelectSkipScan(iface.Range(pr), iface.Range(w.bloomSel.skipRange),
				w.bloomSel.skipStart)
		} else {
			tbl.SelectRaw(pr.Org, pr.End)
		}
		if w.bloomFilter == nil {
			tbl.GetFilter(Next, func(off uint64) bool {
				bloom.Add(off)
				return false // only offsets are needed, not data records
			}, nil)
			continue
		}
		tbl.GetFilter(Next, nil, func(key string, off uint64) bool {
			w.bloomCtx.key = key
			if w.bloomFilter.Eval(&w.bloomCtx) == True {
				bloom.Add(off)
			}
			return false // only offsets are needed, not data records
		})
	}
	w.bloom = bloom
}

// filter applies singleSels and the dataFilter expression
func (w *Where) filter(th *Thread, row Row) bool {
	if row.Eof() {
		return true
	}
	if w.singleSels != nil &&
		!singletonFilter(w.header, row, w.singleSels) {
		return false
	}
	if w.dataFilter == nil { // no data filter
		return true
	}
	return w.filterExpr(th, row, w.dataFilter)
}

// filterExpr evaluates expr against a data row, setting up the row context
func (w *Where) filterExpr(th *Thread, row Row, expr ast.Expr) bool {
	if w.rowCtx.Tran == nil {
		w.rowCtx.Tran = MakeSuTran(w.t)
	}
	w.rowCtx.Th = th
	w.rowCtx.Row = row
	defer func() { w.rowCtx.Th, w.rowCtx.Row = nil, Row{} }()
	return expr.Eval(&w.rowCtx) == True
}

// advance moves to the next prefix index range
func (w *Where) advance(dir Dir) bool {
	if w.idxSelPos == -1 { // rewound
		if dir == Prev {
			w.idxSelPos = len(w.idxSelActive.prefixRanges)
		}
	}
	if dir == Prev {
		w.idxSelPos--
	} else { // Next
		w.idxSelPos++
	}
	if w.idxSelPos < 0 || len(w.idxSelActive.prefixRanges) <= w.idxSelPos {
		return false // eof
	}
	w.curPtrng = w.idxSelActive.prefixRanges[w.idxSelPos]
	return true
}

func (w *Where) Rewind() {
	w.source.Rewind()
	w.idxSelPos = -1
	w.eof = false
}

func (w *Where) Select(sels Sels) {
	// fmt.Println("Where Select", cols, unpack(vals))
	w.nsels++
	w.Rewind()
	w.idxSelActive = w.idxSelBase
	w.selConflict = false
	w.singleSels = nil
	if sels == nil { // clear select
		if w.idxSelBase == nil {
			w.source.Select(nil)
		}
		return
	}
	// Note: conflict could come from any of expr, not just fixed.
	// But to evaluate that would require building a Row.
	// It should be rare.
	satisfied, conflict := w.Fixed().Match(sels)
	if conflict {
		w.selConflict = true
		return
	}
	if satisfied {
		return
	}

	if w.singleton {
		w.singleSels = sels
		return
	}

	if w.idxSelBase == nil {
		sels, _ := w.addFixedToSels(sels)
		w.source.Select(sels)
		return
	}

	var isel *idxSel
	isel, w.selConflict = w.recalcIdxSel(w.idxSelBase.index, w.idxSelBase.mode, sels)
	if w.selConflict {
		return
	}
	w.idxSelActive = isel
}

func (w *Where) Lookup(th *Thread, sels Sels) Row {
	// sels (plus fixed) specify a single source row
	w.nlooks++
	if w.Fixed().Conflicts(sels) {
		return Row{}
	}
	if w.fastSingle() || w.srcIndex == nil {
		// can't use source.Lookup because cols may not cover the source index.
		// fastSingle: source is a literal singleton (empty key).
		// srcIndex == nil: fixed covers a key (singleton detected in optInit),
		// so Optimize passed index=nil and setApproach left srcIndex nil.
		w.Rewind()
		row := getNext1(w, th)
		return lookupFilter(w.Header(), row, sels, th, w.rowCtx.Tran)
	}
	sels, cloned := w.addFixedToSels(sels)
	isels, _ := Split(cloned, sels, w.srcIndex)
	row := lookup(w.source, isels, th, w.rowCtx.Tran)
	if !w.filter(th, row) {
		row = Row{}
	}
	return row
}

// addFixedToSels adds applicable fixed to sels for the source
// since source index may include fixed columns.
// Used by Select and Lookup.
func (w *Where) addFixedToSels(sels Sels) (Sels, bool) {
	cloned := false
	sels = slices.Clip(sels)
	for _, fix := range w.fixed {
		if fix.Single() && slices.Contains(w.srcIndex, fix.col) &&
			!sels.HasCol(fix.col) {
			sels = append(sels, Sel{fix.col, fix.values[0]})
			cloned = true // because they're clipped, append will realloc
		}
	}
	return sels, cloned
}

// Split partitions sels relative to cols, returning sub-slices.
// It clones sels only if modifications are needed.
func Split(cloned bool, sels Sels, cols []string) (isels, osels Sels) {
	pivot := func(i int) bool {
		return slices.Contains(cols, sels[i].col)
	}
	swap := func(i, j int) {
		if !cloned {
			sels = slc.Clone(sels)
			cloned = true
		}
		sels[i], sels[j] = sels[j], sels[i]
	}
	i := slc.Partition(len(sels), pivot, swap)
	isels = sels[:i]
	osels = sels[i:]
	if len(isels) == 0 {
		isels = nil
	}
	if len(osels) == 0 {
		osels = nil
	}
	return
}

func singletonFilter(hdr *Header, row Row, sels Sels) bool {
	for _, sel := range sels {
		x := row.GetRaw(hdr, sel.col)
		assert.That(!PackedIsForward(x))
		if x != sel.val {
			return false
		}
	}
	return true
}

func (w *Where) slowQueries() {
	if w.slow() && trace.SlowQuery.On() {
		trace.SlowQuery.Println(w.nIn, "->", w.nOut)
		trace.Println(strategy(w, 1))
		w.nIn = 0
		w.nOut = 0
	}
}
func (w *Where) slow() bool {
	limit := 100
	if w.FirstIndex() {
		limit = 200 // reading by the first (physical) index is faster
	}
	return w.nIn > limit && w.nIn > w.nOut*limit
}

// FirstIndex returns whether the source is a table
// that is being read by its first (physical) index
func (w *Where) FirstIndex() bool {
	tbl, ok := w.source.(*Table)
	return ok && tbl.FirstIndex()
}

func (w *Where) InCount() int {
	return w.nIn
}

func (w *Where) Simple(th *Thread) []Row {
	w.singleSels = nil
	ast.Unraw(w.expr)
	w.rowCtx.Hdr = w.header
	rows := w.source.Simple(th)
	dst := 0
	for _, row := range rows {
		// Simple reads all source rows with no index restriction, so it
		// must evaluate the whole expression, not just the dataFilter
		if w.filterExpr(th, row, w.expr) {
			rows[dst] = row
			dst++
		}
	}
	return rows[:dst]
}

//-------------------------------------------------------------------

type ixContext struct {
	th      *Thread
	key     string
	cols    []string
	encodes bool
}

func (c *ixContext) GetVal(id string) Value {
	if ascii.IsUpper(id[0]) {
		return Global.GetName(c.Thread(), id)
	}
	return Unpack(c.GetRaw(id))
}

func (c *ixContext) GetRaw(id string) string {
	if !c.encodes {
		return c.key
	}
	return ixkey.Decode1(c.key, slices.Index(c.cols, id))
}

func (c *ixContext) Thread() *Thread {
	return c.th
}
