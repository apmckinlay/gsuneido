// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package stats

import (
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestFaultHigh(t *testing.T) {
	var high faultHigh
	test := func(rate float64, expected bool) {
		t.Helper()
		assert.T(t).This(high.update(rate)).Is(expected)
	}
	test(0, false)
	test(9, false) // below minimum
	test(12, true)
	test(12, false)
	test(18, false) // not a significant increase
	test(23, false)
	test(24, true) // gradual increase still gets logged
	test(5, false)
	test(40, false)
	test(500, true)
	test(900, false)
}

func TestBulkReads(t *testing.T) {
	var b bulkReads
	test := func(expected bool) {
		t.Helper()
		assert.T(t).This(b.overlapped()).Is(expected)
	}
	test(false)
	// entirely between samples
	b.start()()
	test(true)
	test(false)
	// spanning several samples
	done := b.start()
	test(true)
	test(true)
	done()
	test(true)
	test(false)
	// concurrent
	done1 := b.start()
	done2 := b.start()
	done1()
	test(true)
	test(true)
	done2()
	test(true)
	test(false)
}

func TestMonitorFaults(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var rate, reported atomic.Int64
		var stop atomic.Bool
		var bulk bulkReads
		total := int64(0)
		prev := time.Now()
		faults := func() (int64, bool) {
			now := time.Now()
			total += rate.Load() * int64(now.Sub(prev).Seconds())
			prev = now
			return total, !stop.Load()
		}
		go monitorFaults(faults, &bulk, func(rate float64) {
			reported.Store(int64(rate))
		})
		// run runs at a rate for a duration and checks what was reported,
		// 0 means nothing
		run := func(r int64, d time.Duration, expected int64) {
			t.Helper()
			rate.Store(r)
			reported.Store(0)
			time.Sleep(d)
			synctest.Wait()
			assert.T(t).This(reported.Load()).Is(expected)
		}
		bulk.start()()             // bulk during warmup should not affect first sample
		run(10000, faultWarmup, 0) // warmup is ignored
		run(5, faultInterval, 0)   // below minimum
		run(100, faultInterval, 100)
		run(100, faultInterval, 0) // not an increase
		run(199, faultInterval, 0) // not significant
		run(200, faultInterval, 200)
		// brief burst is averaged over the interval
		run(1500, faultInterval/5, 0)
		run(0, faultInterval*4/5, 0)
		// bulk read within a sample
		bulk.start()()
		run(5000, faultInterval, 0)
		// bulk read over several samples
		done := bulk.start()
		run(5000, 3*faultInterval, 0)
		done()
		run(5000, faultInterval, 0)
		// bulk faults did not affect the high, or the following rate
		run(399, faultInterval, 0)
		run(400, faultInterval, 400)
		stop.Store(true)
		time.Sleep(faultInterval) // let monitorFaults see stop and return
	})
}
