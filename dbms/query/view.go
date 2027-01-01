// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
)

// View is a pass-through wrapper around a Query
// it is optionally added by parsequery
// so that format doesn't expand views.
// It should not be used when doing Transform and Optimize
// because it blocks identification of child queries.
type View struct {
	Query1
	name string
}

var _ Query = (*View)(nil)

func NewView(name string, src Query) *View {
	v := &View{name: name}
	v.source = src
	v.header = src.Header()
	v.fixed = src.Fixed()
	v.rowSiz.Set(src.rowSize())
	return v
}

// Keys, Nrows, and fastSingle are set on first use
// instead of being set by NewView (which is called while parsing)
// because they run Where.optInit, and Transform may discard that Where.

func (v *View) Keys() [][]string {
	if v.keys == nil {
		v.keys = v.source.Keys()
	}
	return v.keys
}

func (v *View) Nrows() (int, int) {
	if v.nNrows.NotSet() {
		v.setNrows(v.source.Nrows())
	}
	return v.nNrows.Get(), v.pNrows.Get()
}

func (v *View) fastSingle() bool {
	if v.fast1.NotSet() {
		v.fast1.Set(v.source.fastSingle())
	}
	return v.fast1.Get()
}

func (v *View) knowExactNrows() bool {
	return v.source.knowExactNrows()
}

func (v *View) Transform(th *Thread) Query {
	panic(assert.ShouldNotReachHere())
}

func (v *View) optimize(mode Mode, req Require) (
	Cost, Cost, any) {
	panic(assert.ShouldNotReachHere())
}

func (*Query1) setApproach(Require, any, QueryTran) {
	panic(assert.ShouldNotReachHere())
}

func (v *View) Get(th *Thread, dir Dir) Row {
	panic(assert.ShouldNotReachHere())
}

func (v *View) Select(Sels) {
	panic(assert.ShouldNotReachHere())
}

func (v *View) Lookup(*Thread, Sels) Row {
	panic(assert.ShouldNotReachHere())
}

func (v *View) String() string {
	return v.name + " /*view*/"
}

func (*View) Simple(*Thread) []Row {
	panic(assert.ShouldNotReachHere())
}
