// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package stats

import (
	"log"
	"sync/atomic"
	"time"
)

const (
	// faultWarmup is ignored because a cold cache always has a lot of faults
	faultWarmup = 10 * time.Minute
	// faultInterval is long enough that a brief burst, e.g. one report,
	// does not set a high that hides a lower but sustained rate
	faultInterval = 5 * time.Minute
	// faultMin is the lowest rate (per second) that will be logged
	faultMin = 10
	// faultIncrease is how many times the last logged rate is significant
	faultIncrease = 2
)

// MonitorFaults logs new highs in the rate of major page faults.
// Major faults have to wait for the disk, so a high rate means
// the memory mapped database is not running mostly from memory.
// Samples that overlap BulkRead are ignored.
// It does not return, unless the platform does not support it.
func MonitorFaults() {
	monitorFaults(majorFaults, &bulk, func(rate float64) {
		log.Printf("major page faults: new high %.0f per second", rate)
	})
}

// monitorFaults is separate for testing. It returns if faults returns false.
func monitorFaults(faults func() (int64, bool), bulk *bulkReads,
	report func(rate float64)) {
	if _, ok := faults(); !ok {
		return
	}
	time.Sleep(faultWarmup)
	var high faultHigh
	bulk.overlapped() // discard any during warmup
	prev, _ := faults()
	prevTime := time.Now()
	for {
		time.Sleep(faultInterval)
		cur, ok := faults()
		if !ok {
			return
		}
		now := time.Now()
		rate := float64(cur-prev) / now.Sub(prevTime).Seconds()
		if !bulk.overlapped() && high.update(rate) {
			report(rate)
		}
		prev, prevTime = cur, now
	}
}

// bulk tracks operations like dump that read most of the database.
// Their faults are expected and would hide the normal rate.
var bulk bulkReads

type bulkReads struct {
	active atomic.Int32
	ended  atomic.Int64
	// prevEnded is only used by overlapped
	prevEnded int64
}

// BulkRead marks the start of an operation that reads a lot of the database.
// The returned function must be called when it finishes.
func BulkRead() (done func()) {
	return bulk.start()
}

func (b *bulkReads) start() (done func()) {
	b.active.Add(1)
	return func() {
		// ended before active so overlapped cannot miss it
		b.ended.Add(1)
		b.active.Add(-1)
	}
}

// overlapped returns whether there were any bulk reads
// since the last time it was called, including ones still running
func (b *bulkReads) overlapped() bool {
	active := b.active.Load() // must be before loading ended
	ended := b.ended.Load()
	result := active > 0 || ended != b.prevEnded
	b.prevEnded = ended
	return result
}

// faultHigh is the last logged rate.
// It is not the actual maximum, otherwise a gradual increase
// would never be significant and would not get logged.
type faultHigh float64

// update returns true if the rate is a significant increase and should be logged
func (h *faultHigh) update(rate float64) bool {
	if rate < faultMin || rate < faultIncrease*float64(*h) {
		return false
	}
	*h = faultHigh(rate)
	return true
}
