// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package db19

import (
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/apmckinlay/gsuneido/db19/stor"
)

// TestStartLimitHold checks how slowStart limits outstanding
// when one update transaction is held open until MaxAge aborts it.
// While it is open, committed transactions stay outstanding.
// synctest runs the real sleeps on a fake clock.
func TestStartLimitHold(t *testing.T) {
	const nclients = 100
	synctest.Test(t, func(t *testing.T) {
		db := CreateDb(stor.HeapStor(8192))
		cc := StartCheckCo(db, nil, nil)
		var stop atomic.Bool
		var starts atomic.Int32
		var wg sync.WaitGroup
		for range nclients {
			wg.Go(func() {
				for !stop.Load() {
					ct := cc.StartTran()
					starts.Add(1)
					// no actions, but committed transactions with updates
					// are kept while an older transaction is active
					ct.hasUpdates = true
					cc.Commit(&UpdateTran{ct: ct})
					time.Sleep(10 * time.Millisecond) // think time
				}
			})
		}
		time.Sleep(4 * time.Second)
		s0 := starts.Load()
		time.Sleep(time.Second)
		rateBefore := starts.Load() - s0
		before := cc.checker.outstanding.Load()
		held := cc.StartTran() // never committed
		heldAt := time.Now()
		maxOut := int32(0)
		var maxAt time.Duration
		perSec := []int32{}
		prevStarts := starts.Load()
		for !held.Failed() {
			time.Sleep(time.Second)
			n := cc.checker.outstanding.Load()
			if n > maxOut {
				maxOut, maxAt = n, time.Since(heldAt)
			}
			s := starts.Load()
			perSec = append(perSec, s-prevStarts)
			prevStarts = s
			t.Log("after", time.Since(heldAt), "outstanding", n,
				"starts", perSec[len(perSec)-1])
		}
		abortedAt := time.Since(heldAt)
		recovered := time.Duration(0)
		for cc.checker.outstanding.Load() >= slowStartAt {
			time.Sleep(100 * time.Millisecond)
			recovered += 100 * time.Millisecond
			if recovered > time.Minute {
				break
			}
		}
		// time until starts per second are back to normal
		rateAfter := int32(0)
		var restored time.Duration
		for restored = time.Second; restored <= 30*time.Second; restored += time.Second {
			s0 = starts.Load()
			time.Sleep(time.Second)
			rateAfter = starts.Load() - s0
			if rateAfter >= rateBefore/2 {
				break
			}
		}
		t.Log("before", before, "max", maxOut, "at", maxAt,
			"aborted at", abortedAt, "recovered in", recovered,
			"starts per second before", rateBefore, "after", rateAfter,
			"restored in", restored)

		if before >= slowStartAt {
			t.Error("outstanding before the hold should be under", slowStartAt,
				"got", before)
		}
		// MaxAge is 20 seconds, so outstanding should stay
		// within about 100 of 500 (measured 577 to 594)
		if maxOut > 625 {
			t.Error("outstanding should stay under 625, got", maxOut)
		}
		if recovered > 2*time.Second {
			t.Error("outstanding should drop below", slowStartAt,
				"within 2 seconds of the abort, took", recovered)
		}

		// sleeping callers wake early when outstanding drops
		// (without that it took 7 to 12 seconds)
		if restored > 2*time.Second {
			t.Error("starts per second should recover within 2 seconds",
				"of the abort, took", restored)
		}

		stop.Store(true)
		wg.Wait()
		cc.pq.Put(stopPriority, 0, nil)
	})
}
