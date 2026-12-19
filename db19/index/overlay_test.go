// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package index

import (
	"fmt"
	"math/rand"
	"sort"
	"testing"

	"github.com/apmckinlay/gsuneido/db19/index/btree"
	"github.com/apmckinlay/gsuneido/db19/index/ixbuf"
	"github.com/apmckinlay/gsuneido/db19/index/ixkey"
	"github.com/apmckinlay/gsuneido/db19/index/testdata"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/str"
)

func TestOverlay(*testing.T) {
	var data []string
	bt := btree.CreateBtree(stor.HeapStor(8192))
	defer btree.SetSplit(btree.SetSplit(5))
	mut := &ixbuf.T{}
	u := &ixbuf.T{}
	ov := &Overlay{bt: bt, layers: []*ixbuf.T{u}, mut: mut}
	checkIter(data, ov)

	const n = 100
	randKey := str.UniqueRandom(3, 7)

	data = insert(data, n, randKey, mut)
	checkIter(data, ov)

	data = insert(data, n, randKey, u)
	checkIter(data, ov)

	for range n / 2 {
		j := rand.Intn(len(data))
		if data[j] != "" {
			ov.Delete(data[j], key2off(data[j]))
			data[j] = ""
		}
	}
	checkIter(data, ov)
}

func insert(data []string, n int, randKey func() string, dest *ixbuf.T) []string {
	for range n {
		key := randKey()
		off := key2off(key)
		data = append(data, key)
		dest.Insert(key, off)
	}
	return data
}

func key2off(key string) uint64 {
	off := uint64(0)
	for _, c := range key {
		off = off<<8 + uint64(c)
	}
	assert.That(off>>62 == 0)
	return off
}

func checkIter(data []string, ov *Overlay) {
	sort.Strings(data)
	it := NewOverIter("", 0)
	tran := &testTran{getIndex: func() *Overlay { return ov }}
	for _, k := range data {
		if k == "" {
			continue
		}
		it.Next(tran)
		assert.False(it.Eof())
		k2, o2 := it.Cur()
		assert.This(k2).Is(k)
		assert.This(o2).Is(key2off(k))
	}
	it.Next(tran)
	assert.True(it.Eof())
}

func TestOverlayBug(*testing.T) {
	d := testdata.New()
	const n = 100

	st := stor.HeapStor(8192)
	st.Alloc(1)
	defer btree.SetSplit(btree.SetSplit(5))
	bt := btree.CreateBtree(st)
	ov := &Overlay{bt: bt}
	checkOver(d, ov)

	u := &ixbuf.T{}
	insertTestData(d, n, u)
	ov = &Overlay{bt: bt, layers: []*ixbuf.T{u}}
	checkOver(d, ov)

	ov = &Overlay{bt: bt.MergeAndSave(u.Iter()), layers: []*ixbuf.T{}}
	checkOver(d, ov)
}

func insertTestData(dat *testdata.T, n int, dest *ixbuf.T) {
	for range n {
		dest.Insert(dat.Gen())
	}
}

func checkOver(d *testdata.T, ov *Overlay) {
	t := &testTran{getIndex: func() *Overlay { return ov }}
	sort.Strings(d.Keys)
	i := 0
	it := NewOverIter("", 0)
	for it.Next(t); !it.Eof(); it.Next(t) {
		k, o := it.Cur()
		assert.This(k).Is(d.Keys[i])
		assert.This(d.O2k[o]).Is(d.Keys[i])
		i++
	}
	assert.This(i).Is(len(d.Keys))
}

func TestOverlayMerge(t *testing.T) {
	randKey := str.UniqueRandomOf(3, 10, "abcdef")
	var data []string
	randIxbuf := func() *ixbuf.T {
		const n = 300
		mut := &ixbuf.T{}
		for range n {
			key := randKey()
			off := uint64(len(data))
			data = append(data, key)
			mut.Insert(key, off+1)
		}
		return mut
	}
	mut := randIxbuf()
	defer btree.SetSplit(btree.SetSplit(5))
	bt := btree.CreateBtree(stor.HeapStor(8192))
	bi := &ixbuf.T{}
	ov := &Overlay{bt: bt, layers: []*ixbuf.T{bi, mut}}
	bi = ov.Merge(1)
	checkData(t, bi, data)

	mut = randIxbuf()
	ov = &Overlay{bt: bt, layers: []*ixbuf.T{bi, mut}}
	bi = ov.Merge(1)
	checkData(t, bi, data)
}

func checkData(t *testing.T, bi *ixbuf.T, data []string) {
	t.Helper()
	assert.T(t).This(bi.Len()).Is(len(data))
	sort.Strings(data)
	i := 0
	n := 0
	it := bi.Iter()
	for key, _, ok := it(); ok; key, _, ok = it() {
		assert.T(t).This(key).Is(data[i])
		i++
		n++
	}
	assert.T(t).This(n).Is(len(data))
}

func TestOverlayLookup(*testing.T) {
	dat := testdata.New()
	store := stor.HeapStor(8192)
	defer btree.SetSplit(btree.SetSplit(5))
	randBtree := func(nkeys int) *btree.T {
		for range nkeys {
			dat.Gen()
		}
		sort.Strings(dat.Keys)
		b := btree.NewBuilder(store)
		for _, k := range dat.Keys {
			assert.That(b.Add(k, dat.K2o[k]))
		}
		return b.Finish()
	}
	randIxbuf := func(nkeys int) *ixbuf.T {
		ib := &ixbuf.T{}
		for range nkeys {
			ib.Insert(dat.Gen())
		}
		return ib
	}
	bt := randBtree(10000)
	layers := []*ixbuf.T{randIxbuf(1000), randIxbuf(100)}
	mut := randIxbuf(100)
	ov := &Overlay{bt: bt, layers: layers, mut: mut}
	for _, k := range dat.Keys {
		assert.This(ov.Lookup(k)).Is(dat.K2o[k])
		assert.This(ov.Lookup(k + "0")).Is(0) // nonexistent
	}
}

func TestOverlayRangeFracIxbufOnly(t *testing.T) {
	assert := assert.T(t)
	bt := btree.NewBuilder(stor.HeapStor(64 * 1024)).Finish()
	layer := &ixbuf.T{}
	for i := range 2000 {
		key := fmt.Sprintf("k%04d", i)
		layer.Insert(key, uint64(i+1))
	}
	ov := &Overlay{bt: bt, layers: []*ixbuf.T{layer}}

	org := "k0500"
	end := "k1000"
	frac := ov.RangeFrac(org, end, 2000, 0)
	assert.This(frac).Is(0.25)
}

func TestOverlayRangeFracActivityThreshold(t *testing.T) {
	assert := assert.T(t)
	store := stor.HeapStor(64 * 1024)
	bldr := btree.NewBuilder(store)
	for i := range 10000 {
		key := fmt.Sprintf("b%05d", i)
		assert.That(bldr.Add(key, uint64(i+1)))
	}
	bt := bldr.Finish()
	layer := &ixbuf.T{}
	for i := range 50 {
		key := fmt.Sprintf("x%05d", i)
		layer.Insert(key, uint64(20000+i))
	}
	ov := &Overlay{bt: bt, layers: []*ixbuf.T{layer}}

	org := "b00000"
	end := "b01000"
	frac := ov.RangeFrac(org, end, 10050, 10000)
	assert.That(frac > 0.095 && frac < 0.105)
}

func TestOverlayRangeFracClampHigh(t *testing.T) {
	assert := assert.T(t)
	store := stor.HeapStor(64 * 1024)
	bldr := btree.NewBuilder(store)
	for i := range 1000 {
		key := fmt.Sprintf("b%05d", i)
		assert.That(bldr.Add(key, uint64(i+1)))
	}
	bt := bldr.Finish()
	layer := &ixbuf.T{}
	for i := range 600 {
		key := fmt.Sprintf("b00000x%04d", i)
		layer.Insert(key, uint64(i+2000))
	}
	ov := &Overlay{bt: bt, layers: []*ixbuf.T{layer}}

	org := "b00000"
	end := "b01000"
	frac := ov.RangeFrac(org, end, 1100, 1000)
	assert.This(frac).Is(1.0)
}

func TestOverlayRangeFracClampLow(t *testing.T) {
	assert := assert.T(t)
	store := stor.HeapStor(64 * 1024)
	bldr := btree.NewBuilder(store)
	for i := range 1000 {
		key := fmt.Sprintf("b%05d", i)
		assert.That(bldr.Add(key, uint64(i+1)))
	}
	bt := bldr.Finish()
	layer := &ixbuf.T{}
	for i := range 200 {
		key := fmt.Sprintf("b00000x%04d", i)
		layer.Delete(key, uint64(i+2000))
	}
	ov := &Overlay{bt: bt, layers: []*ixbuf.T{layer}}

	org := "b00000"
	end := "b00100"
	frac := ov.RangeFrac(org, end, 1100, 1000)
	assert.This(frac).Is(0.0)
}

// TestOverlayRangeFracMidRangeNetInsert exercises the non-clamped case
// where btreeNrows != nrecs, so btCount must be scaled by btreeNrows
// (not nrecs) when combined with the ixbuf delta.
func TestOverlayRangeFracMidRangeNetInsert(t *testing.T) {
	assert := assert.T(t)
	store := stor.HeapStor(64 * 1024)
	bldr := btree.NewBuilder(store)
	for i := range 1000 {
		key := fmt.Sprintf("b%05d", i)
		assert.That(bldr.Add(key, uint64(i+1)))
	}
	bt := bldr.Finish()
	layer := &ixbuf.T{}
	for i := range 200 {
		key := fmt.Sprintf("b00250x%04d", i)
		layer.Insert(key, uint64(i+2000))
	}
	ov := &Overlay{bt: bt, layers: []*ixbuf.T{layer}}

	org := "b00000"
	end := "b00500"
	frac := ov.RangeFrac(org, end, 1200, 1000)
	// correct: (btFrac(~0.5)*btreeNrows(1000) + delta(200)) / nrecs(1200) ~= 0.60
	// the pre-fix bug used nrecs instead of btreeNrows, giving ~0.667
	assert.That(frac > 0.55 && frac < 0.65)
}

// TestOverlayRangeFracMidRangeNetDelete is the deletion counterpart of
// TestOverlayRangeFracMidRangeNetInsert.
func TestOverlayRangeFracMidRangeNetDelete(t *testing.T) {
	assert := assert.T(t)
	store := stor.HeapStor(64 * 1024)
	bldr := btree.NewBuilder(store)
	for i := range 1000 {
		key := fmt.Sprintf("b%05d", i)
		assert.That(bldr.Add(key, uint64(i+1)))
	}
	bt := bldr.Finish()
	layer := &ixbuf.T{}
	for i := range 200 {
		key := fmt.Sprintf("b00250x%04d", i)
		layer.Delete(key, uint64(i+2000))
	}
	ov := &Overlay{bt: bt, layers: []*ixbuf.T{layer}}

	org := "b00000"
	end := "b00500"
	frac := ov.RangeFrac(org, end, 800, 1000)
	// correct: (btFrac(~0.5)*btreeNrows(1000) - delta(200)) / nrecs(800) ~= 0.40
	// the pre-fix bug used nrecs instead of btreeNrows, giving ~0.275
	assert.That(frac > 0.35 && frac < 0.45)
}

// TestOverlayRangeFracLargeNetDeleteInRange exercises the fix to the
// "ixbufs are small" gate: it must be symmetric so large net deletions
// concentrated in the queried range are not skipped just because
// btreeNrows/nrecs > 1.
func TestOverlayRangeFracLargeNetDeleteInRange(t *testing.T) {
	assert := assert.T(t)
	store := stor.HeapStor(64 * 1024)
	bldr := btree.NewBuilder(store)
	for i := range 1000 {
		key := fmt.Sprintf("b%05d", i)
		assert.That(bldr.Add(key, uint64(i+1)))
	}
	bt := bldr.Finish()
	layer := &ixbuf.T{}
	for i := range 900 {
		key := fmt.Sprintf("b00250x%04d", i)
		layer.Delete(key, uint64(i+2000))
	}
	ov := &Overlay{bt: bt, layers: []*ixbuf.T{layer}}

	org := "b00000"
	end := "b00500"
	frac := ov.RangeFrac(org, end, 100, 1000)
	assert.This(frac).Is(0.0)
}

// rangeFracOverlay makes an Overlay with a btree of nbt keys
// and one ixbuf layer of nins inserts, ndel deletes and nupd updates
// of btree keys
func rangeFracOverlay(nbt, nins, ndel, nupd int) *Overlay {
	store := stor.HeapStor(64 * 1024)
	bldr := btree.NewBuilder(store)
	for i := range nbt {
		key := fmt.Sprintf("b%07d", i)
		assert.That(bldr.Add(key, uint64(i+1)))
	}
	bt := bldr.Finish()
	layer := &ixbuf.T{}
	for i := range nins {
		layer.Insert(fmt.Sprintf("b%07dx", i), uint64(nbt+i+1))
	}
	for i := range ndel {
		layer.Delete(fmt.Sprintf("b%07d", i), uint64(i+1))
	}
	for i := range nupd {
		j := nbt - 1 - i
		layer.Update(fmt.Sprintf("b%07d", j), uint64(j+1))
	}
	return &Overlay{bt: bt, layers: []*ixbuf.T{layer}}
}

// TestOverlayRangeFracWholeIndex checks that a range over the whole index
// is 1 regardless of the ixbuf layers,
// including composite (encoded) ends past ixkey.Max
func TestOverlayRangeFracWholeIndex(t *testing.T) {
	assert := assert.T(t)
	ov := rangeFracOverlay(1000, 300, 200, 100)
	nrecs := 1000 + 300 - 200
	assert.This(ov.RangeFrac(ixkey.Min, ixkey.Max, nrecs, 1000)).Is(1.0)
	assert.This(ov.RangeFrac(ixkey.Min, ixkey.Max+ixkey.Sep()+ixkey.Max,
		nrecs, 1000)).Is(1.0)
	// mostly deleted
	ov = rangeFracOverlay(1000, 0, 900, 0)
	assert.This(ov.RangeFrac(ixkey.Min, ixkey.Max, 100, 1000)).Is(1.0)
	// ixbuf only
	ov = rangeFracOverlay(0, 500, 0, 0)
	assert.This(ov.RangeFrac(ixkey.Min, ixkey.Max, 500, 0)).Is(1.0)
	// empty table
	assert.This(ov.RangeFrac(ixkey.Min, ixkey.Max, 0, 0)).Is(0.0)
}

// TestOverlayRangeFracNearlyWholeIndex checks that ranges that are not
// the whole index are still estimated from the btree and ixbuf layers
func TestOverlayRangeFracNearlyWholeIndex(t *testing.T) {
	assert := assert.T(t)
	ov := rangeFracOverlay(1000, 0, 500, 0)
	// the first 500 btree keys are deleted, so 500 records remain
	frac := ov.RangeFrac(ixkey.Min, "b0000750", 500, 1000)
	assert.That(frac > 0.4 && frac < 0.65) // 250 of 500, btree estimate is approximate
	frac = ov.RangeFrac("b0000250", ixkey.Max, 500, 1000)
	assert.That(frac > 0.95) // all 500
}

var rangeFracResult float64

// BenchmarkOverlayRangeFrac compares a whole index range
// (as used when costing skip scans) with a partial range,
// with a large unpersisted ixbuf layer
func BenchmarkOverlayRangeFrac(b *testing.B) {
	const nbt = 300_000
	const nins = 25_000
	ov := rangeFracOverlay(nbt, nins, 0, 5000)
	nrecs := nbt + nins
	b.Run("whole", func(b *testing.B) {
		for b.Loop() {
			rangeFracResult = ov.RangeFrac(ixkey.Min, ixkey.Max, nrecs, nbt)
		}
	})
	b.Run("partial", func(b *testing.B) {
		for b.Loop() {
			rangeFracResult = ov.RangeFrac("b0100000", "b0110000", nrecs, nbt)
		}
	})
}

func TestOverlayCheckMerged(t *testing.T) {
	assert := assert.T(t)
	empty := &ixbuf.T{}
	nonEmpty := &ixbuf.T{}
	nonEmpty.Insert("key", 1)
	merged := func(layers ...*ixbuf.T) {
		t.Helper()
		(&Overlay{layers: layers}).CheckMerged()
	}
	notMerged := func(layers ...*ixbuf.T) {
		t.Helper()
		ov := &Overlay{layers: layers}
		assert.This(ov.CheckMerged).Panics("index not merged")
	}
	merged(empty)
	notMerged(nonEmpty)
	notMerged(empty, nonEmpty)
	notMerged(nonEmpty, empty)
	notMerged(nonEmpty, nonEmpty)
	notMerged(empty, empty)

	ov := (&Overlay{layers: []*ixbuf.T{empty}}).Mutable()
	ov.CheckMerged()
	ov.Insert("key", 1)
	assert.This(ov.CheckMerged).Panics("index not merged")
}
