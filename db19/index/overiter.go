// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package index

import (
	"strings"

	"github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19/index/btree"
	"github.com/apmckinlay/gsuneido/db19/index/iface"
	"github.com/apmckinlay/gsuneido/db19/index/ixbuf"
	"github.com/apmckinlay/gsuneido/db19/index/ixkey"
	"github.com/apmckinlay/gsuneido/util/assert"
)

type iterT = iface.Iter

type Range = iface.Range

type Key = iface.Key

// OverIter is a Suneido style iterator
// that merges several other Suneido style iterators.
//
// OverIter also tracks read ranges for transaction conflict checking.
type OverIter struct {
	overlay *Overlay
	// ovBt and ovMut are from overlay when the iterators were created.
	// We need our own copies because commit modifies the overlay in place
	// (see Overlay.UpdateWith) and then it becomes part of the new state,
	// so a cursor can get the same overlay but with different contents.
	ovBt    *btree.T
	ovMut   *ixbuf.T
	rng     Range
	skipRng Range // suffix range for skip-scan mode
	table   string
	// We need to keep our own curKey/Off independent of the source iterators
	// because new source iterators may be returned by the callback.
	curKey string
	// curSplit is the same key as curKey, but split if it came from bt.
	// It is used to track reads, so it is not maintained when readOnly.
	curSplit Key
	// curKeyLazy means curKey is out of date
	// and must be fetched if it is needed (see needKey).
	// It is only set when the btree is the sole winner.
	curKeyLazy bool
	// readOnly means t.ReadRange is not required.
	// It also means the overlay is only fetched when rewound (see update).
	// It requires that the transaction (tranNum) does not change.
	readOnly bool
	tranNum  int
	// The btree is separate from the ixbufs because getting its key allocates,
	// whereas ixbuf keys are already strings. So we avoid bt.Key()
	// and use bt.CompareKey instead.
	bt *btree.Iterator
	// ixs are the iterators for the non-empty layers, plus mut (last) if there is one
	ixs    []ixIter
	iIndex int
	curOff uint64
	// btFresh means bt was created by newIters and has not been positioned yet
	btFresh bool
	// btCur means bt is positioned on the current key.
	btCur   bool
	state   iface.State
	lastDir dir
	// fastIdx is the sole iterator on the current key, from the last minIter/maxIter.
	// It is either an index in ixs, or fastBt, or fastNone
	// if there is no fast path e.g. because multiple iterators had the current key.
	fastIdx int
	// ixSecond is the next key (in the lastDir direction)
	// from the ixbufs other than fastIdx. It does not include the btree.
	// It is used by the fast path to detect when re-merging is needed.
	ixSecond string
	// number of leading fields treated as prefix in skip-scan mode
	skipStart int
}

type ixIter struct {
	*ixbuf.Iterator
	ib *ixbuf.T
	// fresh means it was created by newIters and has not been positioned yet
	fresh bool
}

const (
	fastNone = -1
	fastBt   = -2
)

type dir int8

const (
	next dir = +1
	prev dir = -1
)

func NewOverIter(table string, iIndex int) *OverIter {
	return &OverIter{table: table, iIndex: iIndex, rng: iface.All, fastIdx: fastNone}
}

// NewReadOverIter returns an OverIter for a single read-only transaction.
// It does not track reads, and it only gets the overlay when rewound.
// Do not use it for cursors since they change transactions.
func NewReadOverIter(t OiTran, table string, iIndex int) *OverIter {
	oi := NewOverIter(table, iIndex)
	oi.readOnly = true
	oi.tranNum = t.Num()
	return oi
}

func (oi *OverIter) checkTran(t OiTran) {
	if oi.readOnly && t.Num() != oi.tranNum {
		panic("OverIter read-only tran changed")
	}
}

func (oi *OverIter) Eof() bool {
	return oi.state.Eof()
}

func (oi *OverIter) HasCur() bool {
	return oi.state.Within()
}

func (oi *OverIter) Cur() (string, uint64) {
	oi.checkHasCur()
	oi.needKey()
	return oi.curKey, oi.curOff
}

// needKey ensures that curKey is up to date, for code that uses curKey.
// When readOnly, it gets the key from the btree iterator, so it only works
// while that iterator is still positioned on the current item,
// i.e. not after the source iterators have been moved or replaced.
func (oi *OverIter) needKey() {
	if oi.curKeyLazy {
		if oi.readOnly {
			oi.curKey = oi.bt.Key()
		} else {
			oi.curKey = oi.curSplit.String()
		}
		oi.curKeyLazy = false
	}
}

func (oi *OverIter) CurOff() uint64 {
	oi.checkHasCur()
	return oi.curOff
}

func (oi *OverIter) GetRecord(t OiTran) core.Record {
	return t.GetRecord(oi.CurOff())
}

func (oi *OverIter) checkHasCur() {
	if oi.state.Eof() {
		panic("OverIter Cur eof")
	}
	if oi.state.Rewound() {
		panic("OverIter Cur rewound")
	}
	if oi.curOff&ixbuf.Delete != 0 {
		panic("OverIter Cur deleted")
	}
}

func (oi *OverIter) Range(rng Range) {
	oi.rng = rng
	oi.skipStart = 0
	oi.state = iface.Rewound
	oi.curKeyLazy = false
	oi.all(func(it iterT) { it.Range(rng) })
}

// SkipScan enables skip-scan mode.
// prefixRng restricts visited prefix groups; iface.All means unrestricted.
// suffixRng applies to suffix fields (excluding prefix fields).
func (oi *OverIter) SkipScan(prefixRng Range, suffixRng Range, skipStart int) {
	assert.That(skipStart > 0)
	oi.rng = prefixRng
	oi.skipRng = suffixRng
	oi.skipStart = skipStart
	oi.state = iface.Rewound
	oi.curKeyLazy = false
	oi.all(func(it iterT) { it.SkipScan(prefixRng, suffixRng, skipStart) })
}

// Next -------------------------------------------------------------

func (oi *OverIter) Next(t OiTran) {
	// NOTE: keep this code in sync with Prev
	oi.checkTran(t)
	if oi.state.Eof() {
		return // stick at eof
	}
	prevKey := oi.curSplit

	modified := oi.update(t)
	if oi.state.Rewound() {
		oi.all(iterT.Next)
		oi.notFresh()
		oi.state = iface.Within
		prevKey = iface.WholeKey(oi.rng.Org)
	} else if !oi.canFast(modified, next) {
		oi.modNext()
	} else if oi.fastNext() {
		oi.read(t, prevKey, oi.curSplit)
		return
	}
	// else fastNext has advanced the only iterator that was on the current key
	if oi.minIter() {
		oi.read(t, prevKey, oi.curSplit)
	} else {
		oi.state = iface.Eof
		oi.read(t, prevKey, iface.WholeKey(oi.rng.End))
	}
	oi.lastDir = next
}

// update gets the current overlay and returns true if it changed.
func (oi *OverIter) update(t OiTran) bool {
	if oi.readOnly && !oi.state.Rewound() {
		// GetIndexI is a significant part of the time for Next and Prev.
		// The overlay for a read-only transaction only changes with Asof,
		// which will take effect after the next Rewind or Range.
		return false
	}
	ov := t.GetIndexI(oi.table, oi.iIndex)
	// commit sets mut to nil, so checking it detects UpdateWith
	if ov == oi.overlay && ov.mut == oi.ovMut {
		return false
	}
	oi.needKey()
	oi.newIters(ov)
	return true
}

// newIters sets up the iterators for a new overlay.
// It keeps existing iterators (and their positions) for sources that are the same.
// i.e. for cursors, the btree only changes when there is a persist.
func (oi *OverIter) newIters(ov *Overlay) {
	if oi.bt == nil || oi.ovBt != ov.bt {
		oi.bt = ov.bt.Iterator().(*btree.Iterator)
		oi.setRange(oi.bt)
		oi.btFresh = true
	}
	prev := oi.ixs
	ixs := make([]ixIter, 0, 1+len(ov.layers))
	add := func(ib *ixbuf.T) {
		for i := range prev {
			if prev[i].ib == ib && !prev[i].Modified() {
				ixs = append(ixs, prev[i])
				prev = prev[i+1:]
				return
			}
		}
		it := ib.Iterator().(*ixbuf.Iterator)
		oi.setRange(it)
		ixs = append(ixs, ixIter{Iterator: it, ib: ib, fresh: true})
	}
	for _, ib := range ov.layers {
		if ib.Len() > 0 { // layers are immutable so empty ones will stay empty
			add(ib)
		}
	}
	if ov.mut != nil {
		add(ov.mut)
	}
	oi.ixs = ixs
	oi.overlay, oi.ovBt, oi.ovMut = ov, ov.bt, ov.mut
}

func (oi *OverIter) setRange(it iterT) {
	if oi.skipStart != 0 {
		it.SkipScan(oi.rng, oi.skipRng, oi.skipStart)
	} else {
		it.Range(oi.rng)
	}
}

func (oi *OverIter) notFresh() {
	oi.btFresh = false
	for i := range oi.ixs {
		oi.ixs[i].fresh = false
	}
}

func (oi *OverIter) canFast(modified bool, d dir) bool {
	return !modified &&
		oi.lastDir == d &&
		oi.fastIdx != fastNone &&
		(len(oi.ixs) == 0 || !oi.ixs[len(oi.ixs)-1].Modified())
}

func (oi *OverIter) all(fn func(it iterT)) {
	if oi.bt != nil {
		fn(oi.bt)
	}
	for i := range oi.ixs {
		fn(oi.ixs[i].Iterator)
	}
}

// setBt makes the btree the sole winner
func (oi *OverIter) setBt() {
	oi.btCur = true
	oi.fastIdx = fastBt
	oi.curOff = oi.bt.Offset()
	if !oi.readOnly {
		oi.curSplit = oi.bt.SplitKey()
	}
	oi.curKeyLazy = true
}

// setKey sets the current key and offset, other than for setBt
func (oi *OverIter) setKey(key string, off uint64) {
	oi.curKey, oi.curOff = key, off
	oi.curSplit = iface.WholeKey(key)
	oi.curKeyLazy = false
}

func (oi *OverIter) read(t OiTran, from, to Key) {
	if !oi.readOnly {
		t.ReadRange(oi.table, oi.iIndex, from, to)
	}
}

// fastNext advances the iterator that is the sole one on the current key.
// It returns true if that iterator is still the sole winner,
// in which case a full merge is not needed.
//
// It does not need to handle Delete or Update because they must have a companion
// in another iterator, which means a tie, which is not a sole winner.
func (oi *OverIter) fastNext() bool {
	if oi.fastIdx == fastBt {
		oi.bt.Next()
		if oi.bt.Eof() || oi.bt.CompareKey(oi.ixSecond) >= 0 {
			return false
		}
		oi.setBt()
		return true
	}
	it := oi.ixs[oi.fastIdx].Iterator
	it.Next()
	key, off := it.Cur()
	if it.Eof() || key >= oi.ixSecond ||
		(!oi.bt.Eof() && oi.bt.CompareKey(key) <= 0) {
		return false
	}
	oi.setKey(key, off)
	return true
}

func (oi *OverIter) modNext() {
	// NOTE: keep this code in sync with modPrev
	oi.needKey() // before moving bt
	if oi.btFresh {
		oi.btFresh = false
		oi.bt.Seek(oi.curKey)
		if !oi.bt.Eof() && oi.bt.CompareKey(oi.curKey) <= 0 {
			oi.bt.Next()
		}
	} else if oi.lastDir != next {
		if oi.bt.Eof() {
			oi.bt.Rewind()
		}
		oi.bt.Next()
	} else if oi.btCur {
		oi.bt.Next()
	}
	for i := range oi.ixs {
		it := &oi.ixs[i]
		modified := it.Modified()
		if modified && i != len(oi.ixs)-1 {
			panic("OverIter modNext modified not last")
		}
		if it.fresh || modified {
			it.fresh = false
			it.Seek(oi.curKey)
			if it.Key() <= oi.curKey {
				it.Next()
			}
		} else if oi.lastDir != next {
			if it.Eof() {
				it.Rewind()
			}
			it.Next()
		} else if it.Key() == oi.curKey {
			it.Next()
		}
	}
}

// minIter finds the minimum current key and its most recent operation.
// It returns false if all the iterators are eof.
// It sets curKey, curOff, btCur, and the fast path fields.
func (oi *OverIter) minIter() bool {
	// NOTE: keep this code in sync with maxIter
	oi.curKeyLazy = false
	for {
		// first the ixbufs since their keys do not require allocation
		win := fastNone
		sole := true
		keyMin := ixkey.Max
		second := ixkey.Max
		var result uint64
		for i := range oi.ixs {
			it := oi.ixs[i].Iterator
			if it.Eof() {
				continue
			}
			key, off := it.Cur()
			if win == fastNone || key < keyMin {
				second = keyMin
				keyMin, result = key, off
				win = i
				sole = true
			} else if key == keyMin {
				result = off // later layers override
				sole = false
			} else if key < second {
				second = key
			}
		}

		// then compare the btree
		oi.btCur = false
		if !oi.bt.Eof() {
			cmp := -1
			if win != fastNone {
				cmp = oi.bt.CompareKey(keyMin)
			}
			if cmp < 0 {
				oi.ixSecond = keyMin
				oi.setBt()
				return true
			}
			oi.btCur = cmp == 0
		}
		if win == fastNone {
			oi.fastIdx = fastNone
			oi.setKey("", 0)
			return false
		}
		if result&ixbuf.Delete == 0 {
			oi.fastIdx = fastNone
			if sole && !oi.btCur {
				oi.fastIdx = win
				oi.ixSecond = second
			}
			oi.setKey(keyMin, result&^ixbuf.Update)
			return true
		}

		// skip this deleted key
		if oi.btCur {
			oi.bt.Next()
		}
		for i := range oi.ixs {
			it := oi.ixs[i].Iterator
			if !it.Eof() && it.Key() == keyMin {
				it.Next()
			}
		}
	}
}

// Prev -------------------------------------------------------------

func (oi *OverIter) Prev(t OiTran) {
	// NOTE: keep this code in sync with Next
	oi.checkTran(t)
	if oi.state.Eof() {
		return // stick at eof
	}
	prevKey := oi.curSplit

	modified := oi.update(t)
	if oi.state.Rewound() {
		oi.all(iterT.Prev)
		oi.notFresh()
		oi.state = iface.Within
		prevKey = iface.WholeKey(oi.rng.End)
	} else if !oi.canFast(modified, prev) {
		oi.modPrev()
	} else if oi.fastPrev() {
		oi.read(t, oi.curSplit, prevKey)
		return
	}
	// else fastPrev has advanced the only iterator that was on the current key
	if oi.maxIter() {
		oi.read(t, oi.curSplit, prevKey)
	} else {
		oi.state = iface.Eof
		oi.read(t, iface.WholeKey(oi.rng.Org), prevKey)
	}
	oi.lastDir = prev
}

// fastPrev advances the iterator that is the sole one on the current key.
// It returns true if that iterator is still the sole winner,
// in which case a full merge is not needed.
//
// It does not need to handle Delete or Update because they must have a companion
// in another iterator, which means a tie, which is not a sole winner.
func (oi *OverIter) fastPrev() bool {
	if oi.fastIdx == fastBt {
		oi.bt.Prev()
		if oi.bt.Eof() || oi.bt.CompareKey(oi.ixSecond) <= 0 {
			return false
		}
		oi.setBt()
		return true
	}
	it := oi.ixs[oi.fastIdx].Iterator
	it.Prev()
	key, off := it.Cur()
	if it.Eof() || key <= oi.ixSecond ||
		(!oi.bt.Eof() && oi.bt.CompareKey(key) >= 0) {
		return false
	}
	oi.setKey(key, off)
	return true
}

func (oi *OverIter) modPrev() {
	// NOTE: keep this code in sync with modNext
	oi.needKey() // before moving bt
	if oi.btFresh {
		oi.btFresh = false
		oi.bt.Seek(oi.curKey) // finds first key >= curKey
		// Seek eof means all keys < curKey; rewind to position at last key
		if oi.bt.Eof() {
			oi.bt.Rewind()
			oi.bt.Prev()
		}
		if !oi.bt.Eof() && oi.bt.CompareKey(oi.curKey) >= 0 {
			oi.bt.Prev()
		}
	} else if oi.lastDir != prev {
		if oi.bt.Eof() {
			oi.bt.Rewind()
		}
		oi.bt.Prev()
	} else if oi.btCur {
		oi.bt.Prev()
	}
	for i := range oi.ixs {
		it := &oi.ixs[i]
		modified := it.Modified()
		if modified && i != len(oi.ixs)-1 {
			panic("OverIter modPrev modified not last")
		}
		if it.fresh || modified {
			it.fresh = false
			it.Seek(oi.curKey) // finds first key >= curKey
			// Seek eof means all keys < curKey; rewind to position at last key
			if it.Eof() {
				it.Rewind()
			}
			if it.Key() >= oi.curKey {
				it.Prev()
			}
		} else if oi.lastDir != prev {
			if it.Eof() {
				it.Rewind()
			}
			it.Prev()
		} else if it.Key() == oi.curKey {
			it.Prev()
		}
	}
}

// maxIter finds the maximum current key and its most recent operation.
// It returns false if all the iterators are eof.
// It sets curKey, curOff, btCur, and the fast path fields.
func (oi *OverIter) maxIter() bool {
	// NOTE: keep this code in sync with minIter
	oi.curKeyLazy = false
	for {
		// first the ixbufs since their keys do not require allocation
		win := fastNone
		sole := true
		keyMax := ixkey.Min
		second := ixkey.Min
		var result uint64
		for i := range oi.ixs {
			it := oi.ixs[i].Iterator
			if it.Eof() {
				continue
			}
			key, off := it.Cur()
			if win == fastNone || key > keyMax {
				second = keyMax
				keyMax, result = key, off
				win = i
				sole = true
			} else if key == keyMax {
				result = off // later layers override
				sole = false
			} else if key > second {
				second = key
			}
		}

		// then compare the btree
		oi.btCur = false
		if !oi.bt.Eof() {
			cmp := +1
			if win != fastNone {
				cmp = oi.bt.CompareKey(keyMax)
			}
			if cmp > 0 {
				oi.ixSecond = keyMax
				oi.setBt()
				return true
			}
			oi.btCur = cmp == 0
		}
		if win == fastNone {
			oi.fastIdx = fastNone
			oi.setKey("", 0)
			return false
		}
		if result&ixbuf.Delete == 0 {
			oi.fastIdx = fastNone
			if sole && !oi.btCur {
				oi.fastIdx = win
				oi.ixSecond = second
			}
			oi.setKey(keyMax, result&^ixbuf.Update)
			return true
		}

		// skip this deleted key
		if oi.btCur {
			oi.bt.Prev()
		}
		for i := range oi.ixs {
			it := oi.ixs[i].Iterator
			if !it.Eof() && it.Key() == keyMax {
				it.Prev()
			}
		}
	}
}

func (oi *OverIter) Rewind() {
	oi.all(iterT.Rewind)
	oi.state = iface.Rewound
	oi.setKey("", 0)
	oi.fastIdx = fastNone
}

func (oi *OverIter) String() string {
	var sb strings.Builder
	oi.needKey()
	sb.WriteString("OverIter ")
	sb.WriteString(oi.state.String())
	sb.WriteString(" ")
	sb.WriteString(oi.curKey)
	sb.WriteString(ixbuf.OffString(oi.curOff))
	sb.WriteString(" :")
	oi.all(func(it iterT) {
		if it.Eof() {
			sb.WriteString(" eof")
		} else {
			key, off := it.Cur()
			sb.WriteString(" ")
			sb.WriteString(key)
			sb.WriteString(ixbuf.OffString(off))
		}
	})
	return sb.String()
}

func (oi *OverIter) Check() {
	if !oi.HasCur() {
		return
	}
	curKey, curOff := oi.Cur()
	off := uint64(0)
	oi.all(func(it iterT) {
		if it.HasCur() {
			itkey, itoff := it.Cur()
			if itkey == curKey {
				if off == 0 {
					off = itoff
				} else {
					off, _ = ixbuf.Combine(off, itoff)
				}
			}
		}
	})
	if off != curOff {
		panic("OverIter Check: offset mismatch")
	}
}
