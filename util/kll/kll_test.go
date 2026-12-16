// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package kll

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/bit"
	"github.com/apmckinlay/gsuneido/util/ints"
)

func TestInsertLevel0(t *testing.T) {
	sk := New[int]()
	sk.Insert(1)
	sk.Insert(2)
	assert.This(sk.Count()).Is(2)
	assert.This(sk.levels[0]).Is([]int{1, 2})
	// sk.print()
}

func TestInsertCompact(t *testing.T) {
	sk := New[int]()
	for i := range 202 {
		sk.Insert(i)
	}
	// sk.print()
	assert.This(len(sk.levels)).Is(2)
	assert.This(sk.levels[1]).Is([]int{201})
}

func TestQuery(t *testing.T) {
	sk := New[int]()
	for i := range 5000 {
		sk.Insert(int(bit.Shuffle16(uint16(i))))
	}
	// sk.print()
	m := sk.Query(0.5)
	// The sketch is randomized so tolerances are about 6 standard deviations
	// to avoid sporadic failures.
	assert.Msg(m - 32767).That(ints.Abs(m-32767) < 1700) // 2.6%, sd ~280

	sk = New[int]()
	for range 5000 {
		sk.Insert(rand.IntN(1000))
	}
	// sk.print()
	m = sk.Query(.5)
	assert.Msg(m - 500).That(ints.Abs(m-500) < 50) // 5%, sd ~8
}

func TestQuantiles(t *testing.T) {
	sk := New[int]()
	n := 50
	for range 1_000_000 {
		sk.Insert(rand.IntN(1000))
	}
	qs := sk.Quantiles(n)
	assert.This(len(qs)).Is(n)
	for i, v := range qs {
		q := float64(i) / float64(n-1)
		got := sk.Query(q)
		assert.Msg(i, v, got).This(v).Is(got)
	}
	assert.Msg(qs[0] - 0).That(qs[0] >= 0)
	assert.Msg(qs[n-1] - 999).That(qs[n-1] <= 999)
	// quantiles should be non-decreasing
	for i := 1; i < n; i++ {
		assert.Msg(i).That(qs[i-1] <= qs[i])
	}
}

func TestQuantiles2(t *testing.T) {
	sk := New[int]()
	r := 100
	for i := range r {
		sk.Insert(i)
	}
	n := 11
	qs := sk.Quantiles(n)
	assert.This(len(qs)).Is(n)
	fmt.Println(qs)
	for i, v := range qs {
		q := float64(i) / float64(n-1)
		got := sk.Query(q)
		assert.Msg(i, v, got).This(v).Is(got)
	}
	assert.That(qs[0] >= 0)
	assert.That(qs[n-1] <= r)
	// quantiles should be non-decreasing
	for i := 1; i < n; i++ {
		assert.Msg(i).That(qs[i-1] <= qs[i])
	}

	qs = sk.Quantiles(2)
	assert.This(qs).Is([]int{0, r - 1})
}

func TestQuantiles3(t *testing.T) {
	sk := New[int]()
	for i := range 51 {
		sk.Insert(i)
	}
	qs := sk.Quantiles(51)
	fmt.Println(qs[:10])
	fmt.Println(qs[10:20])
	fmt.Println(qs[20:30])
	fmt.Println(qs[30:40])
	fmt.Println(qs[40:50])
	fmt.Println(qs[50:])
}

func TestQuantiles4(t *testing.T) {
	sk := New[int]()
	for i := range 10 {
		sk.Insert(i)
	}
	qs := sk.Quantiles(51)
	fmt.Println(qs[:10])
	fmt.Println(qs[10:20])
	fmt.Println(qs[20:30])
	fmt.Println(qs[30:40])
	fmt.Println(qs[40:50])
	fmt.Println(qs[50:])
}

func TestQuantilesUnique(t *testing.T) {
	sk := New[int]()
	n := 100_000
	for i := range n {
		sk.Insert(i)
	}
	qs := sk.Quantiles(51)
	// compaction used to always drop the unpaired last element, biasing the
	// sketch low and padding the top quantiles with the same (maximum) value
	assert.That(qs[len(qs)-2] < qs[len(qs)-1])
	for i := 1; i < len(qs); i++ {
		assert.Msg(i).That(qs[i-1] <= qs[i])
	}
	for i, v := range qs {
		expected := i * (n - 1) / (len(qs) - 1)
		assert.Msg(i, v, expected).That(ints.Abs(v-expected) < n/50)
	}
}

func TestWeightConservation(t *testing.T) {
	sk := New[int]()
	for i := range 100_000 {
		sk.Insert(i)
	}
	total := 0
	for _, item := range sk.sortedItems() {
		total += item.weight
	}
	assert.Msg(total, sk.Count()).That(ints.Abs(total-sk.Count()) < sk.Count()/50)
}

func TestLarge(t *testing.T) {
	sk := New[int]()
	for range 1_000_000 {
		sk.Insert(rand.IntN(1000))
	}
	m := sk.Query(.5)
	assert.Msg(m - 500).That(ints.Abs(m-500) < 25) // 2.5%
}

func TestSample(t *testing.T) {
	test := func(rate int) {
		sk := New[int]()
		sk.sampleEvery = rate
		sampledCount := 0
		oddCount := 0
		evenCount := 0
		totalCount := 2048 // power of 2
		for i := range totalCount {
			sk.count = i + 1
			if sk.sample() {
				sampledCount++
				if i%2 == 0 {
					evenCount++
				} else {
					oddCount++
				}
			}
		}
		assert.This(sampledCount).Is(totalCount / rate)

		// Check randomness: roughly equal odd and even samples
		diff := ints.Abs(oddCount - evenCount)
		tolerance := sampledCount * 2 / 5 // 40%, sd is 16 of 256 at rate 8
		assert.Msg("rate", rate, "odd", oddCount, "even", evenCount).
			That(diff <= tolerance)
	}
	test(1)
	test(2)
	test(4)
	test(8)
}

func (sk *Sketch[T]) Print() {
	fmt.Println("Sketch count:", sk.count, "levels:", len(sk.levels))
	for h, level := range sk.levels {
		fmt.Println("  level", h, "capacity:", caps[h],
			"cap:", cap(level), "len:", len(level))
	}
	fmt.Println("  sample every:", sk.sampleEvery)
}
