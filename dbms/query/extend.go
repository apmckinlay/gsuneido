// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	"slices"
	"strings"

	"github.com/apmckinlay/gsuneido/compile/ast"
	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/set"
	"github.com/apmckinlay/gsuneido/util/slc"
	"github.com/apmckinlay/gsuneido/util/str"
	"github.com/apmckinlay/gsuneido/util/tsc"
)

type Extend struct {
	Query1
	t        QueryTran
	ctx      ast.RowContext
	cols     []string
	exprs    []ast.Expr
	exprCols []string // columns used in exprs
	physical []string // cols with exprs
	sels     Sels
	srcFlds  []string
	// fwd maps extend expr index -> PackForward + name, for exprs that are
	// bare identifiers referencing a non-physical column (a forward ref).
	// Stored lazily instead of evaluating; resolved on read by GetVal/GetRawVal.
	fwd      map[int]string
	hasExprs bool
	conflict bool
}

func NewExtend(src Query, cols []string, exprs []ast.Expr) *Extend {
	e := &Extend{source: src, cols: cols, exprs: exprs}
	e.checkDependencies()
	srcCols := e.source.Columns()
	if !set.Disjoint(e.cols, srcCols) {
		panic("extend: column(s) already exist")
	}
	var exprCols []string
	for _, expr := range e.exprs {
		if expr != nil {
			e.hasExprs = true
			exprCols = set.Union(exprCols, expr.Columns())
		}
	}
	e.exprCols = exprCols
	e.physical = e.getPhysical()
	e.header = e.getHeader()
	e.srcFlds = src.Header().Physical()
	e.rowSiz.Set(e.getRowSize())

	for i, expr := range e.exprs {
		if c, ok := expr.(*ast.Constant); ok {
			c.Packed = Pack(c.Val.(Packable))
		}
		if id, ok := expr.(*ast.Ident); ok && !e.header.HasField(id.Name) {
			assert.That(id.Name != e.cols[i])
			// id is a forward ref to a non-physical column;
			// store a lazy PackForward + name rather than evaluating.
			if e.fwd == nil {
				e.fwd = make(map[int]string)
			}
			e.fwd[i] = PackForwardTo(id.Name)
			// fmt.Println("Extend: forward", e.cols[i], "=", id)
		}
	}
	return e
}

// Keys, Indexes, Nrows, and fastSingle are set from source on first use
// instead of being set by NewExtend (which is called while parsing)
// because they run Where.optInit, and Transform may discard that Where.

func (e *Extend) Keys() [][]string {
	if e.keys == nil {
		e.keys = e.source.Keys()
	}
	return e.keys
}

func (e *Extend) Indexes() [][]string {
	if e.indexes == nil {
		e.indexes = e.source.Indexes()
	}
	return e.indexes
}

func (e *Extend) Nrows() (int, int) {
	if e.nNrows.NotSet() {
		e.setNrows(e.source.Nrows())
	}
	return e.nNrows.Get(), e.pNrows.Get()
}

func (e *Extend) fastSingle() bool {
	if e.fast1.NotSet() {
		e.fast1.Set(e.source.fastSingle())
	}
	return e.fast1.Get()
}

func (e *Extend) checkDependencies() {
	avail := slc.Clone(e.source.Columns())
	for i := range e.cols {
		if e.exprs[i] != nil {
			ecols := e.exprs[i].Columns()
			if !set.HasSubset(avail, ecols) {
				panic("extend: invalid column(s) in expressions: " +
					str.Join(", ", set.Difference(ecols, avail)))
			}
		}
		avail = append(avail, e.cols[i])
	}
}

func (e *Extend) getPhysical() []string {
	if !e.hasExprs {
		return nil
	}
	physical := make([]string, 0, len(e.cols))
	for i, col := range e.cols {
		if e.exprs[i] != nil {
			physical = append(physical, col)
		}
	}
	return physical
}

func (e *Extend) getHeader() *Header {
	srchdr := e.source.Header()
	cols := append(srchdr.Columns, e.cols...)
	flds := srchdr.Fields
	if e.physical != nil {
		flds = append(flds, e.physical)
	}
	return NewHeader(flds, cols)
}

func (e *Extend) SetTran(t QueryTran) {
	e.t = t
	e.source.SetTran(t)
	e.ctx.Tran = nil
}

func (e *Extend) String() string {
	var sb strings.Builder
	sb.WriteString("extend ")
	sep := ""
	for i, c := range e.cols {
		sb.WriteString(sep)
		sb.WriteString(c)
		sep = ", "
		if e.exprs[i] != nil {
			sb.WriteString(" = ")
			sb.WriteString(e.exprs[i].Echo())
		}
	}
	return sb.String()
}

func (e *Extend) getRowSize() int {
	return e.source.rowSize() + len(e.cols)*16 // ???
}

func (e *Extend) Transform(th *Thread) Query {
	src := e.source.Transform(th)
	// remove empty Extends
	if len(e.cols) == 0 {
		return src
	}
	if _, ok := src.(*Nothing); ok {
		return NewNothing(e)
	}
	cols := e.cols
	exprs := e.exprs
	// combine Extends
	if e2, ok := src.(*Extend); ok {
		src = e2.source
		cols = slc.With(e2.cols, cols...)
		exprs = slc.With(e2.exprs, exprs...)
	}
	// Fold after combining, so constants from the source extend are used.
	// A Where above this transforms its source first,
	// so the where and the extend will use the same values.
	folded := foldExtend(th, src.Columns(), cols, exprs)
	if src == e.source && slices.Equal(folded, exprs) {
		return e
	}
	return NewExtend(src, cols, folded)
}

// foldExtend folds the expressions in order,
// replacing references to earlier columns that are constant,
// because that is what Where transformExtend will do.
func foldExtend(th *Thread, srcCols, cols []string, exprs []ast.Expr) []ast.Expr {
	allCols := slc.With(srcCols, cols...)
	folded := make([]ast.Expr, len(exprs))
	var constCols []string
	var consts []ast.Expr
	for i, expr := range exprs {
		expr = replaceExpr(expr, constCols, consts, false)
		folded[i] = foldExpr(th, expr, allCols)
		if c, ok := folded[i].(*ast.Constant); ok {
			constCols = append(constCols, cols[i])
			consts = append(consts, c)
		}
	}
	return folded
}

// hasRules is used by Project transformExtend
func (e *Extend) hasRules() bool {
	for _, e := range e.exprs {
		if e == nil {
			return true
		}
	}
	return false
}

func (e *Extend) needRule(cols []string) bool {
	return slices.ContainsFunc(cols, e.needRule2)
}

func (e *Extend) needRule2(col string) bool {
	i := slices.Index(e.cols, col)
	if i == -1 {
		return false // fld is not a result of extend
	}
	if e.exprs[i] == nil {
		return true // direct dependency
	}
	exprdeps := e.exprs[i].Columns()
	return e.needRule(exprdeps) // recursive
}

func (e *Extend) Fixed() Fixed {
	if e.fixed == nil {
		e.fixed = append(Fixed{}, e.source.Fixed()...) // non-nil copy
		for i := range len(e.cols) {
			if expr := e.exprs[i]; expr != nil {
				switch expr := expr.(type) {
				case *ast.Constant: // col = <Constant>
					e.fixed = append(e.fixed, NewFix(e.cols[i], expr.Val))
				case *ast.Ident: // col = <Ident>
					if v := e.fixed.Get(expr.Name); v != nil {
						e.fixed = append(e.fixed, Fix{col: e.cols[i], values: v})
					}
				}
			}
		}
	}
	return e.fixed
}

func (e *Extend) optimize(mode Mode, req Require) (Cost, Cost, any) {
	if !set.Disjoint(req.cols, e.cols) {
		if req.use != ReqUnique {
			return impossible, impossible, nil
		}
		// Extend.Lookup handles extend-column sels via splitSelect + filter,
		// so strip them before passing to the source.
		srcCols := set.Difference(req.cols, e.cols)
		if len(srcCols) == 0 && !e.source.fastSingle() {
			// can't do a keyed Lookup solely on derived columns
			return impossible, impossible, nil
		}
		req = UniqueReq(srcCols, req.nseeks)
	}
	fixcost, varcost := Optimize(e.source, mode, req)
	return fixcost, varcost, nil
}

func (e *Extend) setApproach(req Require, _ any, tran QueryTran) {
	if !set.Disjoint(req.cols, e.cols) {
		req = UniqueReq(set.Difference(req.cols, e.cols), req.nseeks)
	}
	e.source = SetApproach(e.source, req, tran)
	e.header = e.getHeader()
	e.ctx.Hdr = e.header
}

// execution --------------------------------------------------------

func (e *Extend) Get(th *Thread, dir Dir) Row {
	if e.timing {
		defer e.addTime(tsc.Read())
	}
	if e.conflict {
		return Row{}
	}
	for {
		row := e.source.Get(th, dir)
		if row.Eof() {
			return Row{}
		}
		if !e.hasExprs {
			e.ngets++
			return row
		}
		rec := e.extendRow(th, row)
		if e.filter(rec, th, row) {
			e.ngets++
			return row.With(rec)
		}
	}
}

func (e *Extend) extendRow(th *Thread, row Row) Record {
	e.ctx.Th = th
	defer func() { e.ctx.Th = nil }()
	if e.ctx.Tran == nil {
		e.ctx.Tran = MakeSuTran(e.t)
	}
	var rb RecordBuilder
	for i, expr := range e.exprs {
		if expr != nil {
			if c, ok := expr.(*ast.Constant); ok {
				rb.AddRaw(c.Packed)
			} else if f, ok := ast.IsField(expr, e.srcFlds); ok {
				fld := f
				rb.AddRaw(row.GetRawVal(e.header, fld, e.ctx.Th, e.ctx.Tran))
			} else if f, ok := e.fwd[i]; ok {
				// emit the PackForward + name marker; resolved on read
				rb.AddRaw(f)
			} else {
				// incrementally build record so extends can see previous ones
				e.ctx.Row = row.With(rb.Build())
				val := expr.Eval(&e.ctx)
				rb.Add(val.(Packable))
			}
		}
	}
	return rb.Trim().Build()
}

// filter checks e.sels (from Select or Lookup splitSelect)
// against the extend record and source row.
// It tries a fast indexed read on physical cols first;
// if the col is non-physical or its value is a PackForward marker
// it falls back to GetRawVal which resolves rules and follows forwards.
func (e *Extend) filter(rec Record, th *Thread, row Row) bool {
	var extrow Row
	for _, sel := range e.sels {
		j := slices.Index(e.physical, sel.col)
		var x string
		if j >= 0 {
			x = rec.GetRaw(j)
		}
		if j == -1 || PackedIsForward(x) {
			if extrow.Len() == 0 {
				extrow = row.With(rec)
			}
			x = extrow.GetRawVal(e.header, sel.col, th, e.ctx.Tran)
		}
		if x != sel.val {
			return false
		}
	}
	return true
}

func (e *Extend) Select(sels Sels) {
	// fmt.Println("Extend Select", cols, unpack(vals))
	e.nsels++
	e.conflict = false
	e.sels = nil
	if sels == nil {
		e.source.Select(nil) // clear select
		return
	}
	satisfied, conflict := e.Fixed().Match(sels)
	if conflict {
		e.conflict = true
	} else if satisfied {
		e.source.Select(nil) // clear select
	} else {
		e.source.Select(e.splitSelect(sels))
	}
}

func (e *Extend) Lookup(th *Thread, sels Sels) Row {
	e.nlooks++
	if e.Fixed().Conflicts(sels) {
		return Row{}
	}
	defer func() {
		e.sels = nil
	}()
	srcsels := e.splitSelect(sels)
	row := e.source.Lookup(th, srcsels)
	if row.Eof() {
		return Row{}
	}
	if !e.hasExprs {
		return row
	}
	rec := e.extendRow(th, row)
	return row.With(rec)
}

func (e *Extend) splitSelect(sels Sels) Sels {
	var esels, srcsels Sels
	for _, sel := range sels {
		if slices.Contains(e.cols, sel.col) {
			esels = append(esels, sel)
		} else {
			srcsels = append(srcsels, sel)
		}
	}
	e.sels = esels
	return srcsels
}

func (e *Extend) Simple(th *Thread) []Row {
	e.header = e.getHeader()
	e.ctx.Hdr = e.header
	rows := e.source.Simple(th)
	if e.hasExprs {
		for i, row := range rows {
			rows[i] = row.With(e.extendRow(th, row))
		}
	}
	return rows
}

func (e *Extend) knowExactNrows() bool {
	return e.source.knowExactNrows()
}
