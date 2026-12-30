// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import "math"

// This file collects the constants that make up the query optimizer's cost
// model. Values are relative cost units (not time) and are tuned together,
// so they are kept in one place. See ticost, WhereCost, Table.costFor, etc.
// NOTE: these are roughly empirical guesstimates, not exact

type Cost = int // alias, not actual type, to avoid too many conversions

// impossible is larger than any real cost, with room to add a few.
const impossible = math.MaxInt / 64 // allow for adding impossible's

// outOfOrder is added when we reverse sources.
// This discourages reversing the order without a good reason
// which makes tests and debugging easier.
const outOfOrder = 10

//-------------------------------------------------------------------
// table access

const (
	tableColCost = 5 // per index column adjustment to tableFast/Slow
)

// scanCost constants (see Table.scanCost)
const (
	cacheMidpointBytes = 16_000_000 // cache saturation midpoint for 4 vCPU Graviton / small AMD instances
	scanBaseCost       = 84.0       // sequential base cost per row
	scanRowCost        = 0.33       // sequential cost per byte of record size
	scanColdBaseCost   = 150.0      // cold random access base cost per row
	scanColdRowCost    = 0.30       // cold random access cost per byte of record size
	scanSpillBaseCost  = 550.0      // cache spill base cost per row
	scanSpillRowCost   = 0.60       // cache spill cost per byte of record size
)

// tableLookupCost is the cost of a lookup based on the btree levels.
func tableLookupCost(levels int) Cost {
	return levels*800 - 300
}

//-------------------------------------------------------------------
// temp index (see ticost)

const (
	tiBaseCost         = 1000 // fixed overhead to build a TempIndex
	tiFieldCost        = 100  // per field adjustment to prefer less fields
	tiMultiReadCost    = 200  // per source row
	tiSingleReadCost   = 100  // multiple tables cost more to iterate
	tiMultiLookupCost  = 400  // cost per lookup on a multi-table temp index
	tiSingleLookupCost = 200  // cost per lookup on a single-table temp index
)

// the per row cost of building a TempIndex
const (
	tiAllCost  = 105 // source is already sorted
	tiPreCost  = 110 // source is sorted by a prefix
	tiNoneCost = 256 // source is not sorted
)

//-------------------------------------------------------------------
// where index cost (see WhereCost, WhereCost2)

const (
	whereOffsetCost = 50  // per index entry without materializing the key
	whereKeyCost    = 100 // per index entry with key materialization
	bestNearTie     = 10  // percent above the cheapest Where index plan
)

// wherePessimisticGuard floors the incoming fraction to avoid overly
// optimistic plans when it is very low and there are filters.
// We can't accurately estimate the selectivity of filters, especially on data,
// so fractions derived from the resulting row counts are also unreliable.
// This is deliberately applied to all requests. It will be too high for some,
// e.g. a reverse semijoin, where the fraction does not depend on the filter,
// but that is not worth the complexity of distinguishing them.
func wherePessimisticGuard(frac float64) float64 {
	return .25 + (.75 * frac)
}

const (
	bloomBaseCost = 1000 // fixed overhead to use a bloom filter
	bloomAddCost  = 5.5
	bloomHasCost  = 4.5
)

//-------------------------------------------------------------------
// map / grouping estimates for Project, Summarize, Join

const (
	projGrpDiv   = 4     // estimated rows per group for Project
	sumGrpDiv    = 10    // estimated rows per group for Summarize
	mapCost      = 20    // per row cost of a map in Project, Join, Summarize
	mapThreshold = 10000 // maximum nrows for map strategies
	mapWarn      = 20000 // warn if map exceeds this
)
