// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package ixbuf

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/apmckinlay/gsuneido/db19/index/iface"
	"github.com/apmckinlay/gsuneido/db19/index/itertest"
	"github.com/apmckinlay/gsuneido/db19/index/ixkey"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/str"
)

func TestInsert(t *testing.T) {
	r := str.UniqueRandom(4, 8)
	const nkeys = 16000
	ib := &ixbuf{}
	for i := range nkeys {
		ib.Insert(r(), uint64(i+1))
	}
	assert.T(t).This(ib.size).Is(nkeys)
	// ib.stats()
	ib.Check()
}

func TestBig(t *testing.T) {
	big := &ixbuf{}
	r := str.UniqueRandom(4, 8)
	n := 256
	if testing.Short() {
		n = 64
	}
	const m = 1000
	for range n {
		ib := &ixbuf{}
		for i := range m {
			ib.Insert(r(), uint64(i+1))
		}
		big = Merge(big, ib)
	}
	assert.T(t).This(big.size).Is(n * m)
	// big.stats()
	big.Check()
}

func BenchmarkInsert(b *testing.B) {
	const nkeys = 100
	keys := make([]string, nkeys)
	r := str.UniqueRandom(4, 32)
	for i := range nkeys {
		keys[i] = r()
	}

	for b.Loop() {
		Ib = &ixbuf{}
		for j := range nkeys {
			Ib.Insert(keys[j], uint64(j+1))
		}
	}
}

var Ib *ixbuf

func TestMerge(t *testing.T) {
	assert := assert.T(t).This

	ib := Merge(&ixbuf{}, &ixbuf{}, &ixbuf{})
	assert(ib.size).Is(0)

	a := &ixbuf{}
	a.Insert("a", 1)
	ib = Merge(&ixbuf{}, a, &ixbuf{})
	assert(ib.size).Is(1)

	b := &ixbuf{}
	b.Insert("b", 2)
	ib = Merge(b, &ixbuf{}, a)
	assert(ib.size).Is(2)
	assert(len(ib.chunks)).Is(1)
	// x.print()
	ib.Check()

	c := &ixbuf{}
	for i := range 25 {
		c.Insert(strconv.Itoa(i), uint64(i+1))
	}
	ib = Merge(b, c, a)
	assert(ib.size).Is(a.size + b.size + c.size)
	// x.print()
	ib.Check()

	a.Insert("c", 3)
	b.Insert("d", 4)
	ib = Merge(b, a)
	// x.print()
	assert(ib.size).Is(4)
	assert(len(ib.chunks)).Is(1)
	ib.Check()

	r := str.UniqueRandom(4, 8)
	gen := func(nkeys int) *ixbuf {
		t := &ixbuf{}
		for range nkeys {
			t.Insert(r(), 1)
		}
		// t.print()
		t.Check()
		return t
	}
	a = gen(1000)
	b = gen(100)
	c = gen(10)
	ib = Merge(a, b, c)
	// x.print()
	assert(ib.size).Is(a.size + b.size + c.size)
	ib.Check()
	a.Check()
	b.Check()
	c.Check()
}

func TestMergeBug(*testing.T) {
	a := &ixbuf{}
	a.Insert("a", 1)
	a.Insert("d", 1)
	b := &ixbuf{}
	b.Insert("b", 1)
	b.Insert("c", 1)
	c := &ixbuf{}
	c.Insert("e", 1)
	c.Insert("f", 1)
	x := Merge(a, b, c)
	// x.print()
	x.Check()
}

func TestMergeRandom(*testing.T) {
	n := 100_000
	if testing.Short() {
		n = 1000
	}
	var data chunk
	ib := &ixbuf{}
	var s slot
	r := str.UniqueRandom(4, 8)
	for range n {
		nacts := rand.IntN(11)
		x := &ixbuf{}
		for range nacts {
			k := rand.IntN(4)
			switch {
			case k == 0 || k == 1 || len(data) == 0: // add
				s = slot{key: r(), off: uint64(rand.Uint32())}
				// fmt.Println("add", s)
				data = append(data, s)
				x.Insert(s.key, s.off)
			case k == 2: // update
				i := rand.IntN(len(data))
				data[i].off = uint64(rand.Uint32())
				s = data[i]
				// fmt.Println("update", s)
				x.Update(s.key, s.off)
			case k == 3: // delete
				i := rand.IntN(len(data))
				s = data[i]
				// fmt.Println("delete", s)
				data[i] = data[len(data)-1]
				data = data[:len(data)-1]
				x.Delete(s.key, s.off)
			}
		}
		// fmt.Println(x)
		ib = Merge(ib, x)
		// fmt.Println("=", ib)
		// fmt.Println(len(data), data)
		assert.This(ib.Len()).Is(len(data))
	}
	assert.This(ib.Len()).Is(len(data))
	slices.SortFunc(data, func(a, b slot) int {
		return strings.Compare(a.key, b.key)
	})
	i := 0
	iter := ib.Iter()
	for k, o, ok := iter(); ok; k, o, ok = iter() {
		assert.This(k).Is(data[i].key)
		assert.This(o).Is(data[i].off)
		i++
	}
}

func TestMergeMore(t *testing.T) {
	const n = 10
	keys := make([]string, n)
	adrs := make([]uint64, n)
	nextadr := 1
	loops := 1000000
	if testing.Short() {
		loops = 10000
	}

	gen := func() *ixbuf {
		size := rand.IntN(10)
		ib := &ixbuf{}
		for range size {
			i := rand.IntN(n)
			if keys[i] == "" { // insert
				keys[i] = strconv.Itoa(i)
				adrs[i] = uint64(nextadr)
				nextadr++
				ib.Insert(keys[i], adrs[i])
			} else if rand.IntN(2) == 0 { // update
				adrs[i] = uint64(nextadr)
				nextadr++
				ib.Update(keys[i], adrs[i])
			} else { // delete
				ib.Delete(keys[i], adrs[i])
				keys[i] = ""
				adrs[i] = 0
			}
		}
		return ib
	}
	for range loops {
		nextadr = 1
		clear(keys)
		clear(adrs)
		a := gen()
		b := gen()
		c := gen()
		d := gen()
		ib := Merge(a, b, c, d)
		iter := ib.Iter()
		i := 0
		for {
			key, adr, ok := iter()
			if !ok {
				break
			}
			for i < n && keys[i] == "" {
				i++
			}
			assert.This(key).Is(keys[i])
			assert.This(adr).Is(adrs[i])
			i++
		}
	}
}

func TestMergeUneven(*testing.T) {
	r := str.UniqueRandom(4, 8)
	gen := func(nkeys int) *ixbuf {
		ib := &ixbuf{}
		for range nkeys {
			ib.Insert(r(), 1)
		}
		return ib
	}
	x := gen(1000)
	y := gen(1)
	Merge(x, y)
}

func TestMergeUpdate(t *testing.T) {
	a := &ixbuf{}
	a.Insert("a", 1)
	a.Insert("b", 2)
	a.Insert("c", 3)
	a.Insert("d", 4)
	b := &ixbuf{}
	b.Update("b", 22)
	b.Delete("c", 3)
	x := Merge(a, b)
	assert.T(t).This(x.String()).Is("a+1 b+22 d+4")
}

// TestMergeLayers merges random layers and compares the result
// to combining the entries for each key one at a time
func TestMergeLayers(t *testing.T) {
	n := uint64(5000)
	if testing.Short() {
		n = 500
	}
	for seed := range n {
		r := rand.New(rand.NewPCG(seed, 0))
		layers := randLayers(r)
		expected := map[string]uint64{}
		before := make([]string, len(layers))
		for i, ib := range layers {
			before[i] = ib.String()
			iter := ib.Iter()
			for key, off, ok := iter(); ok; key, off, ok = iter() {
				if prev, exists := expected[key]; exists {
					off, _ = Combine(prev, off)
				}
				if off == 0 {
					delete(expected, key)
				} else {
					expected[key] = off
				}
			}
		}

		ib := Merge(layers...)

		ib.Check()
		assert.T(t).Msg("seed", seed).This(ib.Len()).Is(len(expected))
		iter := ib.Iter()
		for key, off, ok := iter(); ok; key, off, ok = iter() {
			assert.T(t).Msg("seed", seed, "key", key).
				This(off).Is(expected[key])
		}
		for i, ib := range layers {
			if ib.String() != before[i] {
				t.Fatal("seed", seed, "Merge modified its input")
			}
		}
	}
}

// randLayers returns the layers for a random valid sequence of changes.
// The first layer is usually larger, like the base layer in an Overlay.
func randLayers(r *rand.Rand) []*ixbuf {
	nkeys := 1 + r.IntN([]int{5, 50, 500, 5000}[r.IntN(4)])
	inBtree := r.IntN(3) == 0 // if true, all the keys initially exist
	exists := map[int]bool{}
	layers := make([]*ixbuf, 2+r.IntN(5))
	for i := range layers {
		nacts := r.IntN(20)
		if i == 0 || r.IntN(8) == 0 {
			nacts = r.IntN(nkeys * 2)
		}
		ib := &ixbuf{}
		for range nacts {
			k := r.IntN(nkeys)
			key := fmt.Sprintf("%04d", k)
			off := uint64(1 + r.IntN(1_000_000))
			ex, ok := exists[k]
			if !ok {
				ex = inBtree
			}
			switch {
			case !ex:
				ib.Insert(key, off)
				exists[k] = true
			case r.IntN(2) == 0:
				ib.Update(key, off)
			default:
				ib.Delete(key, off)
				exists[k] = false
			}
		}
		layers[i] = ib
	}
	return layers
}

// TestMergeShares repeatedly merges one key into a larger ixbuf
// and checks that almost all the chunks are shared,
// and that small chunks do not accumulate
func TestMergeShares(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	ib := &ixbuf{}
	for ib.Len() < 20_000 {
		ib.Insert(strconv.Itoa(r.Int()), 1)
	}
	nmerges := 1000
	copied := 0
	for range nmerges {
		shared := map[*slot]bool{}
		for _, c := range ib.chunks {
			shared[&c[0]] = true
		}
		x := &ixbuf{}
		x.Insert(strconv.Itoa(r.Int()), 1)
		ib = Merge(ib, x)
		for _, c := range ib.chunks {
			if !shared[&c[0]] {
				copied++
			}
		}
	}
	// normally one chunk is copied, or two if it splits
	if copied > 2*nmerges {
		t.Error("copied", copied, "chunks in", nmerges, "merges")
	}
	small := 0
	for _, c := range ib.chunks {
		if len(c) < goal(ib.size)/2 {
			small++
		}
	}
	if small > len(ib.chunks)/10 {
		t.Error(small, "of", len(ib.chunks), "chunks are small")
	}
}

func BenchmarkMerge(b *testing.B) {
	r := str.UniqueRandom(4, 8)
	gen := func(nkeys int) *ixbuf {
		ib := &ixbuf{}
		for range nkeys {
			ib.Insert(r(), 1)
		}
		return ib
	}
	for _, n := range []int{1000, 100_000} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			x := gen(n)
			for range 1000 { // like the base layer after many merges
				x = Merge(x, gen(1))
			}
			y := gen(1)
			for b.Loop() {
				Ib = Merge(x, y)
			}
		})
	}
	// similar sized layers with random keys, so runs are short
	// and there is little or nothing to share
	for _, nlayers := range []int{2, 5} {
		for _, n := range []int{10, 1000, 20_000} {
			b.Run(fmt.Sprintf("interleaved/%dx%d", nlayers, n), func(b *testing.B) {
				layers := make([]*ixbuf, nlayers)
				for i := range layers {
					layers[i] = gen(n)
				}
				for b.Loop() {
					Ib = Merge(layers...)
				}
			})
		}
	}
	// inserts and then updates of all or most of the same keys
	for _, pct := range []int{100, 90} {
		for _, n := range []int{10, 1000, 20_000} {
			b.Run(fmt.Sprintf("update%d/%d", pct, n), func(b *testing.B) {
				x := gen(n)
				y := &ixbuf{}
				i := 0
				iter := x.Iter()
				for key, off, ok := iter(); ok; key, off, ok = iter() {
					if i%100 < pct {
						y.Update(key, off+1)
					}
					i += 37 // spread out the ones that are skipped
				}
				for b.Loop() {
					Ib = Merge(x, y)
				}
				assert.That(Ib.Len() == n)
			})
		}
	}
	// inserts and then deletes of the same keys, so the result is empty
	for _, n := range []int{10, 1000, 20_000} {
		b.Run(fmt.Sprintf("cancel/%d", n), func(b *testing.B) {
			x := gen(n)
			y := &ixbuf{}
			iter := x.Iter()
			for key, off, ok := iter(); ok; key, off, ok = iter() {
				y.Delete(key, off)
			}
			for b.Loop() {
				Ib = Merge(x, y)
			}
			assert.That(Ib.Len() == 0)
		})
	}
}

func TestGoal(t *testing.T) {
	assert.T(t).This(goal(0)).Is(24) // min
	assert.T(t).This(goal(100)).Is(24)
	assert.T(t).This(goal(1000)).Is(48)
	assert.T(t).This(goal(4000)).Is(96)
}

func TestDelete(t *testing.T) {
	const nkeys = 1000
	r := str.UniqueRandom(4, 8, 12345)
	ib := &ixbuf{}
	for range nkeys {
		ib.Insert(r(), 1)
	}
	r = str.UniqueRandom(4, 8, 12345)
	for range nkeys {
		ib.Delete(r(), 1)
		ib.Check()
	}
	assert.T(t).This(len(ib.chunks)).Is(0)
}

func TestLookup(*testing.T) {
	const nkeys = 1000
	r := str.UniqueRandom(4, 8, 12345)
	ib := &ixbuf{}
	for i := 1; i < nkeys; i++ {
		ib.Insert(r(), uint64(i))
	}
	r = str.UniqueRandom(4, 8, 12345)
	for i := 1; i < nkeys; i++ {
		k := r()
		assert.This(ib.Lookup(k)).Is(i)
		assert.This(ib.Lookup(k + " ")).Is(0)
		assert.This(ib.Lookup(k + "~")).Is(0)
	}
	for range nkeys {
		assert.This(ib.Lookup(r())).Is(0) // nonexistent
	}
}

func TestIter(t *testing.T) {
	ib := &ixbuf{}
	iter := ib.Iter()
	_, _, ok := iter()
	assert.That(!ok)
	const nkeys = 1000
	for i := nkeys; i < nkeys*2; i++ {
		ib.Insert(strconv.Itoa(i), 1)
	}
	iter = ib.Iter()
	for i := nkeys; i < nkeys*2; i++ {
		key, _, ok := iter()
		assert.That(ok)
		assert.T(t).This(key).Is(strconv.Itoa(i))
	}
	_, _, ok = iter()
	assert.That(!ok)
}

func TestIterator(t *testing.T) {
	assert := assert.T(t)
	const eof = -1
	ib := &ixbuf{}
	it := ib.Iterator()
	test := func(expected int) {
		t.Helper()
		if expected == eof {
			assert.That(it.Eof())
		} else {
			key, off := it.Cur()
			assert.This(key).Is(strconv.Itoa(expected))
			assert.This(off).Is(uint64(expected))
		}
	}
	testNext := func(expected int) { t.Helper(); it.Next(); test(expected) }
	testPrev := func(expected int) { t.Helper(); it.Prev(); test(expected) }

	testNext(eof)
	it.Rewind()
	testPrev(eof)
	it.Rewind()
	testNext(eof)
	testPrev(eof)

	for i := 1; i < 10; i++ {
		ib.Insert(strconv.Itoa(i), uint64(i))
	}
	it.Rewind()
	for i := 1; i < 10; i++ {
		testNext(i)
	}
	testNext(eof)

	it.Rewind()
	for i := 9; i >= 1; i-- {
		testPrev(i)
	}
	testPrev(eof)

	it.Rewind()
	testNext(1)
	testPrev(eof) // stick at eof
	testPrev(eof)
	testNext(eof)

	it.Rewind()
	testPrev(9)
	testPrev(8)
	testPrev(7)
	testNext(8)
	testNext(9) // last
	testPrev(8)

	// Seek to nonexistent
	it.Seek("00")
	test(1) // leaves us on next
	it.Seek("99")
	test(9) // or last
}

func TestIteratorEofSentinel(t *testing.T) {
	// After Next or Prev hits eof, Cur() must return (ixkey.Max, 0).
	// This sentinel allows minIter in overiter to work without eof checks.
	assert := assert.T(t)
	ib := &ixbuf{}
	ib.Insert("a", 42)
	it := ib.Iterator()
	it.Next() // lands on "a"
	it.Next() // hits eof
	assert.That(it.Eof())
	key, off := it.Cur()
	assert.This(key).Is(ixkey.Max)
	assert.This(off).Is(uint64(0))

	// After Prev hits eof, Cur() must also return (ixkey.Max, 0).
	it.Rewind()
	it.Prev() // lands on "a"
	it.Prev() // hits eof
	assert.That(it.Eof())
	key, off = it.Cur()
	assert.This(key).Is(ixkey.Max)
	assert.This(off).Is(uint64(0))
}

func TestIterRange(t *testing.T) {
	ib := &ixbuf{}
	data := strings.FieldsSeq("a b c d e f g h")
	for d := range data {
		ib.Insert(d, 1)
	}
	it := ib.Iterator().(*Iterator)
	test := func(fn func(), expected string) {
		fn()
		assert.That(it.state.Within())
		assert.This(it.cur.key).Is(expected)
	}
	test(it.Next, "a")
	it.Rewind()
	test(it.Prev, "h")

	it.Range(Range{Org: "c", End: ixkey.Max})
	test(it.Next, "c")
	it.Range(Range{Org: "c+", End: ixkey.Max})
	test(it.Next, "d")

	it.Range(Range{End: "f"})
	test(it.Prev, "e")
	it.Range(Range{End: "f+"})
	test(it.Prev, "f")

	it.Range(Range{Org: "c", End: "g"})
	test(it.Next, "c")
	test(it.Next, "d")
	test(it.Next, "e")
	test(it.Next, "f")
	it.Next()
	assert.T(t).That(it.Eof())

	it.Rewind()
	test(it.Prev, "f")
	test(it.Prev, "e")
	test(it.Prev, "d")
	test(it.Prev, "c")
	it.Prev()
	assert.T(t).That(it.Eof())

	it.Range(Range{Org: "c", End: "g"})
	it.Seek("c")
	assert.T(t).This(it.cur.key).Is("c")
	it.Seek("b")
	assert.T(t).That(it.Eof())
	it.Seek("f")
	assert.T(t).This(it.cur.key).Is("f")
	it.Seek("g")
	assert.T(t).That(it.Eof())
}

func TestIxbufSearch(t *testing.T) {
	ib := &ixbuf{}
	ib.Insert("a\x00\x001", 11)
	ib.Insert("b\x00\x002", 22)
	_, _, i := ib.search("a")
	assert.T(t).This(i).Is(0)
	_, _, i = ib.search("a\x00\x00\xff")
	assert.T(t).This(i).Is(1)
}

func TestSkipScanNext(t *testing.T) {
	ib := &ixbuf{}
	rows := [][2]string{
		{"a", "01"}, {"a", "03"}, {"a", "05"},
		{"b", "02"}, {"b", "04"},
		{"c", "00"}, {"c", "03"},
		{"d", "02"},
	}
	for i, r := range rows {
		ib.Insert(ixkey.CompKey(r[0], r[1]), uint64(i+1))
	}
	it := ib.Iterator().(*Iterator)
	it.SkipScan(iface.All, Range{Org: "02", End: "04"}, 1)

	var got []string
	for it.Next(); !it.Eof(); it.Next() {
		f, s := ixkey.SplitPrefixSuffix(it.Key(), 1)
		got = append(got, f+":"+s)
	}
	assert.T(t).This(got).Is([]string{"a:03", "b:02", "c:03", "d:02"})
}

func TestSkipScanSeekPastLastGroup(t *testing.T) {
	itertest.SkipScanSeekPastLastGroupTest(t, makeIter)
}

func TestSkipScanEmptyPrefix(t *testing.T) {
	itertest.SkipScanEmptyPrefixTest(t, makeIter)
}

func TestSkipScanEmptyPrefixPrev(t *testing.T) {
	itertest.SkipScanEmptyPrefixPrevTest(t, makeIter)
}

func TestSkipScanNoMatches(t *testing.T) {
	ib := &ixbuf{}
	ib.Insert(ixkey.CompKey("a", "01"), 1)
	ib.Insert(ixkey.CompKey("b", "01"), 2)
	it := ib.Iterator().(*Iterator)
	it.SkipScan(iface.All, Range{Org: "02", End: "03"}, 1)
	it.Next()
	assert.T(t).That(it.Eof())
}

func TestSkipScanPrev(t *testing.T) {
	ib := &ixbuf{}
	rows := [][2]string{
		{"a", "01"}, {"a", "03"}, {"a", "05"},
		{"b", "02"}, {"b", "04"},
		{"c", "00"}, {"c", "03"},
		{"d", "02"},
	}
	for i, r := range rows {
		ib.Insert(ixkey.CompKey(r[0], r[1]), uint64(i+1))
	}
	it := ib.Iterator().(*Iterator)
	it.SkipScan(iface.All, Range{Org: "02", End: "04"}, 1)

	var got []string
	for it.Prev(); !it.Eof(); it.Prev() {
		f, s := ixkey.SplitPrefixSuffix(it.Key(), 1)
		got = append(got, f+":"+s)
	}
	assert.T(t).This(got).Is([]string{"d:02", "c:03", "b:02", "a:03"})
}

func TestSkipScanNextMultiPrefix(t *testing.T) {
	ib := &ixbuf{}
	rows := [][3]string{
		{"a", "x", "01"}, {"a", "x", "03"}, {"a", "x", "05"},
		{"a", "y", "02"}, {"a", "y", "04"},
		{"b", "x", "03"},
		{"b", "y", "00"}, {"b", "y", "02"},
	}
	for i, r := range rows {
		ib.Insert(ixkey.CompKey(r[0], r[1], r[2]), uint64(i+1))
	}
	it := ib.Iterator().(*Iterator)
	it.SkipScan(iface.All, Range{Org: "02", End: "04"}, 2)

	var got []string
	for it.Next(); !it.Eof(); it.Next() {
		p, s := ixkey.SplitPrefixSuffix(it.Key(), 2)
		got = append(got, p+":"+s)
	}
	assert.T(t).This(got).Is([]string{
		ixkey.CompKey("a", "x") + ":03",
		ixkey.CompKey("a", "y") + ":02",
		ixkey.CompKey("b", "x") + ":03",
		ixkey.CompKey("b", "y") + ":02",
	})
}

func TestSkipScanRangeDisablesSkipScan(t *testing.T) {
	ib := &ixbuf{}
	ib.Insert(ixkey.CompKey("a", "01"), 1)
	ib.Insert(ixkey.CompKey("a", "02"), 2)
	ib.Insert(ixkey.CompKey("b", "01"), 3)
	it := ib.Iterator().(*Iterator)

	it.SkipScan(iface.All, Range{Org: "01", End: "03"}, 1)
	it.Next()
	assert.T(t).That(!it.Eof())

	// Range() disables skip scan and returns to normal range mode
	it.Range(Range{Org: ixkey.CompKey("a", "02"), End: ixkey.CompKey("a", "03")})
	it.Next()
	assert.T(t).That(!it.Eof())
	f, s := ixkey.SplitPrefixSuffix(it.Key(), 1)
	assert.T(t).This(f).Is("a")
	assert.T(t).This(s).Is("02")
	it.Next()
	assert.T(t).That(it.Eof())
}

func TestSkipScanPrevGroupOutOfRange(t *testing.T) {
	// group "a" has only keys with suffix >= End; Prev should return eof
	// (exercises the eof path in skipRetreatToMatch after skipSeekGroupEnd)
	ib := &ixbuf{}
	ib.Insert(ixkey.CompKey("a", "20"), 1)
	ib.Insert(ixkey.CompKey("a", "25"), 2)
	it := ib.Iterator().(*Iterator)
	it.SkipScan(iface.All, Range{Org: "08", End: "19"}, 1)
	it.Prev()
	assert.T(t).That(it.Eof())
}

func TestSkipScanPrefixRangeNext(t *testing.T) {
	ib := &ixbuf{}
	rows := [][2]string{
		{"a", "01"}, {"a", "03"},
		{"b", "02"},
		{"c", "03"},
		{"d", "02"},
	}
	for i, r := range rows {
		ib.Insert(ixkey.CompKey(r[0], r[1]), uint64(i+1))
	}
	it := ib.Iterator().(*Iterator)
	it.SkipScan(Range{Org: "b", End: "d"}, Range{Org: "02", End: "04"}, 1)

	var got []string
	for it.Next(); !it.Eof(); it.Next() {
		f, s := ixkey.SplitPrefixSuffix(it.Key(), 1)
		got = append(got, f+":"+s)
	}
	assert.T(t).This(got).Is([]string{"b:02", "c:03"})
}

func TestSkipScanPrefixRangePrev(t *testing.T) {
	ib := &ixbuf{}
	rows := [][2]string{
		{"a", "01"}, {"a", "03"},
		{"b", "02"},
		{"c", "03"},
		{"d", "02"},
	}
	for i, r := range rows {
		ib.Insert(ixkey.CompKey(r[0], r[1]), uint64(i+1))
	}
	it := ib.Iterator().(*Iterator)
	it.SkipScan(Range{Org: "b", End: "d"}, Range{Org: "02", End: "04"}, 1)

	var got []string
	for it.Prev(); !it.Eof(); it.Prev() {
		f, s := ixkey.SplitPrefixSuffix(it.Key(), 1)
		got = append(got, f+":"+s)
	}
	assert.T(t).This(got).Is([]string{"c:03", "b:02"})
}

func BenchmarkSkipScanBreakevenVsFullScan(b *testing.B) {
	// 32 groups × 500 records = 16k total, goal ≈ 192 => each group spans ~2-3 chunks
	const (
		groups          = 32
		recordsPerGroup = 500
		suffixWidth     = 4
		startSuffix     = 50
	)

	ib := &ixbuf{}
	for g := range groups {
		first := fmt.Sprintf("g%04d", g)
		for s := range recordsPerGroup {
			suffix := fmt.Sprintf("%0*d", suffixWidth, s)
			off := uint64(g*recordsPerGroup + s + 1)
			ib.Insert(ixkey.CompKey(first, suffix), off)
		}
	}

	widths := []int{50, 100, 150, 200, 250, 300, 350, 400, 450}
	maxWidth := widths[len(widths)-1]
	fullOrg := fmt.Sprintf("%0*d", suffixWidth, startSuffix)
	fullEnd := fmt.Sprintf("%0*d", suffixWidth, startSuffix+maxWidth)
	fullExpected := groups * maxWidth

	for _, width := range widths {
		endSuffix := startSuffix + width
		org := fmt.Sprintf("%0*d", suffixWidth, startSuffix)
		end := fmt.Sprintf("%0*d", suffixWidth, endSuffix)
		expected := groups * width

		b.Run(fmt.Sprintf("skip_w%03d", width), func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				it := ib.Iterator().(*Iterator)
				it.SkipScan(iface.All, Range{Org: org, End: end}, 1)
				n := 0
				for it.Next(); !it.Eof(); it.Next() {
					n++
				}
				if n != expected {
					b.Fatalf("skip scan width %d expected %d got %d", width, expected, n)
				}
			}
		})
	}

	b.Run("full_once", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			it := ib.Iterator()
			n := 0
			for it.Next(); !it.Eof(); it.Next() {
				_, suffix := ixkey.SplitPrefixSuffix(it.Key(), 1)
				if fullOrg <= suffix && suffix < fullEnd {
					n++
				}
			}
			if n != fullExpected {
				b.Fatalf("full scan expected %d got %d", fullExpected, n)
			}
		}
	})
}

// go test ./db19/index/ixbuf -run=^$ -fuzz=FuzzSkipScanIter

func FuzzSkipScanIter(f *testing.F) {
	itertest.SkipScanTest(f, makeIter)
}

func makeIter(keys []itertest.KeyOff) itertest.Iter {
	ib := &T{}
	for _, k := range keys {
		ib.Insert(k.Key, k.Off)
	}
	return ib.Iterator()
}

//-------------------------------------------------------------------

// func (ib *ixbuf) stats() {
// 	fmt.Println("size", ib.size, "chunks", len(ib.chunks),
// 		"avg size", int(ib.size)/len(ib.chunks), "goal", goal(ib.size)*2/3)
// }

// func chunkstr(c chunk) string {
// 	switch len(c) {
// 	case 0:
// 		return "empty"
// 	case 1:
// 		return fmt.Sprint(c[0].key)
// 	default:
// 		return fmt.Sprint(c[0].key, " -> ", c.lastKey(), " (", len(c), ")")
// 	}
// }
