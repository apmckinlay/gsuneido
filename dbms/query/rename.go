// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	"strings"

	"slices"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/slc"
	"github.com/apmckinlay/gsuneido/util/tsc"
)

type Rename struct {
	Query1
	from []string
	to   []string
}

func NewRename(src Query, from, to []string) *Rename {
	srcCols := src.Columns()
	checkRename(srcCols, from, to)
	r := &Rename{source: src, from: from, to: to}
	r.renameDependencies(srcCols)
	r.header = r.getHeader()
	r.rowSiz.Set(src.rowSize())
	return r
}

// Keys, Indexes, Nrows, and fastSingle are set from source on first use
// instead of being set by NewRename (which is called while parsing)
// because they run Where.optInit, and Transform may discard that Where.

func (r *Rename) Keys() [][]string {
	if r.keys == nil {
		r.keys = r.renameIndexes(r.source.Keys())
	}
	return r.keys
}

func (r *Rename) Indexes() [][]string {
	if r.indexes == nil {
		r.indexes = r.renameIndexes(r.source.Indexes())
	}
	return r.indexes
}

func (r *Rename) Nrows() (int, int) {
	if r.nNrows.NotSet() {
		r.setNrows(r.source.Nrows())
	}
	return r.nNrows.Get(), r.pNrows.Get()
}

func (r *Rename) fastSingle() bool {
	if r.fast1.NotSet() {
		r.fast1.Set(r.source.fastSingle())
	}
	return r.fast1.Get()
}

func checkRename(srcCols []string, from []string, to []string) {
	cols := slc.Clone(srcCols)
	for i, f := range from {
		j := slices.Index(cols, f)
		if j == -1 {
			panic("rename: nonexistent column: " + f)
		}
		t := to[i]
		if slices.Contains(cols, t) {
			panic("rename: column already exists: " + t)
		}
		cols[j] = t
	}
}

func (r *Rename) getHeader() *Header {
	flds := r.renameIndexes(r.source.Header().Fields)
	cols := r.renameFwd(r.source.Columns())
	return NewHeader(flds, cols)
}

func (r *Rename) renameDependencies(src []string) {
	r.from = slices.Clip(r.from)
	r.to = slices.Clip(r.to)
	for i, f := range r.from {
		deps := f + "_deps"
		if slices.Contains(src, deps) && !slices.Contains(r.from, deps) {
			r.from = append(r.from, deps)
			r.to = append(r.to, r.to[i]+"_deps")
		}
	}
}

func (r *Rename) String() string {
	sep := ""
	var sb strings.Builder
	sb.WriteString("rename ")
	for i, from := range r.from {
		sb.WriteString(sep)
		sb.WriteString(from)
		sb.WriteString(" to ")
		sb.WriteString(r.to[i])
		sep = ", "
	}
	return sb.String()
}

func (r *Rename) renameFwd(list []string) []string {
	cloned := false
	for i := range r.from {
		if j := slices.Index(list, r.from[i]); j != -1 {
			if !cloned {
				list = slc.Clone(list)
				cloned = true
			}
			list[j] = r.to[i]
		}
	}
	return list
}

func (r *Rename) renameRev(list []string) []string {
	cloned := false
	for i, v := range slices.Backward(r.to) {
		if j := slices.Index(list, v); j != -1 {
			if !cloned {
				list = slc.Clone(list)
				cloned = true
			}
			list[j] = r.from[i]
		}
	}
	return list
}

func (r *Rename) renameIndexes(idxs [][]string) [][]string {
	idxs2 := make([][]string, len(idxs))
	for i, ix := range idxs {
		idxs2[i] = r.renameFwd(ix)
	}
	return idxs2
}

func (r *Rename) Fixed() Fixed {
	if r.fixed == nil {
		r.fixed = r.source.Fixed()
		cloned := false
		for i, from := range r.from {
			for j, fxd := range r.fixed {
				if fxd.col == from {
					if !cloned {
						r.fixed = slc.Clone(r.fixed)
						cloned = true
					}
					r.fixed[j] = Fix{col: r.to[i], values: fxd.values}
					break
				}
			}
		}
		if r.fixed == nil {
			r.fixed = Fixed{}
		}
	}
	return r.fixed
}

func (r *Rename) Transform(th *Thread) Query {
	src := r.source.Transform(th)

	// remove empty Renames
	if len(r.from) == 0 {
		return src
	}
	// combine Renames
	from := r.from
	to := r.to
	if r2, ok := src.(*Rename); ok {
		from = slc.With(r2.from, from...)
		to = slc.With(r2.to, to...)
		src = r2.source
	}
	if _, ok := src.(*Nothing); ok {
		return NewNothing(r)
	}
	if len(from) == 0 {
		return src
	}
	if src != r.source {
		r = NewRename(src, from, to)
	}
	return r
}

func (r *Rename) optimize(mode Mode, req Require) (Cost, Cost, any) {
	req.cols = r.renameRev(req.cols)
	fixcost, varcost := Optimize(r.source, mode, req)
	return fixcost, varcost, nil
}

func (r *Rename) setApproach(req Require, _ any, tran QueryTran) {
	req.cols = r.renameRev(req.cols)
	r.source = SetApproach(r.source, req, tran)
	r.header = r.getHeader()
}

// execution --------------------------------------------------------

func (r *Rename) Get(th *Thread, dir Dir) Row {
	if r.timing {
		defer r.addTime(tsc.Read())
	}
	row := r.source.Get(th, dir)
	if !row.Eof() {
		r.ngets++
	}
	return row
}

func (r *Rename) Select(sels Sels) {
	r.nsels++
	r.source.Select(r.renameSels(sels))
}

func (r *Rename) Lookup(th *Thread, sels Sels) Row {
	r.nlooks++
	return r.source.Lookup(th, r.renameSels(sels))
}

func (r *Rename) Simple(th *Thread) []Row {
	return r.source.Simple(th)
}

func (r *Rename) knowExactNrows() bool {
	return r.source.knowExactNrows()
}

func (r *Rename) renameSels(sels Sels) Sels {
	cloned := false
	for i, v := range slices.Backward(r.to) {
		if j := sels.FindCol(v); j != -1 {
			if !cloned {
				sels = slc.Clone(sels)
				cloned = true
			}
			sels[j].col = r.from[i]
		}
	}
	return sels
}
