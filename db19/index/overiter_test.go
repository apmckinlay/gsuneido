// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package index

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"sort"
	"strconv"
	"testing"

	"github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19/index/btree"
	"github.com/apmckinlay/gsuneido/db19/index/iface"
	"github.com/apmckinlay/gsuneido/db19/index/itertest"
	"github.com/apmckinlay/gsuneido/db19/index/ixbuf"
	"github.com/apmckinlay/gsuneido/db19/index/ixkey"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/hash"
	"github.com/apmckinlay/gsuneido/util/ranges"
	"github.com/apmckinlay/gsuneido/util/str"
)

type testTran struct {
	getIndex func() *Overlay
	reads    ranges.Ranges
	num      int
}

func (t *testTran) GetIndexI(string, int) *Overlay {
	return t.getIndex()
}

func (t *testTran) ReadRange(_ string, _ int, from, to Key) {
	t.reads.Insert(from.String(), to.String())
}

func (t *testTran) Num() int {
	return t.num
}

func (t *testTran) GetRecord(off uint64) core.Record {
	return core.Record(strconv.FormatUint(off, 10))
}

func TestOverIter(t *testing.T) {
	from := func(args ...int) *ixbuf.T {
		ib := &ixbuf.T{}
		for _, n := range args {
			ib.Insert(strconv.Itoa(n), uint64(n))
		}
		return ib
	}
	even := from(2, 4, 6, 8)
	odd := from(1, 3, 5, 7, 9)
	bt := btree.CreateBtree(stor.HeapStor(8192))
	it := NewOverIter("", 0)
	test := func(expected int) {
		t.Helper()
		if expected == -1 {
			if !it.Eof() {
				key, off := it.Cur()
				panic(fmt.Sprintln("expected Eof, got", key, off))
			}
		} else {
			assert.That(!it.Eof())
			key, off := it.Cur()
			assert.This(key).Is(strconv.Itoa(expected))
			assert.This(off).Is(uint64(expected))
			assert.This(it.GetRecord(&testTran{})).Is(core.Record(strconv.Itoa(expected)))
		}
	}
	newTran := func() *testTran {
		return &testTran{getIndex: func() *Overlay {
			return &Overlay{bt: bt, layers: []*ixbuf.T{even, odd}}
		}}
	}
	tran := newTran()
	testNext := func(expected int) { it.Next(tran); t.Helper(); test(expected) }
	testPrev := func(expected int) { it.Prev(tran); t.Helper(); test(expected) }
	for i := 1; i < 10; i++ {
		testNext(i)
		if i == 5 {
			tran = newTran()
		}
	}
	testNext(-1)

	it.Rewind()
	for i := 9; i > 0; i-- {
		testPrev(i)
		if i == 5 {
			tran = newTran()
		}
	}
	testPrev(-1)

	it.Rewind()
	testNext(1)
	testPrev(-1) // stick at eof
	testPrev(-1)
	testNext(-1)

	it.Rewind()
	testPrev(9)
	testPrev(8)
	testPrev(7)
	testNext(8)
	testNext(9) // last
	testPrev(8)

	it.Rewind()
	testNext(1)
	even.Insert("11", 11)
	tran = newTran()
	testNext(11)
	testNext(2)
	even.Delete("11", 11)
	tran = newTran()
	testPrev(1) // modified AND changed direction

	it.Rewind()
	testPrev(9)
	testPrev(8)
	odd.Insert("77", 77)
	tran = newTran()
	testPrev(77)
	testPrev(7)

	it.Range(Range{Org: "3", End: "6"})
	testNext(3)
	testNext(4)
	testPrev(3)
	testPrev(-1)
	it.Rewind()
	testPrev(5)
	testPrev(4)
	testNext(5)
	testNext(-1)
}

func TestOverIterDeletePrevBug(*testing.T) {
	bldr := btree.NewBuilder(stor.HeapStor(8192))
	for i := 1; i <= 9; i++ {
		assert.That(bldr.Add(strconv.Itoa(i), uint64(i)))
	}
	bt := bldr.Finish()
	ib := &ixbuf.T{}
	ov := &Overlay{bt: bt, layers: []*ixbuf.T{}, mut: ib}
	t := &testTran{getIndex: func() *Overlay { return ov }}

	ov.Delete("9", 9)
	it := NewOverIter("", 0)
	it.Prev(t)
	assert.That(!it.Eof())
	key, off := it.Cur()
	assert.This(key).Is("8")
	assert.This(off).Is(8)
}

// TestOverIterMinIterEofSentinel verifies that minIter terminates correctly
// when all iterators are at eof, rather than looping indefinitely.
func TestOverIterMinIterEofSentinel(t *testing.T) {
	assert := assert.T(t)
	bldr := btree.NewBuilder(stor.HeapStor(8192))
	assert.That(bldr.Add("a", 1))
	bt := bldr.Finish()

	it1 := bt.Iterator().(*btree.Iterator)
	it1.Prev()
	it1.Prev()
	assert.That(it1.Eof())
	assert.This(it1.Key()).Is(ixkey.Max) // universal eof sentinel

	layer := &ixbuf.T{}
	layer.Insert("b", 2)
	it2 := layer.Iterator().(*ixbuf.Iterator)
	it2.Next()
	it2.Next()
	assert.That(it2.Eof())
	assert.This(it2.Key()).Is(ixkey.Max)

	// All iterators are at eof; minIter & maxIter should return false immediately.
	oi := &OverIter{bt: it1, ixs: []ixIter{{Iterator: it2, ib: layer}}}
	assert.That(!oi.minIter())
	assert.This(oi.curKey).Is("")
	assert.This(oi.curOff).Is(uint64(0))
	assert.That(!oi.maxIter())
}

func TestOverIterSkipScanEmptyStringSuffix(t *testing.T) {
	itertest.SkipScanEmptyStringSuffixTest(t,
		func(keys []itertest.KeyOff) itertest.Iter {
			b := btree.NewBuilder(stor.HeapStor(8192))
			for _, k := range keys {
				assert.That(b.Add(k.Key, k.Off))
			}
			ov := &Overlay{bt: b.Finish()}
			tran := &testTran{getIndex: func() *Overlay { return ov }}
			return &testIter{OverIter: NewOverIter("", 0), tran: tran}
		})
}

func TestOverIterReads(*testing.T) {
	bt := btree.CreateBtree(stor.HeapStor(8192))
	ib := &ixbuf.T{}
	for i := 1; i < 10; i++ {
		ib.Insert(strconv.Itoa(i), uint64(i))
	}
	t := &testTran{getIndex: func() *Overlay {
		return &Overlay{bt: bt, layers: []*ixbuf.T{ib}}
	}}

	it := NewOverIter("", 0)

	// Test incremental read tracking
	assert.This(t.reads.String()).Is("")

	// First Next() reads from range start to "1"
	it.Next(t)
	assert.This(t.reads.String()).Is("->1")

	// Second Next() reads from "1" to "2", merges to "->2"
	it.Next(t)
	assert.This(t.reads.String()).Is("->2")

	// Prev() reads from "2" to "1", already covered by existing range
	it.Prev(t)
	assert.This(t.reads.String()).Is("->2")

	// Prev() reads from "1" to range start, already covered
	it.Prev(t)
	assert.That(it.Eof())
	assert.This(t.reads.String()).Is("->2")

	// Reset and test Prev from rewind
	t.reads = ranges.Ranges{}
	it.Rewind()

	// First Prev() from rewind reads from "9" to range end
	it.Prev(t)
	assert.This(t.reads.String()).Is("9->" + ixkey.Max)

	// Second Prev() reads from "8" to "9", merges to "8->end"
	it.Prev(t)
	assert.This(t.reads.String()).Is("8->" + ixkey.Max)

	// Test full forward iteration - should read entire range incrementally
	t.reads = ranges.Ranges{}
	for it.Rewind(); !it.Eof(); it.Next(t) {
	}
	assert.This(t.reads.String()).Is("->" + ixkey.Max)

	// Test full backward iteration - should read entire range incrementally
	t.reads = ranges.Ranges{}
	for it.Rewind(); !it.Eof(); it.Prev(t) {
	}
	assert.This(t.reads.String()).Is("->" + ixkey.Max)
}

func TestOverIterReadsWithRange(*testing.T) {
	bt := btree.CreateBtree(stor.HeapStor(8192))
	ib := &ixbuf.T{}
	// Put odd numbers in the data (1 to 9)
	for i := 1; i < 10; i += 2 {
		ib.Insert(strconv.Itoa(i), uint64(i))
	}
	t := &testTran{getIndex: func() *Overlay {
		return &Overlay{bt: bt, layers: []*ixbuf.T{ib}}
	}}

	it := NewOverIter("", 0)
	// Make the range even numbers within the data (2 to 8)
	it.Range(Range{Org: "2", End: "8"})

	// Test incremental read tracking with explicit range
	assert.This(t.reads.String()).Is("")

	// First Next() reads from range start "2" to "3" (first odd number)
	it.Next(t)
	assert.This(t.reads.String()).Is("2->3")

	// Second Next() reads from "3" to "5", merges to "2->5"
	it.Next(t)
	assert.This(t.reads.String()).Is("2->5")

	// Third Next() reads from "5" to "7", merges to "2->7"
	it.Next(t)
	assert.This(t.reads.String()).Is("2->7")

	// Prev() reads from "7" to "5", already covered
	it.Prev(t)
	assert.This(t.reads.String()).Is("2->7")

	// Prev() reads from "5" to "3", already covered
	it.Prev(t)
	assert.This(t.reads.String()).Is("2->7")

	// Prev() reads from "3" to range start "2", hits EOF
	it.Prev(t)
	assert.That(it.Eof())
	assert.This(t.reads.String()).Is("2->7")

	// Reset and test Prev from rewind with explicit range
	t.reads = ranges.Ranges{}
	it.Rewind()

	// First Prev() from rewind reads from "7" to range end "8"
	it.Prev(t)
	assert.This(t.reads.String()).Is("7->8")

	// Second Prev() reads from "5" to "7", merges to "5->8"
	it.Prev(t)
	assert.This(t.reads.String()).Is("5->8")

	// Third Prev() reads from "3" to "5", merges to "3->8"
	it.Prev(t)
	assert.This(t.reads.String()).Is("3->8")

	// Test full forward iteration within explicit range
	t.reads = ranges.Ranges{}
	for it.Rewind(); !it.Eof(); it.Next(t) {
	}
	// Should read from range start to range end
	assert.This(t.reads.String()).Is("2->8")

	// Test full backward iteration within explicit range
	t.reads = ranges.Ranges{}
	for it.Rewind(); !it.Eof(); it.Prev(t) {
	}
	// Should read from range start to range end
	assert.This(t.reads.String()).Is("2->8")
}

func TestOverIterCombine(*testing.T) {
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
	checkIterator(data, ov)

	data = insert(data, n, randKey, u)
	checkIterator(data, ov)

	count := len(data)
	assert.This(count).Is(n * 2)

	for range n / 2 {
		j := rand.IntN(len(data))
		if data[j] != "" {
			ov.Delete(data[j], key2off(data[j]))
			data[j] = ""
			count--
		}
	}
	count2 := checkIterator(data, ov)
	assert.This(count2).Is(count)
}

func checkIterator(data []string, ov *Overlay) int {
	sort.Strings(data)
	count := 0
	it := NewOverIter("", 0)
	tran := &testTran{getIndex: func() *Overlay { return ov }}
	for _, k := range data {
		if k == "" {
			continue
		}
		it.Next(tran)
		k2, o2 := it.Cur()
		assert.This(k2).Is(k)
		assert.This(o2).Is(key2off(k))
		count++
	}
	it.Next(tran)
	assert.True(it.Eof())
	return count
}

func TestOverIterRandom(*testing.T) {
	trace := func(args ...any) {
		// fmt.Print(args...)
	}
	traceln := func(args ...any) {
		// fmt.Println(args...)
	}
	gen := make(dat)
	data := new(dummy)
	it := &dumIter{d: data}
	keyoff := map[string]uint64{}
	bt := btree.CreateBtree(stor.HeapStor(8192))
	ibs := []*ixbuf.T{{}, {}, {}}
	ov := &Overlay{bt: bt, layers: ibs[:2], mut: ibs[2]}
	tran := &testTran{getIndex: func() *Overlay { return ov }}
	oi := NewOverIter("", 0)
	check := func() {
		if it.Eof() {
			traceln("EOF")
			assert.That(oi.Eof())
			it.Rewind()
			oi.Rewind()
		} else {
			key, off := oi.Cur()
			traceln(key, off)
			assert.This(key).Is(it.Cur())
			assert.This(off).Is(keyoff[key])
		}
	}
	defer func() {
		if e := recover(); e != nil {
			traceln("===== merge")
			oi.Rewind()
			for oi.Next(tran); !oi.Eof(); oi.Next(tran) {
				key, _ := oi.Cur()
				traceln(key)
			}
			traceln("===== dumb")
			it.Rewind()
			for it.Next(); !it.Eof(); it.Next() {
				key := it.Cur()
				traceln(key)
			}
			traceln("=====")
			panic(e)
		}
	}()
	const sizing = 15
	var N = 5_000_000
	if testing.Short() {
		N = 200_000
	}
	for n := 1; n < N; n++ { // reserve 0 for deleted
		trace(n, " ")
		switch rand.IntN(7) {
		case 0:
			if rand.IntN(sizing)+1 > data.Len() {
				// insert
				key := gen.randKey()
				data.Insert(key)
				ibs[2].Insert(key, uint64(n))
				keyoff[key] = uint64(n)
				traceln("insert", key, "len", data.Len())
			} else {
				// delete
				j := rand.IntN(data.Len())
				key := data.Get(j)
				traceln("delete", key, "len", data.Len()-1)
				data.Delete(key)
				gen.delete(key)
				ibs[2].Delete(key, keyoff[key])
				keyoff[key] = 0
			}
		case 1: // rewind
			traceln("rewind")
			it.Rewind()
			oi.Rewind()
		case 2:
			traceln("invalidate")
			tmp := *ov
			ov = &tmp
		case 3, 4: // next
			it.Next()
			oi.Next(tran)
			if !oi.Eof() {
				oi.Cur()
			}
			trace("next ")
			check()
		case 5, 6: // prev
			it.Prev()
			oi.Prev(tran)
			if !oi.Eof() {
				oi.Cur()
			}
			trace("prev ")
			check()
		}
		size := 0
		for _, ib := range ibs {
			size += ib.Len()
		}
		assert.This(size).Is(data.Len())
	}
	// for _, ib := range ibs {
	// 	fmt.Println(">>>", ib.Len())
	// }
}

func TestOverIterRandom2(t *testing.T) {
	const nlayers = 10
	const nkeys = 100
	const steps = 100_000

	dum := new(dummy)
	it := &dumIter{d: dum}
	keyoff := map[string]uint64{}
	bt := btree.CreateBtree(stor.HeapStor(8192))
	ibs := []*ixbuf.T{}
	for range nlayers {
		ibs = append(ibs, &ixbuf.T{})
	}
	ov := &Overlay{bt: bt, layers: ibs}
	tran := &testTran{getIndex: func() *Overlay { return ov }}
	oi := NewOverIter("", 0)

	keys := make([]string, nkeys)
	randkey := str.UniqueRandom(3, 3)
	for i := range nkeys {
		keys[i] = randkey()
	}

	nextoff := uint64(1)
	for i := range nlayers {
		for range nkeys / 5 {
			key := keys[rand.IntN(nkeys)]
			if off := keyoff[key]; off != 0 {
				if rand.IntN(3) == 1 {
					ibs[i].Delete(key, off)
					dum.Delete(key)
					keyoff[key] = 0
				} else {
					ibs[i].Update(key, nextoff)
					keyoff[key] = nextoff
					nextoff++
				}
			} else {
				ibs[i].Insert(key, nextoff)
				dum.Insert(key)
				keyoff[key] = nextoff
				nextoff++
			}
		}
	}
	// ov.Print()

	// forward
	for it.Next(); !it.Eof(); it.Next() {
		oi.Next(tran)
		assert.False(oi.Eof())
		key, off := oi.Cur()
		assert.This(key).Is(it.Cur())
		assert.This(off).Is(keyoff[key])
	}
	oi.Next(tran)
	assert.True(oi.Eof())

	// reverse
	it.Rewind()
	oi.Rewind()
	for it.Prev(); !it.Eof(); it.Prev() {
		oi.Prev(tran)
		assert.False(oi.Eof())
		key, off := oi.Cur()
		assert.This(key).Is(it.Cur())
		assert.This(off).Is(keyoff[key])
	}
	oi.Prev(tran)
	assert.True(oi.Eof())

	// random walk
	it.Rewind()
	oi.Rewind()
	for range steps {
		if rand.IntN(2) == 1 {
			it.Next()
			oi.Next(tran)
		} else {
			it.Prev()
			oi.Prev(tran)
		}
		if it.Eof() {
			assert.That(oi.Eof())
			it.Rewind()
			oi.Rewind()
		} else {
			key, off := oi.Cur()
			assert.This(key).Is(it.Cur())
			assert.This(off).Is(keyoff[key])
		}
	}
}

func TestOverIterDups(*testing.T) {
	bt := btree.CreateBtree(stor.HeapStor(8192))
	u := &ixbuf.T{}
	u.Insert("", 1)
	mut := &ixbuf.T{}
	mut.Insert("", 2|ixbuf.Update)
	ov := &Overlay{bt: bt, layers: []*ixbuf.T{u}, mut: mut}
	tran := &testTran{getIndex: func() *Overlay { return ov }}

	it := NewOverIter("", 0)
	it.Next(tran)
	assert.That(!it.Eof())
	key, off := it.Cur()
	assert.This(key).Is("")
	assert.This(off).Is(2)
	it.Next(tran)
	assert.That(it.Eof())

	it = NewOverIter("", 0)
	it.Prev(tran)
	assert.That(!it.Eof())
	key, off = it.Cur()
	assert.This(key).Is("")
	assert.This(off).Is(2)
	it.Prev(tran)
	assert.That(it.Eof())
}

func TestOverIterBug(*testing.T) {
	bt := btree.CreateBtree(stor.HeapStor(8192))
	layers := []*ixbuf.T{{}, {}, {}, {}}
	layers[0].Insert("z", 1)
	layers[1].Insert("z", 1|ixbuf.Update)
	layers[2].Insert("a", 2)
	layers[3].Insert("a", 2|ixbuf.Delete)
	layers[3].Insert("z", 1|ixbuf.Delete)
	ov := &Overlay{bt: bt, layers: layers}
	tran := &testTran{getIndex: func() *Overlay { return ov }}

	it := NewOverIter("", 0)
	it.Next(tran)
	assert.That(it.Eof())

	layers = []*ixbuf.T{{}, {}, {}, {}}
	layers[0].Insert("a", 1)
	layers[1].Insert("a", 1|ixbuf.Update)
	layers[2].Insert("z", 2)
	layers[3].Insert("z", 2|ixbuf.Delete)
	layers[3].Insert("a", 1|ixbuf.Delete)
	ov = &Overlay{bt: bt, layers: layers}

	it = NewOverIter("", 0)
	it.Prev(tran)
	assert.That(it.Eof())
}

func TestOverIterBug2(*testing.T) {
	b := btree.NewBuilder(stor.HeapStor(8192))
	assert.That(b.Add("1111", 1111))
	assert.That(b.Add("2222", 2222))
	bt := b.Finish()
	layers := []*ixbuf.T{{}}
	layers[0].Insert("1111", 1111|ixbuf.Delete)
	layers[0].Insert("2222", 2222|ixbuf.Delete)
	ov := &Overlay{bt: bt, layers: layers}
	tran := &testTran{getIndex: func() *Overlay { return ov }}
	it := NewOverIter("", 0)
	it.Next(tran)
	assert.That(it.Eof())
}

func TestOverIterBug3(*testing.T) {
	b := btree.NewBuilder(stor.HeapStor(8192))
	assert.That(b.Add("1111", 1111))
	bt := b.Finish()
	layers := []*ixbuf.T{{}}
	layers[0].Insert("1111", 1111|ixbuf.Delete)
	ov := &Overlay{bt: bt, layers: layers}
	tran := &testTran{getIndex: func() *Overlay { return ov }}

	it := NewOverIter("", 0)
	it.Range(Range{Org: "5555", End: "55559999"})
	it.Next(tran)
	assert.That(it.Eof())

	it = NewOverIter("", 0)
	it.Range(Range{Org: "5555", End: "55559999"})
	it.Prev(tran)
	assert.That(it.Eof())
}

func TestOverIterBug4(*testing.T) {
	b := btree.NewBuilder(stor.HeapStor(8192))
	assert.That(b.Add("1", 1))
	bt := b.Finish()
	// bt.Print()
	layers := []*ixbuf.T{{}}
	layers[0].Update("1", 2)
	// layers[0].Print()
	ov := &Overlay{bt: bt, layers: layers}
	tran := &testTran{getIndex: func() *Overlay { return ov }}
	it := NewOverIter("", 0)
	it.Prev(tran)
	assert.That(!it.Eof())
	key, off := it.Cur()
	assert.This(key).Is("1")
	assert.This(off).Is(2)
	it.Next(tran)
	assert.That(it.Eof())
}

func TestOverIterInvalidCombine(t *testing.T) {
	bt := btree.CreateBtree(stor.HeapStor(8192))
	layers := make([]*ixbuf.T, 3)
	for i := range layers {
		layers[i] = &ixbuf.T{}
	}
	layers[0].Insert("k0", 2)
	layers[0].Insert("k1", 1)
	layers[1].Insert("k1", 1|ixbuf.Delete)
	layers[1].Insert("k2", 3)
	layers[2].Insert("k0", 5|ixbuf.Update)
	layers[2].Insert("k1", 4)

	ov := &Overlay{bt: bt, layers: layers}
	// fmt.Println(ov)
	tran := &testTran{getIndex: func() *Overlay { return ov }}

	oi := NewOverIter("", 0)
	oi.Range(Range{Org: "k2", End: "k2z"})

	oi.Next(tran)

	// trigger OverIter modified
	tmp2 := *ov
	ov = &tmp2

	oi.Prev(tran) // => invalid Combine add,add +1 +4
}

func TestOverIterCurDeletedBug(t *testing.T) {
	bt := btree.CreateBtree(stor.HeapStor(8192))
	layers := make([]*ixbuf.T, 3)
	for i := range layers {
		layers[i] = &ixbuf.T{}
	}
	layers[0].Insert("k2", 2)
	layers[0].Insert("k4", 1)
	layers[1].Insert("k3", 3)
	layers[1].Insert("k4", 1|ixbuf.Delete)
	layers[2].Insert("k1", 4)
	layers[2].Insert("k2", 2|ixbuf.Delete)

	ov := &Overlay{bt: bt, layers: layers}
	// fmt.Println(ov)
	tran := &testTran{getIndex: func() *Overlay { return ov }}

	oi := NewOverIter("", 0)
	oi.Range(Range{Org: "k2", End: "k4"})

	oi.Prev(tran)
	if !oi.Eof() {
		oi.Cur()
	}

	// trigger OverIter modified
	tmp2 := *ov
	ov = &tmp2

	// try to trigger the OverIter Cur deleted bug
	oi.Prev(tran)
	if !oi.Eof() {
		oi.Cur()
	}
}

func TestOverIterRandom3(t *testing.T) {
	// NOTE: this is just a smoke test, it does not check the data at all
	n := 400_000
	if testing.Short() {
		n = 10_000
	}
	var ops []string
	var ov *Overlay
	var keys []string
	var keyOffsets map[string]uint64
	_ = keyOffsets
	var nextOffset uint64
	var oi *OverIter
	var i int
	seed := rand.Uint64()
	defer func() {
		if r := recover(); r != nil {
			fmt.Println("seed", seed, "loop", i)
			fmt.Println(ops)
			fmt.Println(ov)
			panic(r)
		}
	}()
	localRand := rand.New(rand.NewPCG(seed, seed))
	for i = range n {
		ops = ops[:0]
		ov, keys, keyOffsets, nextOffset = generateRandomLayers(localRand)
		oi = NewOverIter("", 0)
		tran := &testTran{getIndex: func() *Overlay { return ov }}
		for range 100 {
			oi.Check()
			switch localRand.IntN(6) {
			case 0:
				ops = append(ops, "next")
				oi.Next(tran)
				if !oi.Eof() {
					oi.Cur()
				}
			case 1:
				ops = append(ops, "prev")
				oi.Prev(tran)
				if !oi.Eof() {
					oi.Cur()
				}
			case 2:
				ops = append(ops, "rewind")
				oi.Rewind()
			case 3:
				_ = nextOffset
				topLayer := ov.layers[len(ov.layers)-1]
				mod := randomModifyLayer(topLayer, keys, keyOffsets, &nextOffset, localRand)
				ops = append(ops, "modify "+mod)
				ov.Check()
			case 4: // start a new transaction
				if localRand.IntN(3) == 0 {
					// Simulate concurrent modification: generate completely new overlay
					// This tests OverIter's update detection when overlay structure changes
					ov, keys, keyOffsets, nextOffset = generateRandomLayers(localRand)
					ops = append(ops, "newtran+")
				} else {
					// Normal case: just start new transaction with same overlay
					tmp := *ov
					ov = &tmp
					ops = append(ops, "newtran-")
				}
			case 5: // test Range functionality with new iterator
				oi = createRandomRangedIterator(keys, localRand)
				ops = append(ops, "range"+oi.rng.String())
			}
		}
	}
}

func generateRandomLayers(localRand *rand.Rand) (*Overlay, []string, map[string]uint64, uint64) {
	bt := btree.CreateBtree(stor.HeapStor(8192))

	nlayers := localRand.IntN(7) + 2
	layers := make([]*ixbuf.T, nlayers)
	for i := range layers {
		layers[i] = &ixbuf.T{}
	}

	keys := []string{"k0", "k1", "k2", "k3", "k4", "k5", "k6", "k7"}
	nkeys := localRand.IntN(len(keys)-1) + 1
	keyOffsets := make(map[string]uint64) // track key offset, 0 if non-existent
	nextOffset := uint64(1)

	for _, layer := range layers {
		nmods := localRand.IntN(5)
		for range nmods {
			randomModifyLayer(layer, keys[:nkeys], keyOffsets, &nextOffset, localRand)
		}
	}

	ov := &Overlay{bt: bt, layers: layers}
	ov.Check()
	return ov, keys[:nkeys], keyOffsets, nextOffset
}

func randomModifyLayer(layer *ixbuf.T, keys []string, keyOffsets map[string]uint64, nextOffset *uint64, localRand *rand.Rand) string {
	key := keys[localRand.IntN(len(keys))]
	if keyOffsets[key] == 0 {
		// Key doesn't exist - can only do a plain add (no flags)
		layer.Insert(key, *nextOffset)
		keyOffsets[key] = *nextOffset
		*nextOffset++
		return key + "+" + strconv.Itoa(int(*nextOffset-1))
	} else {
		// key exists
		if localRand.IntN(2) == 1 {
			layer.Insert(key, *nextOffset|ixbuf.Update)
			keyOffsets[key] = *nextOffset
			*nextOffset++
			return key + "=" + strconv.Itoa(int(*nextOffset-1))
		} else {
			layer.Insert(key, keyOffsets[key]|ixbuf.Delete)
			off := keyOffsets[key]
			keyOffsets[key] = 0 // key no longer exists
			return key + "-" + strconv.Itoa(int(off))
		}
	}
}

func createRandomRangedIterator(keys []string, localRand *rand.Rand) *OverIter {
	it := NewOverIter("", 0)
	switch localRand.IntN(4) {
	case 0:
		// Full range (default)
		return it
	case 1:
		// Range with two different keys
		i := localRand.IntN(len(keys))
		j := localRand.IntN(len(keys))
		if i == j {
			j = (j + 1) % len(keys)
		}
		x, y := keys[i], keys[j]
		it.Range(Range{Org: min(x, y), End: max(x, y)})
	case 2:
		// Range with single key as both start and end
		key := keys[localRand.IntN(len(keys))]
		it.Range(Range{Org: key, End: key})
	case 3:
		// Range with key prefixes or variations
		key := keys[localRand.IntN(len(keys))]
		it.Range(Range{Org: key, End: key + "z"})
	}
	return it
}

func TestCheckOverlay(t *testing.T) {
	assert := assert.T(t)
	bt := btree.CreateBtree(stor.HeapStor(8192))

	// Test valid overlay
	layer1 := &ixbuf.T{}
	layer1.Insert("a", 1)
	layer1.Insert("b", 2)

	layer2 := &ixbuf.T{}
	layer2.Update("a", 3) // valid update
	layer2.Insert("c", 4)

	layer3 := &ixbuf.T{}
	layer3.Delete("b", 2) // valid delete with correct offset

	ov := &Overlay{bt: bt, layers: []*ixbuf.T{layer1, layer2, layer3}}

	// Should not panic
	ov.Check()

	// Test invalid overlay - update without add
	// Create two layers: first has no "x", second tries to update "x"
	baseLayer := &ixbuf.T{}
	baseLayer.Insert("a", 1) // some other key

	invalidLayer := &ixbuf.T{}
	invalidLayer.Insert("x", 99|ixbuf.Update) // manually create update without prior add

	invalidOv := &Overlay{bt: bt, layers: []*ixbuf.T{baseLayer, invalidLayer}}
	assert.This(func() { invalidOv.Check() }).
		Panics("update of non-existent key")

	// Test invalid delete offset
	invalidDeleteLayer1 := &ixbuf.T{}
	invalidDeleteLayer1.Insert("d", 5)

	invalidDeleteLayer2 := &ixbuf.T{}
	invalidDeleteLayer2.Insert("d", 4|ixbuf.Delete) // wrong offset for delete

	invalidDeleteOv := &Overlay{bt: bt, layers: []*ixbuf.T{invalidDeleteLayer1, invalidDeleteLayer2}}

	assert.This(func() { invalidDeleteOv.Check() }).
		Panics("delete offset mismatch")
}

//-------------------------------------------------------------------

type dat map[string]struct{}

func (d dat) randKey() string {
	for {
		key := str.Random(3, 3)
		if _, ok := d[key]; !ok {
			d[key] = struct{}{}
			return key
		}
	}
}

func (d dat) delete(key string) {
	delete(d, key)
}

//-------------------------------------------------------------------

// dummy and dumIter are a very simple, and therefore hopefully correct,
// version of an ordered iterable container.
// They are used by TestOverIterRandom to verify the behavior of OverIter.
type dummy struct {
	keys []string
}

func (d *dummy) Len() int {
	return len(d.keys)
}

func (d *dummy) Get(i int) string {
	return d.keys[i]
}

func (d *dummy) Insert(key string) {
	for i, k := range d.keys {
		if key < k {
			d.keys = append(d.keys, "")
			copy(d.keys[i+1:], d.keys[i:])
			d.keys[i] = key
			return
		}
	}
	d.keys = append(d.keys, key)
}

func (d *dummy) Delete(key string) {
	for i, k := range d.keys {
		if key == k {
			copy(d.keys[i:], d.keys[i+1:])
			d.keys = d.keys[:len(d.keys)-1]
			return
		}
	}
	panic("key not found")
}

// func (d *dummy) print() {
// 	fmt.Println("+ + +")
// 	for _, k := range d.keys {
// 		fmt.Println(k)
// 	}
// 	fmt.Println("+ + +")
// }

type dumIter struct {
	d     *dummy
	cur   string
	state iface.State
}

func (it *dumIter) Rewind() {
	it.state = iface.Rewound
}

func (it *dumIter) Eof() bool {
	return it.state.Eof()
}

func (it *dumIter) Cur() string {
	return it.cur
}

func (it *dumIter) Next() {
	if it.state.Eof() {
		return
	}
	if it.state.Rewound() {
		if len(it.d.keys) == 0 {
			it.state = iface.Eof
			return
		}
		it.cur = it.d.keys[0]
		it.state = iface.Within
		return
	}
	for _, k := range it.d.keys {
		if k > it.cur {
			it.cur = k
			return
		}
	}
	it.state = iface.Eof
}

func (it *dumIter) Prev() {
	if it.state.Eof() {
		return
	}
	if it.state.Rewound() {
		if len(it.d.keys) == 0 {
			it.state = iface.Eof
			return
		}
		it.cur = it.d.keys[len(it.d.keys)-1]
		it.state = iface.Within
		return
	}
	for _, k := range slices.Backward(it.d.keys) {

		if k < it.cur {
			it.cur = k
			return
		}
	}
	it.state = iface.Eof
}

// TestOverIterFastPathTransition verifies that the fast path fires for a long run
// from the winning iterator and correctly falls through when it reaches secondMin.
func TestOverIterFastPathTransition(t *testing.T) {
	assert := assert.T(t)
	// btree: "a","b","c","d","e","f","g","h","i","j"
	// layer: "f" with Update (overwrites btree "f"), "k" (new key after btree range)
	b := btree.NewBuilder(stor.HeapStor(8192))
	for _, k := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"} {
		assert.That(b.Add(k, uint64(k[0])))
	}
	bt := b.Finish()
	layer := &ixbuf.T{}
	layer.Insert("f", uint64('f')|ixbuf.Update) // update "f" to same offset
	layer.Insert("k", uint64('k'))              // new key past btree range
	ov := &Overlay{bt: bt, layers: []*ixbuf.T{layer}}
	tran := &testTran{getIndex: func() *Overlay { return ov }}

	it := NewOverIter("", 0)
	expected := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k"}
	for _, want := range expected {
		it.Next(tran)
		assert.False(it.Eof())
		key, _ := it.Cur()
		assert.This(key).Is(want)
	}
	it.Next(tran)
	assert.True(it.Eof())

	// Also test Prev: should see the same sequence in reverse
	it.Rewind()
	for _, e := range slices.Backward(expected) {
		it.Prev(tran)
		assert.False(it.Eof())
		key, _ := it.Cur()
		assert.This(key).Is(e)
	}
	it.Prev(tran)
	assert.True(it.Eof())
}

func TestOverIterFastPathMutInsertNext(t *testing.T) {
	assert := assert.T(t)
	b := btree.NewBuilder(stor.HeapStor(8192))
	assert.That(b.Add("a", 1))
	assert.That(b.Add("z", 26))
	bt := b.Finish()
	ov := &Overlay{bt: bt, layers: []*ixbuf.T{{}}, mut: &ixbuf.T{}}
	tran := &testTran{getIndex: func() *Overlay { return ov }}

	it := NewOverIter("", 0)
	it.Next(tran)
	assert.False(it.Eof())
	key, off := it.Cur()
	assert.This(key).Is("a")
	assert.This(off).Is(uint64(1))

	ov.mut.Insert("b", 2)

	it.Next(tran)
	assert.False(it.Eof())
	key, off = it.Cur()
	assert.This(key).Is("b")
	assert.This(off).Is(uint64(2))
}

func TestOverIterFastPathMutInsertPrev(t *testing.T) {
	assert := assert.T(t)
	b := btree.NewBuilder(stor.HeapStor(8192))
	assert.That(b.Add("a", 1))
	assert.That(b.Add("z", 26))
	bt := b.Finish()
	ov := &Overlay{bt: bt, layers: []*ixbuf.T{{}}, mut: &ixbuf.T{}}
	tran := &testTran{getIndex: func() *Overlay { return ov }}

	it := NewOverIter("", 0)
	it.Prev(tran)
	assert.False(it.Eof())
	key, off := it.Cur()
	assert.This(key).Is("z")
	assert.This(off).Is(uint64(26))

	ov.mut.Insert("y", 25)

	it.Prev(tran)
	assert.False(it.Eof())
	key, off = it.Cur()
	assert.This(key).Is("y")
	assert.This(off).Is(uint64(25))
}

// TestOverIterLazyKey checks that NewReadOverIter (lazy curKey)
// gives the same results as NewOverIter
func TestOverIterLazyKey(t *testing.T) {
	defer btree.SetSplit(btree.SetSplit(7))
	rng := rand.New(rand.NewPCG(12, 34))
	const nkeys = 200
	mkkey := func(i int) string {
		return fmt.Sprintf("key%04d", i)
	}
	// even keys are in the btree, odd keys are only in layers
	b := btree.NewBuilder(stor.HeapStor(8192))
	for i := 0; i < nkeys; i += 2 {
		assert.That(b.Add(mkkey(i), uint64(i+1)))
	}
	bt := b.Finish()
	randOverlay := func() *Overlay {
		ov := &Overlay{bt: bt, layers: []*ixbuf.T{{}, {}}}
		for range rng.IntN(40) {
			i := rng.IntN(nkeys)
			key, off := mkkey(i), uint64(i+1)
			if ov.layers[0].Lookup(key) != 0 || ov.layers[1].Lookup(key) != 0 {
				continue
			}
			if i%2 == 0 {
				off |= []uint64{ixbuf.Update, ixbuf.Delete}[rng.IntN(2)]
			}
			ov.layers[rng.IntN(2)].Insert(key, off)
		}
		return ov
	}
	for range 500 {
		ov := randOverlay()
		getIndex := func() *Overlay { return ov }
		tran := &testTran{getIndex: getIndex}
		it1 := NewOverIter("", 0)
		it2 := NewReadOverIter(tran, "", 0)
		if rng.IntN(2) == 1 {
			i := rng.IntN(nkeys)
			r := Range{Org: mkkey(i), End: mkkey(i + rng.IntN(nkeys))}
			it1.Range(r)
			it2.Range(r)
		}
		forward := true
		for range 200 {
			switch rng.IntN(40) {
			case 0:
				ov = randOverlay() // e.g. asof
				it1.Rewind()       // read-only only gets the overlay when rewound
				it2.Rewind()
			case 1:
				it1.Rewind()
				it2.Rewind()
			case 2, 3:
				forward = !forward
			}
			if forward {
				it1.Next(tran)
				it2.Next(tran)
			} else {
				it1.Prev(tran)
				it2.Prev(tran)
			}
			assert.T(t).This(it2.Eof()).Is(it1.Eof())
			assert.T(t).That(!it2.curKeyLazy || it2.fastIdx == fastBt)
			if it1.Eof() {
				it1.Rewind()
				it2.Rewind()
				continue
			}
			assert.T(t).This(it2.CurOff()).Is(it1.CurOff())
			if rng.IntN(4) == 0 { // not always, so curKey gets out of date
				key1, _ := it1.Cur()
				key2, _ := it2.Cur()
				assert.T(t).This(key2).Is(key1)
			}
		}
	}
}

// TestOverIterCursor compares OverIter to a simple model
// while the overlay goes through transactions, commits, merges, and persists.
// i.e. like a cursor, where unchanged source iterators are kept.
func TestOverIterCursor(t *testing.T) {
	defer btree.SetSplit(btree.SetSplit(7))
	n := 2000
	if testing.Short() {
		n = 300
	}
	for seed := range n {
		testOverIterCursor(t, uint64(seed))
	}
}

func testOverIterCursor(t *testing.T, seed uint64) {
	rng := rand.New(rand.NewPCG(seed, 5678))
	randKey := func() string {
		return ixkey.JoinPrefixSuffix(strconv.Itoa(10+rng.IntN(8)), 1,
			strconv.Itoa(10+rng.IntN(20)))
	}
	store := stor.HeapStor(8192)
	store.Alloc(1) // MergeAndSave does not handle a node at offset 0
	latest := OverlayFor(btree.CreateBtree(store))
	latestModel := map[string]uint64{}
	model := latestModel // what the current transaction sees
	// changed by the current transaction, and by others since it started
	var ours, others map[string]bool
	nextOff := uint64(0)
	change := func(ov *Overlay, model map[string]uint64, changed, exclude map[string]bool) {
		key := randKey()
		if exclude[key] {
			return // would conflict
		}
		changed[key] = true
		nextOff++
		if off, ok := model[key]; !ok {
			ov.Insert(key, nextOff)
			model[key] = nextOff
		} else if rng.IntN(2) == 0 {
			ov.Update(key, nextOff)
			model[key] = nextOff
		} else {
			ov.Delete(key, off)
			delete(model, key)
		}
	}
	// commit is like Meta.LayeredOnto, it modifies ov and makes it the latest
	commit := func(ov *Overlay) {
		ov.UpdateWith(latest)
		latest = ov
	}
	otherTran := func() {
		ov := latest.Mutable()
		change(ov, latestModel, others, ours)
		commit(ov)
	}
	begin := func() *Overlay {
		model = maps.Clone(latestModel)
		ours, others = map[string]bool{}, map[string]bool{}
		return latest
	}
	merge := func() {
		if n := len(latest.layers) - 1; n > 0 {
			n = 1 + rng.IntN(n)
			latest = latest.WithMerged(latest.Merge(n), n)
		}
	}
	persist := func() {
		if !latest.Modified() {
			return
		}
		latest = latest.WithSaved(latest.Save())
	}
	for range rng.IntN(100) {
		begin()
		otherTran()
		merge()
	}
	persist()

	it := NewOverIter("", 0)
	visible := func(string) bool { return true }
	org, end := ixkey.Min, ixkey.Max
	switch rng.IntN(3) {
	case 1:
		org, end = randKey(), randKey()
		visible = func(key string) bool { return org <= key && key < end }
		it.Range(Range{Org: org, End: end})
	case 2:
		suf := Range{Org: strconv.Itoa(10 + rng.IntN(10)),
			End: strconv.Itoa(20 + rng.IntN(10))}
		visible = func(key string) bool {
			_, s := ixkey.SplitPrefixSuffix(key, 1)
			return suf.Org <= s && s < suf.End
		}
		it.SkipScan(iface.All, suf, 1)
	}

	var from, to string
	ov := begin() // current transaction
	tran := &readsTran{testTran: testTran{getIndex: func() *Overlay { return ov }},
		read: func(f, t string) { from, to = f, t }}
	mutable := false
	rewound := true
	cur := ""
	forward := true
	for range 200 {
		for range rng.IntN(3) {
			switch rng.IntN(8) {
			case 0, 1:
				if !mutable {
					ov = ov.Mutable()
					mutable = true
				}
				change(ov, model, ours, others)
			case 2, 3: // commit and start a new transaction
				if mutable {
					commit(ov)
					for key := range ours {
						if off, ok := model[key]; ok {
							latestModel[key] = off
						} else {
							delete(latestModel, key)
						}
					}
				}
				ov = begin()
				mutable = false
			case 4: // abort and start a new transaction
				ov = begin()
				mutable = false
			case 5:
				otherTran()
			case 6:
				merge()
			case 7:
				persist()
			}
		}
		if rng.IntN(5) == 0 {
			forward = !forward
		}
		if rng.IntN(40) == 0 {
			it.Rewind()
			rewound = true
		}
		expected, found := "", false
		for key := range model {
			if visible(key) &&
				(rewound || (forward && key > cur) || (!forward && key < cur)) &&
				(!found || (key < expected) == forward) {
				expected, found = key, true
			}
		}
		if forward {
			it.Next(tran)
		} else {
			it.Prev(tran)
		}
		assert.T(t).Msg("seed", seed).This(it.Eof()).Is(!found)
		first, last := cur, expected
		if rewound {
			first = org
			if !forward {
				first = end
			}
		}
		if !found {
			last = end
			if !forward {
				last = org
			}
		}
		if !forward {
			first, last = last, first
		}
		assert.T(t).Msg("seed", seed).This(from).Is(first)
		assert.T(t).Msg("seed", seed).This(to).Is(last)
		if !found {
			it.Rewind()
			rewound = true
			continue
		}
		rewound = false
		key, off := it.Cur()
		assert.T(t).Msg("seed", seed).This(key).Is(expected)
		assert.T(t).Msg("seed", seed).This(off).Is(model[key])
		cur = key
	}
}

type readsTran struct {
	testTran
	read func(from, to string)
}

func (t *readsTran) ReadRange(_ string, _ int, from, to Key) {
	t.read(from.String(), to.String())
}

// TestOverIterReverseThenModify is for a bug where the slow path
// used an out of date curKey, and skipped the row it matched.
func TestOverIterReverseThenModify(t *testing.T) {
	test := func(btKeys []string, layerKey, mutKey string, dir1, dir2 func(*OverIter, OiTran)) {
		t.Helper()
		b := btree.NewBuilder(stor.HeapStor(8192))
		for i, key := range btKeys {
			assert.That(b.Add(key, uint64(i+1)))
		}
		layer := &ixbuf.T{}
		layer.Insert(layerKey, 8)
		ov := (&Overlay{bt: b.Finish(), layers: []*ixbuf.T{layer}}).Mutable()
		tran := &testTran{getIndex: func() *Overlay { return ov }}
		it := NewOverIter("", 0)
		// not using Cur because that updates curKey
		dir1(it, tran)
		assert.T(t).This(it.CurOff()).Is(8)
		dir1(it, tran)
		dir1(it, tran)
		dir2(it, tran)
		ov.Insert(mutKey, 9)
		dir2(it, tran)
		assert.T(t).This(it.CurOff()).Is(8)
		dir2(it, tran)
		assert.T(t).This(it.CurOff()).Is(9)
	}
	test([]string{"a", "b"}, "z", "zz", (*OverIter).Prev, (*OverIter).Next)
	test([]string{"y", "z"}, "b", "a", (*OverIter).Next, (*OverIter).Prev)
}

// TestOverIterRandomModify compares OverIter to a simple model,
// with changes to mut and direction reversals.
// It mostly avoids Cur because that updates curKey.
func TestOverIterRandomModify(t *testing.T) {
	const nkeys = 30
	mkkey := func(i int) string { return fmt.Sprintf("key%02d", i) }
	ntimes := 20000
	if testing.Short() {
		ntimes = 2000
	}
	for seed := range ntimes {
		rng := rand.New(rand.NewPCG(uint64(seed), 1234))
		model := [nkeys]uint64{} // offsets, 0 if it does not exist
		b := btree.NewBuilder(stor.HeapStor(8192))
		layer := &ixbuf.T{}
		for i := range nkeys {
			off := uint64(i + 1)
			switch rng.IntN(6) {
			case 0, 1:
				assert.That(b.Add(mkkey(i), off))
				model[i] = off
			case 2:
				layer.Insert(mkkey(i), off)
				model[i] = off
			}
		}
		ov := (&Overlay{bt: b.Finish(), layers: []*ixbuf.T{layer}}).Mutable()
		nextOff := uint64(nkeys + 1)
		var from, to string
		tran := &readsTran{testTran: testTran{getIndex: func() *Overlay { return ov }},
			read: func(f, t string) { from, to = f, t }}
		it := NewOverIter("", 0)
		forward := rng.IntN(2) == 1
		pos := -1
		if !forward {
			pos = nkeys
		}
		key := func(i int) string {
			switch i {
			case -1:
				return ixkey.Min
			case nkeys:
				return ixkey.Max
			}
			return mkkey(i)
		}
		for range 40 {
			switch rng.IntN(8) {
			case 0, 1:
				if i := rng.IntN(nkeys); model[i] == 0 {
					ov.Insert(mkkey(i), nextOff)
					model[i] = nextOff
					nextOff++
				} else {
					ov.Delete(mkkey(i), model[i])
					model[i] = 0
				}
			case 2, 3:
				if it.HasCur() {
					forward = !forward
				}
			}
			prev := pos
			if forward {
				it.Next(tran)
				for pos++; pos < nkeys && model[pos] == 0; pos++ {
				}
				assert.T(t).Msg("seed", seed).This(from).Is(key(prev))
				assert.T(t).Msg("seed", seed).This(to).Is(key(pos))
			} else {
				it.Prev(tran)
				for pos--; pos >= 0 && model[pos] == 0; pos-- {
				}
				assert.T(t).Msg("seed", seed).This(from).Is(key(pos))
				assert.T(t).Msg("seed", seed).This(to).Is(key(prev))
			}
			if pos < 0 || nkeys <= pos {
				assert.T(t).Msg("seed", seed).That(it.Eof())
				break
			}
			assert.T(t).Msg("seed", seed).That(!it.Eof())
			assert.T(t).Msg("seed", seed).This(it.CurOff()).Is(model[pos])
			if rng.IntN(8) == 0 {
				k, _ := it.Cur()
				assert.T(t).This(k).Is(mkkey(pos))
			}
		}
	}
}

func TestOverIterLazyKeyAllocation(t *testing.T) {
	b := btree.NewBuilder(stor.HeapStor(8192))
	for i := range 1000 {
		assert.That(b.Add(fmt.Sprintf("key%04d", i), uint64(i+1)))
	}
	layer := &ixbuf.T{}
	layer.Insert("z", 9999)
	ov := &Overlay{bt: b.Finish(), layers: []*ixbuf.T{layer}}
	tran := &benchTran{ov: ov}
	for _, step := range []func(*OverIter, OiTran){
		(*OverIter).Next, (*OverIter).Prev} {
		for _, it := range []*OverIter{
			NewReadOverIter(tran, "", 0), NewOverIter("", 0)} {
			step(it, tran)
			step(it, tran)
			allocs := testing.AllocsPerRun(500, func() { step(it, tran) })
			assert.T(t).This(allocs).Is(0.0)
			assert.T(t).That(!it.Eof())
		}
	}
}

func TestReadOverIterTranChanged(t *testing.T) {
	ov := OverlayFor(btree.CreateBtree(stor.HeapStor(8192)))
	getIndex := func() *Overlay { return ov }
	tran := &testTran{getIndex: getIndex, num: 1}
	tran2 := &testTran{getIndex: getIndex, num: 2}
	it := NewReadOverIter(tran, "", 0)
	it.Next(tran)
	assert.T(t).This(func() { it.Next(tran2) }).Panics("tran changed")
	assert.T(t).This(func() { it.Prev(tran2) }).Panics("tran changed")
}

// BenchmarkOverIterSingle benchmarks iteration when singleIter optimization applies
// i.e., when there are no layers and mut is empty (read-only transactions)
func BenchmarkOverIterSingle(b *testing.B) {
	const nrecs = 1000
	bldr := btree.NewBuilder(stor.HeapStor(8192))
	for i := 1; i <= nrecs; i++ {
		// Zero-pad to ensure lexicographic order matches numeric order
		key := strconv.Itoa(i*10 + 100000) // e.g., "100010", "100020", etc.
		bldr.Add(key, uint64(i))
	}
	bt := bldr.Finish()
	ov := &Overlay{bt: bt, layers: []*ixbuf.T{{}}} // single empty layer, no mut
	tran := &testTran{getIndex: func() *Overlay { return ov }}

	b.Run("Next single", func(b *testing.B) {
		for b.Loop() {
			it := NewOverIter("", 0)
			for it.Next(tran); !it.Eof(); it.Next(tran) {
			}
		}
	})

	b.Run("Prev single", func(b *testing.B) {
		for b.Loop() {
			it := NewOverIter("", 0)
			for it.Prev(tran); !it.Eof(); it.Prev(tran) {
			}
		}
	})
}

// go test ./db19/index -run=^$ -fuzz=FuzzSkipScanIter

func FuzzSkipScanIter(f *testing.F) {
	itertest.SkipScanTest(f, makeIter)
}

func makeIter(keys []itertest.KeyOff) itertest.Iter {
	defer btree.SetSplit(btree.SetSplit(7)) // ???

	var seed1, seed2 uint64 = 123, 456
	if len(keys) > 0 {
		seed1 = hash.String(keys[len(keys)-1].Key)
		seed2 = uint64(len(keys)) * hash.String(keys[0].Key)
	}
	rng := rand.New(rand.NewPCG(seed1, seed2))

	nbtree := 0
	if len(keys) > 0 {
		nbtree = rng.IntN(len(keys))
	}
	nlayers := rng.IntN(3) + 1
	btreeStart := len(keys) - nbtree
	layers := make([]*ixbuf.T, nlayers)
	for i := range nlayers {
		layers[i] = &ixbuf.T{}
	}
	// The last nbtree (>= nExtra) keys are sorted in place and added to the btree.
	// Some btree entries are written with +10000 and paired with either:
	// - a layer update back to the original offset, or
	// - a layer tombstone (delete)
	sort.Slice(keys[btreeStart:], func(i, j int) bool {
		return keys[btreeStart+i].Key < keys[btreeStart+j].Key
	})
	b := btree.NewBuilder(stor.HeapStor(8192))
	for i := btreeStart; i < len(keys); i++ {
		k := &keys[i]
		off := k.Off
		r := rng.IntN(7)
		if r == 3 && len(keys) > 10 {
			// delete
			layers[rng.IntN(nlayers)].Insert(k.Key, k.Off|ixbuf.Delete)
			k.Off = 0 // zero so caller can remove with DeleteFunc
		} else if r == 5 {
			// update
			layers[rng.IntN(nlayers)].Insert(k.Key, k.Off|ixbuf.Update)
			off += 10000
		}
		assert.That(b.Add(k.Key, off))
	}
	bt := b.Finish()
	// First portion goes into ixbuf layers.
	for _, k := range keys[:btreeStart] {
		layers[rng.IntN(nlayers)].Insert(k.Key, k.Off)
	}

	ov := &Overlay{bt: bt, layers: layers}
	tran := &testTran{getIndex: func() *Overlay { return ov }}
	it := NewOverIter("", 0)
	if rng.IntN(2) == 1 {
		it = NewReadOverIter(tran, "", 0)
	}
	return &testIter{OverIter: it, tran: tran}
}

type testIter struct {
	*OverIter
	tran OiTran
}

func (ti *testIter) Next() {
	ti.OverIter.Next(ti.tran)
}

func (ti *testIter) Prev() {
	ti.OverIter.Prev(ti.tran)
}
