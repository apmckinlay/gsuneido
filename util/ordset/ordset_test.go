// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package ordset

import (
	"fmt"
	"math/rand"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/str"
)

func TestRandom(t *testing.T) {
	var nGenerate = 250
	var nShuffle = 4
	if testing.Short() {
		nGenerate = 2
		nShuffle = 2
	}
	const n = nodeSize * 75
	data := make([]string, n)
	for range nGenerate {
		randKey := str.UniqueRandom(3, 10)
		for i := range n {
			data[i] = randKey()
		}
		for range nShuffle {
			rand.Shuffle(len(data),
				func(i, j int) { data[i], data[j] = data[j], data[i] })
			var x Set
			for _, k := range data {
				assert.That(x.Insert(k))
			}
			x.checkData(t, data)
		}
	}
}

func TestUnevenSplit(t *testing.T) {
	const n = nodeSize * 87 // won't fit without uneven splits
	data := make([]string, n)
	randKey := str.UniqueRandom(3, 10)
	for i := range n {
		data[i] = randKey()
	}
	sort.Strings(data)
	m := Set{}
	for _, k := range data {
		m.Insert(k)
	}
	m.checkData(t, data)
	m = Set{}
	for _, d := range slices.Backward(data) {
		m.Insert(d)
	}
	m.checkData(t, data)
}

func TestAnyInRange(t *testing.T) {
	assert := assert.T(t)
	const n = nodeSize * 80
	data := make([]string, n)
	randKey := str.UniqueRandom(3, 10)
	var x Set
	for i := range n {
		data[i] = randKey()
		x.Insert(data[i])
	}
	yes := func(d int) {
		t.Helper()
		assert.True(x.AnyInRange(data[d], data[d]))
		assert.True(x.AnyInRange(smaller(data[d]), data[d]))
		assert.True(x.AnyInRange(data[d], bigger(data[d])))
		assert.True(x.AnyInRange(smaller(data[d]), bigger(data[d])))
	}
	sort.Strings(data)
	yes(0)
	yes(n - 1)
	const ntimes = 1000
	for range ntimes {
		d := rand.Intn(n - 1)
		assert.False(x.AnyInRange(bigger(data[d]), smaller(data[d+1])))
		yes(rand.Intn(n))
		d = rand.Intn(n - 10)
		e := d + rand.Intn(10)
		assert.True(x.AnyInRange(smaller(data[d]), bigger(data[e])))
	}
}

func TestOverflow(t *testing.T) {
	if testing.Short() {
		t.SkipNow()
	}
	var x Set
	randKey := str.UniqueRandom(3, 10)
	for i := range 20000 {
		if !x.Insert(randKey()) {
			fmt.Println(i)
			break
		}
	}
}

func TestDups(t *testing.T) {
	for _, n := range []int{50, 5000} {
		var x Set
		seed := time.Now().UnixNano()
		randKey := str.UniqueRandom(3, 10, seed)
		for range n {
			assert.That(x.Insert(randKey()))
		}
		assert.This(x.Count()).Is(n)
		randKey = str.UniqueRandom(3, 10, seed)
		for range n {
			assert.That(x.Insert(randKey()))
		}
		assert.This(x.Count()).Is(n)
	}
}

// TestSmall exercises insertSmall and promote
func TestSmall(t *testing.T) {
	assert := assert.T(t)
	const chars = "abcdefghij"
	for range 10000 {
		var x Set
		in := map[string]bool{}
		for range rand.Intn(8) {
			k := chars[rand.Intn(len(chars)):][:1]
			in[k] = true
			assert.True(x.Insert(k))
			assert.This(x.Count()).Is(len(in))
		}
		for i := range chars {
			k := chars[i : i+1]
			assert.This(x.Contains(k)).Is(in[k])
			for j := i; j < len(chars); j++ {
				found := false
				for _, c := range chars[i : j+1] {
					found = found || in[string(c)]
				}
				assert.This(x.AnyInRange(k, chars[j:j+1])).Is(found)
			}
		}
	}
}

func TestEmptyKey(t *testing.T) {
	assert := assert.T(t)
	var x Set
	assert.True(x.Insert(""))
	assert.This(x.Count()).Is(1)
	assert.True(x.Contains(""))
	assert.True(x.AnyInRange("", ""))
	assert.True(x.Insert(""))
	assert.This(x.Count()).Is(1)
	assert.True(x.Insert("a"))
	assert.This(x.Count()).Is(2)
	assert.True(x.Contains(""))
	assert.True(x.Contains("a"))
}

func BenchmarkAnyInRangeSmall(b *testing.B) {
	var one, four Set
	one.Insert("customer:0020")
	for _, key := range []string{"customer:0020", "customer:0040", "customer:0060", "customer:0080"} {
		four.Insert(key)
	}

	bench := func(name string, set *Set, from, to string) {
		b.Helper()
		want := set.AnyInRange(from, to)
		b.Run(name, func(b *testing.B) {
			variants := []struct {
				name string
				fn   func(*Set, string, string) bool
			}{
				{"production", (*Set).AnyInRange},
				{"baseline", anyInRangeSmallBaseline},
				{"oneKey", anyInRangeSmallOneKey},
				{"unrolled", anyInRangeSmallUnrolled},
				{"fallthrough", anyInRangeSmallFallthrough},
			}
			for _, variant := range variants {
				b.Run(variant.name, func(b *testing.B) {
					if got := variant.fn(set, from, to); got != want {
						b.Fatalf("got %v, want %v", got, want)
					}
					for b.Loop() {
						variant.fn(set, from, to)
					}
				})
			}
		})
	}

	bench("1/hit", &one, "customer:0010", "customer:0030")
	bench("1/missBelow", &one, "customer:0000", "customer:0010")
	bench("1/missAbove", &one, "customer:0030", "customer:0040")
	bench("4/hitFirst", &four, "customer:0010", "customer:0030")
	bench("4/hitLast", &four, "customer:0070", "customer:0090")
	bench("4/missBelow", &four, "customer:0000", "customer:0010")
	bench("4/missGap", &four, "customer:0050", "customer:0059")
	bench("4/missAbove", &four, "customer:0090", "customer:0100")
}

// The baseline measures the small-set lookup without the production dispatch.
func anyInRangeSmallBaseline(set *Set, from, to string) bool {
	i := set.searchSmall(from)
	return i < set.nsmall && set.small[i] <= to
}

func anyInRangeSmallOneKey(set *Set, from, to string) bool {
	if set.nsmall == 1 {
		key := set.small[0]
		return from <= key && key <= to
	}
	return anyInRangeSmallBaseline(set, from, to)
}

func anyInRangeSmallUnrolled(set *Set, from, to string) bool {
	if set.nsmall == 0 {
		return false
	}
	if key := set.small[0]; key >= from {
		return key <= to
	}
	if set.nsmall == 1 {
		return false
	}
	if key := set.small[1]; key >= from {
		return key <= to
	}
	if set.nsmall == 2 {
		return false
	}
	if key := set.small[2]; key >= from {
		return key <= to
	}
	if set.nsmall == 3 {
		return false
	}
	key := set.small[3]
	return from <= key && key <= to
}

func anyInRangeSmallFallthrough(set *Set, from, to string) bool {
	switch set.nsmall {
	case 4:
		if key := set.small[3]; key <= to {
			return key >= from
		}
		fallthrough
	case 3:
		if key := set.small[2]; key <= to {
			return key >= from
		}
		fallthrough
	case 2:
		if key := set.small[1]; key <= to {
			return key >= from
		}
		fallthrough
	case 1:
		key := set.small[0]
		return key <= to && key >= from
	}
	return false
}

//-------------------------------------------------------------------

func (set *Set) checkData(t *testing.T, data []string) {
	for _, key := range data {
		assert.T(t).True(set.Contains(key))
		assert.T(t).False(set.Contains(smaller(key)))
		bgr := bigger(key)
		assert.T(t).False(set.Contains(bgr))
		assert.T(t).False(set.AnyInRange(bgr, bigger(bgr)))
	}
}

func bigger(s string) string {
	return s + " "
}

func smaller(s string) string {
	last := len(s) - 1
	return s[:last] + string(s[last]-1) + "~"
}
