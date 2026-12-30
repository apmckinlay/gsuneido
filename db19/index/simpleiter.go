// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package index

import (
	"github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19/index/iface"
)

type OiTran interface {
	GetIndexI(table string, iIndex int) *Overlay
	GetRecord(off uint64) core.Record
	// ReadRange tracks a read of from <= key <= to
	ReadRange(table string, iIndex int, from, to Key)
	Num() int
}

// IndexIter is the interface for index iterators.
// It is implemented by OverIter and SimpleIter.
type IndexIter interface {
	Next(t OiTran)
	Prev(t OiTran)
	Cur() (string, uint64)
	CurOff() uint64
	GetRecord(t OiTran) core.Record
	Eof() bool
	HasCur() bool
	Rewind()
	Range(rng Range)
	SkipScan(prefixRng Range, suffixRng Range, skipStart int)
}

// SimpleIter is an optimized iterator for read-only use
// with a single btree (no layers/mut).
// It does not track reads and avoids unnecessary key allocations.
type SimpleIter struct {
	t     OiTran
	it    iface.Iter
	state iface.State
}

// NewSimpleIter creates an optimized iterator for read-only btree iteration.
// - the overlay must not change during iteration
// - no read tracking (e.g. read-only transaction)
func NewSimpleIter(t OiTran, ov *Overlay) IndexIter {
	bt := ov.bt
	it := bt.Iterator()
	if (ov.mut == nil || ov.mut.Len() == 0) &&
		(len(ov.layers) == 0 ||
			(len(ov.layers) == 1 && ov.layers[0].Len() == 0)) {
		return &SimpleIter{
			t:     t,
			it:    it,
			state: iface.Rewound,
		}
	}
	return nil
}

func (si *SimpleIter) Eof() bool {
	return si.state.Eof()
}

func (si *SimpleIter) HasCur() bool {
	return si.state.Within()
}

func (si *SimpleIter) Cur() (string, uint64) {
	si.checkHasCur()
	return si.it.Cur()
}

func (si *SimpleIter) CurOff() uint64 {
	si.checkHasCur()
	return si.it.Offset()
}

func (si *SimpleIter) GetRecord(t OiTran) core.Record {
	return t.GetRecord(si.CurOff())
}

func (si *SimpleIter) checkHasCur() {
	if si.state.Eof() {
		panic("SimpleIter eof")
	}
	if si.state.Rewound() {
		panic("SimpleIter rewound")
	}
}

func (si *SimpleIter) Range(rng Range) {
	si.state = iface.Rewound
	si.it.Range(rng)
}

func (si *SimpleIter) SkipScan(prefixRng Range, suffixRng Range, skipStart int) {
	si.state = iface.Rewound
	si.it.SkipScan(prefixRng, suffixRng, skipStart)
}

func (si *SimpleIter) Next(t OiTran) {
	if t.Num() != si.t.Num() {
		panic("SimpleIter tran changed")
	}
	if si.state.Eof() {
		return // stick at eof
	}
	if si.state.Rewound() {
		si.state = iface.Within
	}
	si.it.Next()
	if si.it.Eof() {
		si.state = iface.Eof
	}
}

func (si *SimpleIter) Prev(t OiTran) {
	if t.Num() != si.t.Num() {
		panic("SimpleIter tran changed")
	}
	if si.state.Eof() {
		return // stick at eof
	}
	if si.state.Rewound() {
		si.state = iface.Within
	}
	si.it.Prev()
	if si.it.Eof() {
		si.state = iface.Eof
	}
}

func (si *SimpleIter) Rewind() {
	si.it.Rewind()
	si.state = iface.Rewound
}
