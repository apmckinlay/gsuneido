// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	"fmt"

	"github.com/apmckinlay/gsuneido/util/tsc"
)

type metrics struct {
	fixcost  Cost
	varcost  Cost
	costself Cost
	frac     float64
	ngets    int32
	nsels    int32
	nlooks   int32
	// timing is set by StartTiming. Get only updates tget if it is set
	// because reading the TSC twice per row per operation is slow.
	timing   bool
	tget     uint64
	tgetself uint64
}

func (m *metrics) String() string {
	return fmt.Sprintf("metrics{fixcost: %v varcost: %v costself: %v frac: %.2f ngets: %d nsels: %d nlooks: %d tget: %d tgetself: %d}",
		m.fixcost, m.varcost, m.costself, m.frac, m.ngets, m.nsels, m.nlooks, m.tget, m.tgetself)
}

func (m *metrics) setCost(frac float64, fixcost, varcost Cost) {
	m.frac = frac
	m.fixcost = fixcost
	m.varcost = varcost
}

// addTime is deferred by Get when timing is set. t is the starting TSC.
func (m *metrics) addTime(t uint64) {
	m.tget += tsc.Read() - t
}

// StartTiming makes Get accumulate tget for q0 and the operations below it.
// Rows that have already been read are not included.
// It is idempotent, calling it again does not reset tget.
//
// Times are in tsc ticks, which differ between architectures and machines.
// They are always zero on architectures other than amd64 and arm64.
func StartTiming(q0 Query) { // recursive
	if _, ok := q0.(*ProjectNone); ok {
		return // no timing, and its metrics are shared
	}
	q0.Metrics().timing = true
	switch q := q0.(type) {
	case q2i:
		StartTiming(q.Source())
		StartTiming(q.Source2())
	case q1i:
		StartTiming(q.Source())
	}
}

// CalcSelf sets tgetself and costself from the current totals.
// It always recalculates because more rows may have been read since last time.
func CalcSelf(q0 Query) { // recursive
	m := q0.Metrics()
	switch q := q0.(type) {
	case q2i:
		m1 := q.Source().Metrics()
		m2 := q.Source2().Metrics()
		m.tgetself = m.tget - (m1.tget + m2.tget)
		m.costself = (m.fixcost + m.varcost) -
			(m1.fixcost + m1.varcost + m2.fixcost + m2.varcost)
		CalcSelf(q.Source())
		CalcSelf(q.Source2())
	case q1i:
		sm := q.Source().Metrics()
		m.tgetself = m.tget - sm.tget
		m.costself = (m.fixcost + m.varcost) - (sm.fixcost + sm.varcost)
		CalcSelf(q.Source())
	default:
		m.tgetself = q0.Metrics().tget
		m.costself = q0.Metrics().fixcost + q0.Metrics().varcost
	}
}
