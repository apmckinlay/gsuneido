// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

// Package query implements query parsing, optimization, and execution.
/*
	Query
		Table
		Nothing
		ProjectNone
		Query1
			Extend
			Project / Remove
			Rename
			Sort
			Summarize
			TempIndex
			Where
			View
		Query2
			Compatible
				Union
				Compatible1
					Intersect
					Minus
			joinLike
				Times
				joinBase
					Join
					LeftJoin
					SemiJoin
*/
package query

import (
	"iter"
	"math"
	"sync/atomic"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/core/trace"
	"github.com/apmckinlay/gsuneido/db19/index"
	"github.com/apmckinlay/gsuneido/db19/index/ixkey"
	"github.com/apmckinlay/gsuneido/db19/meta"
	"github.com/apmckinlay/gsuneido/db19/meta/schema"
	"github.com/apmckinlay/gsuneido/db19/stats"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/dbg"
	"github.com/apmckinlay/gsuneido/util/opt"
	"github.com/apmckinlay/gsuneido/util/set"
)

// Query is the interface for nodes in a query tree.
// The interface covers both optimization and execution.
//
// Query types form a hierarchy where nodes compose other Query nodes:
// single-source operations (Query1) have one source, and two-source
// operations (Query2) have two sources. Leaf nodes like Table access
// the database directly.
//
// Optimization phase:
//   - Transform() refactors the query for efficiency (bottom-up).
//   - optimize()/caching selects the best execution strategy based on costs.
//   - setApproach() locks in the chosen strategy and sets up for execution.
//   - Requires/Nrows/Keys/Indexes provide metadata for cost estimation.
//
// Execution phase:
//   - Get(Next/Prev) returns rows one at a time, sticking at EOF until Rewind.
//   - Lookup(sels) returns a single matching row (optimized path).
//   - Select(sels) restricts results to a key range (used by joins/filters).
//   - Rewind() resets the position for re-iteration.
//
// Terminology:
//   - "incoming" means calls *to* a query operation
//   - "outgoing" means calls *from" a query operation
//
// The "incoming" [Require] is the one passed to a node's
// own optimize/setApproach (called by its parent).
// The "outgoing" Require is the one this node passes to its children's
// optimize/setApproach via the package-level Optimize/SetApproach.
type Query interface {
	// Columns is all the available columns, including derived
	Columns() []string

	// Transform refactors the query for more efficient execution.
	// This stage is not cost based, transforms are applied when possible.
	//
	// Transform methods MUST ensure they call Transform on their children.
	// Transform is (mostly) bottom up, partly for path copying.
	// Which means Transform methods should start by calling Transform
	// on their children.
	//
	// Any changes should build new nodes, NOT modify nodes.
	// This is partly to ensure that constructor validation is done.
	//
	// Where and Extend evaluate column-free expressions, see foldExpr.
	// These can call user defined functions, which can do queries,
	// so th must be the caller's thread, with its permissions.
	// It panics if th is nil and there is an expression to evaluate.
	Transform(th *Thread) Query

	// SetTran is used for cursors
	SetTran(tran QueryTran)

	// Order is nil for everything except Sort
	Order() []string

	// Fixed returns the field values that are constant from Extend or Where
	Fixed() Fixed

	// Updateable returns the table name if the rows from the query can be updated
	// else ""
	Updateable() string

	// Indexes returns all the indexes.
	// Unlike Keys, Indexes are physical access paths.
	Indexes() [][]string

	// Keys returns sets of fields that are unique primary keys.
	// On a table this will be the key indexes, but on other operations
	// this is logical, there may not be a physical index.
	Keys() [][]string

	// Nrows returns n the number of expected result rows from the query,
	// and p the "population" it was drawn from.
	// For example, a Where on a key selects a single row (n = 1),
	// from the entire table with p rows.
	//
	// Nrows should be the same regardless of the strategy.
	// For symmetrical/reversible operations e.g. join or union
	// it should give the same result both ways.
	//
	// Nrows does *not* incorporate frac
	Nrows() (n, p int)

	// rowSize returns the average number of bytes per row
	rowSize() int

	// Rewind resets the query so Get Next gets first, or Prev gets last
	// It does *not* clear any Select.
	Rewind()

	// Get returns the next or previous row, or an empty row if at end.
	// It sticks at eof until Rewind.
	// Rewind then Get Next returns the first row,
	// Rewind then Get Prev returns the last row.
	Get(th *Thread, dir Dir) Row

	// Lookup returns the row matching the given key value, or an empty row if not found.
	// It is valid (although not necessarily the most efficient)
	// to implement Lookup with Select and Get (eg. [lookupViaSelectGet])
	// in which case it should leave the select cleared.
	// Lookup should rewind.
	// Incoming Lookup should be consistent with the incoming Require.
	// Outgoing Lookup should be consistent with the outgoing Require.
	// It is valid for Require cols to specify a superset of key columns.
	// It is ok for sels to contain extra columns,
	// BUT they will be ignored, not applied.
	// The originator of the sels is responsible for comparing extra columns.
	// Lookup generally corresponds to [UniqueReq]
	Lookup(th *Thread, sels Sels) Row

	// Select restricts the query to records matching the given packed values.
	// Ultimately, a Select specifies a prefix of an index.
	// To clear the select, use Select(nil)
	// Select should rewind.
	// Incoming Select should be consistent with the incoming Require.
	// Outgoing Select should be consistent with the outgoing Require.
	// It is ok for sels to contain extra columns,
	// BUT they will be ignored, not applied.
	// Select generally corresponds to [GroupReq]
	Select(sels Sels)

	Header() *Header
	Output(th *Thread, rec Record)

	String() string

	cacheAdd(req Require, fixcost, varcost Cost, approach any)
	cacheGet(req Require) (fixcost, varcost Cost, approach any)
	cacheClear()

	// optimize determines the minimum cost strategy based on estimates.
	//
	// index is what is required for ordering, grouping, or lookup.
	// NOTE: there is no way to specify which of these is required.
	//
	// frac is the estimated fraction of the rows that will be read.
	// It affects the variable cost.
	// frac = 0 means only Lookup, else frac < 1 means Select or first/last
	//
	// varcost should already incorporate frac
	optimize(mode Mode, req Require) (Cost, Cost, any)

	// setApproach locks in the approach chosen by optimize.
	// index and frac must match a previous optimize call
	setApproach(req Require, approach any, tran QueryTran)

	// fastSingle returns whether it's a fast singleton.
	// This is mostly equivalent to whether it has an empty key().
	// Join, Intersect, and Union return false because it depends on strategy.
	// It is used by optimize (below)
	fastSingle() bool

	// Simple is simple, alternate execution method for testing.
	// It should normally be used after just parsing,
	// without transform or optimize.
	// The result may be modified - do not return internal data.
	// Simple should work correctly regardless of query operation state,
	// including after an aborted execution.
	Simple(th *Thread) []Row

	// ValueGet is for Suneido.ParseQuery and queryvalue.go
	// It would be Get, but that is already used in Query.
	ValueGet(key Value) Value

	Metrics() *metrics

	// knowExactNrows returns true if Nrows returns an exact count.
	// Used by Summarize for sumTbl strategy.
	knowExactNrows() bool
}

var emptyKey = [][]string{{}}

//-------------------------------------------------------------------

// queryBase is embedded by almost all Query types
type queryBase struct {
	// header must be set by constructors and setApproach.
	// setApproach is necessary because the sources may get reversed
	// which affects the order of Fields
	header  *Header
	keys    [][]string
	indexes [][]string
	fixed   Fixed
	nNrows  opt.Int
	pNrows  opt.Int
	rowSiz  opt.Int
	fast1   opt.Bool
	cache
	metrics
}

func (q *queryBase) Columns() []string {
	return q.header.Columns
}

func (q *queryBase) Header() *Header {
	return q.header
}

func (q *queryBase) Keys() [][]string {
	return q.keys
}

func (q *queryBase) Indexes() [][]string {
	return q.indexes
}

func (*queryBase) Order() []string {
	return nil
}

func (q *queryBase) Fixed() Fixed {
	return q.fixed
}

func (q *queryBase) Nrows() (int, int) {
	return q.nNrows.Get(), q.pNrows.Get()
}

func (q *queryBase) setNrows(n, p int) {
	q.nNrows.Set(n)
	q.pNrows.Set(p)
}

func (q *queryBase) rowSize() int {
	return q.rowSiz.Get()
}

func (q *queryBase) fastSingle() bool {
	return q.fast1.Get()
}

// Updateable is overridden by Query1
func (*queryBase) Updateable() string {
	return ""
}

func (q *queryBase) Metrics() *metrics {
	return &q.metrics
}

func (*queryBase) knowExactNrows() bool {
	return false
}

//-------------------------------------------------------------------

// Mode is the query execution context.
// It affects the use of temporary indexes —
// they are only valid within a single transaction,
// so they are disabled for CursorMode.
type Mode int

const (
	// CursorMode is used for cursor queries that span multiple transactions
	CursorMode Mode = iota + 1
	// ReadMode is used for read-only queries within a single transaction
	ReadMode
	// UpdateMode is used for updates within a single transaction
	UpdateMode
)

func (mode Mode) String() string {
	switch mode {
	case CursorMode:
		return "cursorMode"
	case ReadMode:
		return "readMode"
	case UpdateMode:
		return "updateMode"
	default:
		panic("invalid mode")
	}
}

type QueryTran interface {
	GetSchema(table string) *schema.Schema
	HasTable(table string) bool
	CheckPerm(table string, action TablePerm)
	GetInfo(table string) *meta.Info
	GetAllInfo() []*meta.Info
	Schemas() iter.Seq[*meta.Schema]
	Views() iter.Seq2[string, string]
	GetView(string) string
	GetStore() *stor.Stor
	RangeFrac(table string, iIndex int, org, end string) float64
	Lookup(table string, iIndex int, key string) Record
	Output(th *Thread, table string, rec Record)
	GetIndexI(table string, iIndex int) *index.Overlay
	GetRecord(off uint64) Record
	MakeLess(is *ixkey.Spec) func(x, y uint64) bool
	ReadRange(string, int, index.Key, index.Key)
	IndexIter(table string, iIndex int) index.IndexIter
	Num() int
	BusyAdd(col string, weight int)
	BusyAddScan(table string, index, cost int)
	Stats() stats.Stats
}

// Setup prepares a parsed query for execution.
// It calls Transform, Optimize, and SetApproach.
// The resulting Query is ready for execution.
// The thread is used to evaluate column-free expressions, see Query.Transform.
func Setup(th *Thread, q Query, mode Mode, t QueryTran) (Query, Cost, Cost) {
	return SetupReq(th, q, mode, t, NoneReq(1))
}

// Setup1 is the same as Setup except it passes a frac of 1/nrows
// which will minimize fixed cost e.g. by avoiding temp indexes.
// It is used by DbmsLocal for Query1, QueryFirst, QueryLast
func Setup1(th *Thread, q Query, mode Mode, t QueryTran) (Query, Cost, Cost) {
	q = q.Transform(th)
	nrows, _ := q.Nrows()
	nrows = max(1, nrows) // avoid divide by zero
	req := NoneReq(1 / float32(nrows))
	return setupReq(q, mode, t, req)
}

func SetupReq(th *Thread, q Query, mode Mode, t QueryTran, req Require) (Query, Cost, Cost) {
	q = q.Transform(th)
	return setupReq(q, mode, t, req)
}

func setupReq(q Query, mode Mode, t QueryTran, req Require) (Query, Cost, Cost) {
	fixcost, varcost := Optimize(q, mode, req)
	if fixcost+varcost >= impossible {
		panic("invalid query: " + String(q))
	}
	q = SetApproach(q, req, t)
	return q, fixcost, varcost
}

// SetupKey is like Setup but it ensures a key index
// It is used by updateAction (action.go)
func SetupKey(th *Thread, q Query, mode Mode, t QueryTran) Query {
	// we use ReqGroup because it matches the search for a key
	// although we don't actually need the rows to be grouped
	q = q.Transform(th)
	best := newBest[[]string]()
	for _, key := range q.Keys() {
		f, v, _ := optimize(q, mode, GroupReq(key, 1, 1))
		best.update(f, v, key)
	}
	if best.none() {
		panic("invalid query: " + String(q))
	}
	q = SetApproach(q, GroupReq(best.data, 1, 1), t)
	return q
}

// setupIndex is used for tests
func setupIndex(q Query, mode Mode, t QueryTran, index []string) Query {
	q, _, _ = SetupReq(nil, q, mode, t, OrderReq(index, 1))
	return q
}

//-------------------------------------------------------------------

func Optimize(q Query, mode Mode, req Require) (fixcost, varcost Cost) {
	fixcost, varcost, _ = optimize(q, mode, req)
	return fixcost, varcost
}

func optimize(q Query, mode Mode, req Require) (
	fixcost, varcost Cost, approach any) {
	assert.That(!math.IsNaN(float64(req.frac)) && !math.IsInf(float64(req.frac), 0))
	if !set.HasSubset(q.Columns(), req.cols) {
		return impossible, impossible, nil
	}

	// this condition must match SetApproach
	// A fastSingle node or ReqOrder covered by fixed
	// trivially satisfies the requirement so we clear it.
	// frac is kept as it scales the (single) row's varcost.
	if q.fastSingle() ||
		(req.use == ReqOrder && q.Fixed().All(req.cols)) {
		req.cols = nil
		req.nseeks = 0
		req.use = ReqNone
	}
	if fixcost, varcost, ap := q.cacheGet(req); varcost >= 0 {
		return fixcost, varcost, ap
	}
	fixcost, varcost, ap := optTempIndex(q, mode, req)
	assert.That(fixcost >= 0 && varcost >= 0)
	q.cacheAdd(req, fixcost, varcost, ap)
	return fixcost, varcost, ap
}

// optTempIndex determines if a TempIndex is a benefit
// and if it is, returns a tiApproach
// that is processed by SetApproach which creates the actual TempIndex
func optTempIndex(q Query, mode Mode, req Require) (
	fixcost, varcost Cost, approach any) {
	traceQO := func(more ...any) {
		if trace.QueryOpt.On() {
			args := append([]any{req, "="}, more...)
			trace.QueryOpt.Println(mode, args...)
			trace.Println(strategy(q, 1))
		}
	}
	traceQO("optTempIndex", "----------------")

	indexedFixCost, indexedVarCost, indexedApp := q.optimize(mode, req)
	assert.That(indexedFixCost >= 0 && indexedVarCost >= 0)

	if u := req.use; u == ReqNone || !tempIndexable(mode) {
		traceQO(indexedFixCost + indexedVarCost)
		return indexedFixCost, indexedVarCost, indexedApp
	}

	indexedCost := indexedFixCost + indexedVarCost
	if indexedCost < impossible {
		nrows, _ := q.Nrows()
		// Omitting source and field costs gives a lower bound for every candidate.
		f, v := ticost(0, q, nil, nrows, float64(req.frac), tiAllCost)
		minCost := f + v + tiLookupCost(q, req)
		if indexedCost <= minCost {
			traceQO("indexed", indexedCost, "<= tempindex minimum", minCost)
			return indexedFixCost, indexedVarCost, indexedApp
		}
	}
	best := optTempIndexBest(q, mode, req)
	if indexedCost <= best.cost() {
		traceQO("indexed", indexedCost, "<=", best.cost())
		return indexedFixCost, indexedVarCost, indexedApp
	}
	traceQO("tempindex", best.data.srcOrder, best.cost(), "<", indexedCost)
	return best.fixcost, best.varcost, &best.data
}

func tempIndexable(mode Mode) bool {
	if mode == ReadMode {
		return true
	}
	if mode == CursorMode {
		return false
	}
	// else updateMode
	return true
	// BUG this matches jSuneido, but it is not correct.
	// A temp index allows reading deleted or old versions of records.
	// But there is a big performance penalty
	// especially from the key sort added by QueryApply.
}

// optTempIndexBest evaluates the cost of building a TempIndex
// (as an alternative to the indexed approach) and returns the best candidate.
func optTempIndexBest(q Query, mode Mode, req Require) best[tiApproach] {
	nrows, _ := q.Nrows()
	assert.That(nrows >= 0)
	best := newBest[tiApproach]()

	u := req.use

	// with no index
	noIdxOrder := req.cols
	if u == ReqUnique {
		noIdxOrder = tempIndexKey(q, req.cols)
	}
	optTI(&best, q, mode, NoneReq(req.frac), nrows, tiNoneCost, noIdxOrder)

	// source-order strategies (required + best prefix)
	if u == ReqUnique {
		fixed := q.Fixed()
		for _, key := range q.Keys() {
			if !indexCovered(key, req.cols, fixed) {
				continue
			}
			if countUnfixed(key, fixed) == 0 {
				continue
			}
			keyUnfixed := fixed.RemoveFrom(key)
			optTempIndexFor(&best, q, mode, req, nrows, keyUnfixed)
		}
	} else {
		optTempIndexFor(&best, q, mode, req, nrows, req.cols)
	}

	best.varcost += tiLookupCost(q, req)
	return best
}

func tiLookupCost(q Query, req Require) Cost {
	if req.use == ReqUnique || (req.use == ReqGroup && req.nseeks > 0) {
		perLookup := tiMultiLookupCost
		if len(q.Header().Fields) == 1 {
			perLookup = tiSingleLookupCost
		}
		return Cost(req.nseeks) * perLookup
	}
	return 0
}

// tempIndexKey finds the smallest key (by unfixed count) that's covered by cols.
// Used to minimize tempindex order when source is unordered.
func tempIndexKey(q Query, cols []string) []string {
	fixed := q.Fixed()
	var bestKey []string
	bestN := -1
	for _, key := range q.Keys() {
		if !indexCovered(key, cols, fixed) {
			continue
		}
		n := countUnfixed(key, fixed)
		if n == 0 {
			continue
		}
		if bestKey == nil || n < bestN {
			bestKey = key
			bestN = n
		}
	}
	if bestKey != nil {
		return fixed.RemoveFrom(bestKey)
	}
	return cols
}

// optTI evaluates a single temp-index candidate: source ordered by req.cols
// (via OrderReq inside), building a TempIndex on tiOrder, and records it in
// best if it beats the current best.
func optTI(best *best[tiApproach], q Query, mode Mode, req Require, nrows, factor int, tiOrder []string) {
	srcReq := OrderReq(req.cols, 1)
	srcfixcost, srcvarcost, srcapp := q.optimize(mode, srcReq)
	assert.That(srcfixcost >= 0 && srcvarcost >= 0)
	fixcost, varcost := ticost(srcfixcost+srcvarcost, q, tiOrder, nrows, float64(req.frac), factor)
	best.update(fixcost, varcost, tiApproach{
		srcOrder:   req.cols,
		tiOrder:    tiOrder,
		srcfixcost: srcfixcost,
		srcvarcost: srcvarcost,
		srcapp:     srcapp,
	})
}

var ticostAdj = 0 // for tests, to discourage temp indexes

// ticost estimates the cost of building a TempIndex on index (tiOrder).
// srccost is the cost of producing the source rows; factor scales the sort
// cost depending on how well the source order matches index (factorNone =
// unordered/full sort, factorPre = prefix/partial sort, factorAll = already
// ordered/no sort). frac scales the per-row variable cost of the lookup.
func ticost(srccost int, q Query, index []string, nrows int, frac float64,
	factor int) (Cost, Cost) {
	fixcost := srccost + ticostAdj + tiBaseCost
	// prefer fewer fields; NewTempIndex drops fixed columns from the order,
	// so count only the fields the actual TempIndex will have
	fixcost += tiFieldCost * len(q.Fixed().RemoveFrom(index))
	if nrows > 0 {
		fnrows := float64(nrows)
		fixcost += factor * Cost(fnrows*math.Log(fnrows)) // empirical
	}
	readCost := tiMultiReadCost
	if len(q.Header().Fields) == 1 {
		readCost = tiSingleReadCost
	}
	varcost := Cost(frac * float64(nrows*readCost))
	return fixcost, varcost
}

// optTempIndexFor evaluates the source-order strategies for building a
// temp index on tiOrder: source = tiOrder (tiAllStepCost),
// or source = the longest common prefix (tiPreStepCost).
func optTempIndexFor(best *best[tiApproach], q Query, mode Mode, req Require,
	nrows int, tiOrder []string) {
	// with required index
	optTI(best, q, mode, OrderReq(tiOrder, req.frac), nrows, tiAllCost, tiOrder)
	// with "best" index
	if bestIndex := tempIndexBest(q, tiOrder); bestIndex != nil {
		optTI(best, q, mode, OrderReq(bestIndex, req.frac), nrows, tiPreCost, tiOrder)
	}
}

// tempIndexBest finds the index that has the longest common prefix.
// NOTE: it assumes that all indexes have the same cost
// which is true for simple cases like a table
// but not for more complex queries.
func tempIndexBest(q Query, index []string) []string {
	// fmt.Println("tempIndexBest", index, q)
	fixed := q.Fixed()
	var bestIndex []string
	var bestOn int
	for _, ix := range q.Indexes() {
		on := orderedn(ix, index, fixed)
		// fmt.Println("\torderedn", ix, index, fixed, "=>", on)
		if on > 0 && on < len(index) && on > bestOn {
			bestOn = on
			bestIndex = ix
		}
	}
	return bestIndex
}

// tiApproach is a special approach that is added by optTempIndex
// to be used by SetApproach to insert a TempIndex when required
type tiApproach struct {
	srcOrder   []string // source order
	tiOrder    []string // temp index order
	srcfixcost Cost
	srcvarcost Cost
	srcapp     any
}

//-------------------------------------------------------------------

func min3(fixcost1, varcost1 Cost, app1 any, fixcost2, varcost2 Cost, app2 any,
	fixcost3, varcost3 Cost, app3 any) (Cost, Cost, any) {
	fixcost, varcost, ap := fixcost1, varcost1, app1
	if fixcost2+varcost2 < fixcost+varcost {
		fixcost, varcost, ap = fixcost2, varcost2, app2
	}
	if fixcost3+varcost3 < fixcost+varcost {
		fixcost, varcost, ap = fixcost3, varcost3, app3
	}
	return fixcost, varcost, ap
}

var tempIndexCount atomic.Int64
var _ = AddInfo("query.tempindex", &tempIndexCount)

// SetApproach finalizes the chosen approach.
// It also adds temp indexes where required.
func SetApproach(q Query, req Require, tran QueryTran) Query {
	// must match optimize's guard (see comment there)
	if q.fastSingle() ||
		(req.use == ReqOrder && q.Fixed().All(req.cols)) {
		req.cols = nil
		req.nseeks = 0
		req.use = ReqNone
	}
	fixcost, varcost, approach := q.cacheGet(req)
	q.cacheClear()
	if fixcost == -1 {
		panic("SetApproach: not found in cache")
	}
	assert.That(fixcost >= 0 && varcost >= 0)
	if ap, ok := approach.(*tiApproach); ok {
		q.Metrics().setCost(1, ap.srcfixcost, ap.srcvarcost)
		q.setApproach(OrderReq(ap.srcOrder, 1), ap.srcapp, tran)
		ti := NewTempIndex(q, ap.tiOrder, tran)
		ti.setCost(float64(req.frac), fixcost, varcost)
		tempIndexCount.Add(1)
		return ti
	}
	q.Metrics().setCost(float64(req.frac), fixcost, varcost)
	q.setApproach(req, approach, tran)
	return q
}

// execution --------------------------------------------------------

// lookupViaSelectGet implements Lookup via Select+Get,
// clearing the select afterwards.
// Does not filter on "extra" columns
// because sels origin is responsible for filtering.
func lookupViaSelectGet(q Query, th *Thread, sels Sels) Row {
	q.Select(sels)
	defer q.Select(nil)
	return getNext1(q, th)
}

// getNext1 gets the next row from q, asserting there is only one
func getNext1(q Query, th *Thread) Row {
	// this does *not* need to loop because the index is unique
	row := q.Get(th, Next)
	dbg.Assert(func() bool { return row.Eof() || q.Get(th, Next).Eof() })
	return row
}

func lookup(q Query, sels Sels, th *Thread, st *SuTran) Row {
	row := q.Lookup(th, sels)
	return lookupFilter(q.Header(), row, sels, th, st)
}

func lookupFilter(hdr *Header, row Row, sels Sels, th *Thread, st *SuTran) Row {
	if !row.Eof() {
		rr := NewRowRec(row, hdr, th, st)
		for _, sel := range sels {
			x := rr.GetRawVal(sel.col)
			assert.That(!PackedIsForward(x))
			if x != sel.val {
				return Row{}
			}
		}
	}
	return row
}

// Query1 -----------------------------------------------------------

type Query1 struct {
	queryBase
	source Query
}

func (q1 *Query1) Updateable() string {
	return q1.source.Updateable()
}

func (q1 *Query1) SetTran(t QueryTran) {
	q1.source.SetTran(t)
}

func (q1 *Query1) Output(th *Thread, rec Record) {
	q1.source.Output(th, rec)
}

func (q1 *Query1) Rewind() {
	q1.source.Rewind()
}

type q1i interface {
	Source() Query
	String() string
}

func (q1 *Query1) Source() Query {
	return q1.source
}

// Query2 -----------------------------------------------------------

type Query2 struct {
	queryBase
	source1 Query
	source2 Query
}

func (q2 *Query2) SetTran(t QueryTran) {
	q2.source1.SetTran(t)
	q2.source2.SetTran(t)
}

func (*Query2) Output(*Thread, Record) {
	panic("can't output to this query")
}

func (q2 *Query2) keypairs() [][]string {
	var keys [][]string
	for _, k1 := range q2.source1.Keys() {
		for _, k2 := range q2.source2.Keys() {
			keys = set.AddUniqueFn(keys, set.Union(k1, k2), set.Equal[string])
		}
	}
	assert.That(len(keys) != 0)
	return keys
}

type q2i interface {
	q1i
	Source2() Query
}

func (q2 *Query2) Source() Query {
	return q2.source1
}

func (q2 *Query2) Source2() Query {
	return q2.source2
}

// ------------------------------------------------------------------

// func unpack(packed []string) []Value {
// 	vals := make([]Value, len(packed))
// 	for i, p := range packed {
// 		if p == ixkey.Max {
// 			vals[i] = StrVal("<max>")
// 		} else {
// 			vals[i] = Unpack(p)
// 		}
// 	}
// 	return vals
// }
