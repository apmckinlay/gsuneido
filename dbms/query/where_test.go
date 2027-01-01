// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apmckinlay/gsuneido/compile/ast"
	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/core/trace"
	"github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/index/ixkey"
	"github.com/apmckinlay/gsuneido/db19/meta"
	"github.com/apmckinlay/gsuneido/db19/stats"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/util/assert"
)

type scanTran struct {
	QueryTran
	scans map[int]int
	table string
}

func (t *scanTran) BusyAdd(string, int) {
}

func (t *scanTran) BusyAddScan(table string, index, cost int) {
	t.table = table
	t.scans[index] += cost
}

func TestWhere_scanBusy(t *testing.T) {
	db := heapDb()
	defer db.Close()
	db.adm("create t (a,b,c,d) key(a) index(b) index(c)")
	for i := range 100 {
		db.act(fmt.Sprintf("insert {a: %d, b: %d} into t", i, i))
	}
	rt := db.NewReadTran(AllPerms)
	defer rt.Abort()
	// fake a table size large enough to be worth tracking
	tran := &scanTran{QueryTran: sizeTran{QueryTran: rt}, scans: make(map[int]int)}
	test := func(expr string, req Require, expected ...int) {
		t.Helper()
		clear(tran.scans)
		q := ParseQuery("t where "+expr, tran, nil)
		q, _, _ = SetupReq(nil, q, CursorMode, tran, req)
		w := q.(*Where)
		assert.T(t).This(len(tran.scans)).Is(len(expected))
		// independently compute the estimated rows the scans should avoid
		var nrows int
		if len(expected) > 0 {
			minFrac := 1.0
			for _, isel := range w.idxSels {
				minFrac = min(minFrac, isel.indexRangeFrac)
			}
			assert.T(t).Msg(expr).This(w.minFrac).Is(minFrac)
			nrows = int(float64(req.frac) * minFrac * float64(w.tbl.info.Nrows))
			assert.T(t).Msg(expr).That(nrows > 2)
		}
		for i, cost := range tran.scans {
			assert.T(t).Msg(expr).This(tran.table).Is("t")
			assert.T(t).Msg(expr).That(slices.Contains(expected, i))
			assert.T(t).Msg(expr).This(cost).Is(nrows)
		}
		th := &Thread{}
		for !q.Get(th, Next).Eof() {
		}
		q.Rewind()
		for !q.Get(th, Prev).Eof() {
		}
		// execution must not tally the candidates again
		assert.T(t).This(len(tran.scans)).Is(len(expected))
		for _, cost := range tran.scans {
			assert.T(t).This(cost).Is(nrows)
		}
	}
	orderA := OrderReq([]string{"a"}, 1)
	// a and b constrain preferred indexes, c can filter on its appended key a
	test("a >= 20 and b >= 40", orderA, 0, 1, 2)
	test("b >= 20", orderA, 0, 1) // a is ordered, b is selective
	// Without index constraints, only the requested ordering earns credit.
	test("d >= 2", orderA, 0)
	test("d >= 2", OrderReq([]string{"b"}, 1), 1)
	test("d >= 2", NoneReq(1))
	test("d >= 2", OrderReq([]string{"a"}, .25), 0)
	test("d >= 2", OrderReq([]string{"a"}, .002))    // two rows
	test("d >= 2", OrderReq([]string{"a"}, .003), 0) // three rows
	test("a in (1,3)", orderA)                       // points estimate <= 2 rows, not worth tracking
	test("a is 2", orderA)                           // singleton
}

func TestWhere_trace(t *testing.T) {
	tran := testTran{stats: stats.Stats{
		"customer": {Count: 100, Columns: map[string]stats.ColStats{
			"name": {Cardinality: 4, TailFrac: 1,
				Quantiles: []string{Pack(SuStr("a")), Pack(SuStr("c")),
					Pack(SuStr("m")), Pack(SuStr("s"))}},
		}},
	}}
	run := func(query string, mode Mode, req Require, enabled bool) (string, string) {
		t.Helper()
		f, err := os.CreateTemp(t.TempDir(), "trace")
		assert.T(t).This(err).Is(nil)
		defer f.Close()
		stdout := os.Stdout
		os.Stdout = f
		flags := int(trace.Console)
		if enabled {
			flags |= int(trace.WhereOpt)
		}
		prev := trace.Set(flags)
		defer func() {
			os.Stdout = stdout
			trace.Set(prev)
		}()
		w := ParseQuery(query, tran, nil).(*Where)
		fixcost, varcost, ap := w.optimize(mode, req)
		if varcost < impossible {
			w.setApproach(req, ap, tran)
		}
		output, err := os.ReadFile(f.Name())
		assert.T(t).This(err).Is(nil)
		return string(output), fmt.Sprint(fixcost, varcost, String(w))
	}
	test := func(query string, mode Mode, req Require, expected ...string) {
		t.Helper()
		output, plan := run(query, mode, req, true)
		for _, s := range expected {
			assert.T(t).Msg(output).That(strings.Contains(output, s))
		}
		quiet, quietPlan := run(query, mode, req, false)
		assert.T(t).This(quiet).Is("")
		assert.T(t).This(plan).Is(quietPlan)
	}
	test("comp where a is 1 and c is 3", ReadMode, NoneReq(1),
		"WHEREOPT", "colStatsFrac comp c 3 no stats, unknownFrac 0.5",
		"RangeFrac comp [a b c] 1..1,max = 0.1",
		"+c: <3..3,max>", "indexRangeFrac", "indexFilterFrac", "overallFrac",
		"candidate [a b c] scanCost", "chosen [a b c]", "setApproach comp")
	test("inven where item in (1,2)", ReadMode, NoneReq(1),
		"prefix points inven [item] npoints 2 nrows 100 frac (.5 * npoints / nrows) 0.01")
	test("customer where name in ('bob','joe')", ReadMode, NoneReq(1),
		"colStatsFrac customer name 'bob' = 0.25",
		"colStatsFrac customer name 'joe' = 0.25",
		"colStatsFrac customer name total 0.5", "no usable index, wfrac 0.5")
	test("customer where name >= 'm'", ReadMode, NoneReq(1),
		"colStatsFrac customer name >='m' = 0.3333")
	test("inven where item is 1", ReadMode, NoneReq(1),
		"singleton", "singleton, use first index [item] cost")
	test("abc where a < 1", ReadMode, OrderReq([]string{"b"}, 1),
		"does not satisfy requirement", "candidate [b] bloom [a b]", "buildKeyFilter false",
		"chosen [b] bloom [a b]")
	test("abc where a < 1", CursorMode, OrderReq([]string{"b"}, 1),
		"bloom not applicable to", "chosen [b] bloom nil")
	test("abc where a > 1", ReadMode, UniqueReq([]string{"b"}, 3),
		"lookup candidate [b] nseeks 3 cost", "not unique or not covered",
		"chosen lookup [b]")
	test("customer where name is 'joe'", ReadMode, OrderReq([]string{"city"}, 1),
		"no index satisfies requirement")
}

func TestWhere_perField(t *testing.T) {
	test := func(query string, expectedCols string, expectedUnspanable string, expectedDataExprCount int) {
		t.Helper()
		w := ParseQuery("table where "+query, testTran{}, nil).(*Where)
		actualCols := "conflict"
		actualUnspanable := "conflict"
		actualDataExprCount := 0
		if !w.conflict {
			actualCols = fmt.Sprint(w.colSpans)[3:]
			actualUnspanable = fmt.Sprint(w.unspanable)
			actualDataExprCount = w.dataExprCount
		}
		assert.T(t).Msg(query).This(actualCols).Is(expectedCols)
		assert.T(t).Msg(query).This(actualUnspanable).Is(expectedUnspanable)
		assert.T(t).Msg(query).This(actualDataExprCount).Is(expectedDataExprCount)
	}
	// nothing indexable, no columns
	test("Foo()", "[]", "[]", 1)
	// not indexable, single column
	test("a =~ 'x'", "[]", "[a]", 0)
	test("a", "[]", "[a]", 0)
	// not indexable, multiple columns (treated like no-column)
	test("F(a,b)", "[]", "[]", 1)
	// binary
	test("a is 123", "[a:[123]]", "[]", 0)
	test("a isnt 123", "[a:[<123 >123]]", "[]", 0)
	test("a < 123", "[a:[<123]]", "[]", 0)
	test("a <= 123", "[a:[<=123]]", "[]", 0)
	test("a > 123", "[a:[>123]]", "[]", 0)
	test("a >= 123", "[a:[>=123]]", "[]", 0)
	// compare to ""
	test("a isnt ''", "[a:[>'']]", "[]", 0)
	test("a < ''", "conflict", "conflict", 0)
	test("a <= ''", "[a:['']]", "[]", 0)
	test("a > ''", "[a:[>'']]", "[]", 0)
	test("a >= ''", "[a:[<max]]", "[]", 0) // everything, always matches
	// in
	test("a in (3,1,2)", "[a:[1 2 3]]", "[]", 0)
	// range
	test("a > 3 and a < 6", "[a:[>3_<6]]", "[]", 0)
	test("a >= 3 and a <= 6", "[a:[>=3_<=6]]", "[]", 0)
	// type
	test("String?(a)", "[a:['' >=PackString_<PackDate]]", "[]", 0)
	test("Number?(a)", "[a:[>=PackMinus_<PackString]]", "[]", 0)
	test("Date?(a)", "[a:[>=PackDate_<PackDate+1]]", "[]", 0)
	// or
	test("a is 0 or b is 0", "[]", "[]", 1)
	test("a is 0 or a =~ 'x'", "[]", "[a]", 0)
	test("a is 0 or a > 6", "[a:[0 >6]]", "[]", 0)
	test("a is false and (b is 1 or b is 2)", "[a:[false] b:[1 2]]", "[]", 0)
	test("a is 1 or a is 2 or a is 3", "[a:[1 2 3]]", "[]", 0)
	test("a is 1 or a is 2 or a is 1", "[a:[1 2]]", "[]", 0)
	test("a is 1 or a in (1,2,3) or a is 2", "[a:[1 2 3]]", "[]", 0)
	test("a > 3 or a > 6", "[a:[>3]]", "[]", 0)
	test("a > 3 or a is 6", "[a:[>3]]", "[]", 0)
	test("a > 6 or a > 3", "[a:[>3]]", "[]", 0)
	test("a is 6 or a > 3", "[a:[>3]]", "[]", 0)
	test("Number?(a) or String?(a)", "[a:['' >=PackMinus_<PackDate]]", "[]", 0)
	test("String?(a) or Number?(a)", "[a:['' >=PackMinus_<PackDate]]", "[]", 0)
	// multiple
	test("a is 123 and b is 456", "[a:[123] b:[456]]", "[]", 0)
	test("a isnt 'm' and a > 'a'", "[a:[>'a'_<'m' >'m']]", "[]", 0)
	test("a isnt '' and a > 'm'", "[a:[>'m']]", "[]", 0)
	test("a isnt '' and a in ('','m')", "[a:['m']]", "[]", 0)
	test("a isnt '' and String?(a)", "[a:[>=PackString_<PackDate]]", "[]", 0)
	// intersect
	test("a in (1,2,3) and a in (1,2,3)", "[a:[1 2 3]]", "[]", 0)
	test("a in (1,2,3) and a in (2,3,4)", "[a:[2 3]]", "[]", 0)
	test("a in (1,2,3) and a is 2", "[a:[2]]", "[]", 0)
	test("a in (1,2,3) and a >= 2", "[a:[2 3]]", "[]", 0)
	test("a < 5 and a > 2", "[a:[>2_<5]]", "[]", 0)
	test("a < 5 and a <= 5", "[a:[<5]]", "[]", 0)
	test("a >= 5 and a > 5", "[a:[>5]]", "[]", 0)
	// conflict
	test("a in (1,2,3) and a in (4,5,6)", "conflict", "conflict", 0)
	test("a in (1,3,5) and a in (2,4,6)", "conflict", "conflict", 0)
	test("a < 5 and a > 6", "conflict", "conflict", 0)
	// mixed: indexable + not indexable
	test("a is 123 and F(a)", "[a:[123]]", "[a]", 0)
	test("a is 123 and F(b)", "[a:[123]]", "[b]", 0)
	test("a is 123 and F(a,b)", "[a:[123]]", "[]", 1)
	// multiple non-indexable expressions
	test("F(a) and F(b)", "[]", "[a b]", 0)
	test("F(a,b) and F(c)", "[]", "[c]", 1) // multi-col treated as no-col
}

func TestWhere_span_none(t *testing.T) {
	x := span{}
	assert.T(t).That(x.none())
	x.org = side{val: "a"}
	assert.T(t).That(x.none())
}

func TestWhere_indexSpans(t *testing.T) {
	var idx []string
	test := func(query string, expected string) {
		t.Helper()
		w := ParseQuery(query, testTran{}, nil).(*Where)
		pf, _, _ := perField(w.expr.Exprs, w.source.Header().Physical())
		idxSpans := indexSpans(idx, pf)
		assert.T(t).This(fmt.Sprint(idxSpans)).Is("[" + expected + "]")
	}

	idx = []string{"a", "b", "c"}
	test("comp where a is 1", "[1]")
	test("comp where a is 1 and c is 2", "[1]")
	test("comp where a is 1 and b is 2", "[1] [2]")
	test("comp where a is 1 and b is 2 and c is 3", "[1] [2] [3]")
	test("comp where a >= 4", "[>=4]")
	test("comp where a >= 4 and b is 2", "[>=4]")
	test("comp where a is 2 and b >= 4", "[2] [>=4]")
	test("comp where a in (1,2) and b in (3,4)", "[1 2] [3 4]")
	test("comp where a is '' and b isnt 0", "[''] [<0 >0]")
	test("comp where a > ''", "[>'']")

	idx = []string{"id"}
	test("customer where id is 'e'", "['e']")
}

func TestWhere_explodeIndexSpans(t *testing.T) {
	idx := []string{"a", "b", "c"}
	test := func(query string, expected string) {
		t.Helper()
		w := ParseQuery("comp where "+query, testTran{}, nil).(*Where)
		pf, _, _ := perField(w.expr.Exprs, w.source.Header().Physical())
		idxSpans := indexSpans(idx, pf)
		exploded := explodeIndexSpans(idxSpans, [][]span{nil})
		assert.T(t).This(fmt.Sprint(exploded)).Is("[" + expected + "]")
	}
	test("a is 1", "[1]")
	test("a is 1 and b is 2", "[1 2]")
	test("a is 1 and b is 2 and c is 3", "[1 2 3]")
	test("a >= 4", "[>=4]")
	test("a is 2 and b >= 4", "[2 >=4]")
	test("a in (1,2) and b in (3,4)", "[1 3] [1 4] [2 3] [2 4]")
	test("a in (1,2) and b >= 4", "[1 >=4] [2 >=4]")
	test("a is '' and b isnt 0", "['' <0] ['' >0]")
}

func TestWhere_perIndex(t *testing.T) {
	d := func(args ...float64) float64 {
		frac := 1.0
		for i, a := range args {
			frac *= damp(i, a)
		}
		return frac
	}
	f := func(x float64) string {
		return fmt.Sprintf("%.2g", x)
	}
	test := func(query string, expected string, wfrac float64) {
		t.Helper()
		w := ParseQuery(query, testTran{}, nil).(*Where)
		w.optInit() // runs perIndex
		assert.T(t).This(fmt.Sprint(w.idxSels)).Is("[" + expected + "]")
		assert.T(t).Msg(w.wfrac).This(f(w.wfrac)).Is(f(wfrac))
	}

	// comp: key(a,b,c) nrows = 1000
	test("comp where a is 1",
		"(a,b,c) a: <1..1,max> = pr: .1", .1)
	test("comp where a is 1 and b is 2",
		"(a,b,c) a,b: <1,2..1,2,max> = pr: .01", .01)
	test("comp where a is 1 and b is 2 and c is 3",
		"(a,b,c) a,b,c: <1,2,3> = singleton", 0)
	test("comp where a is 1 and b >= 2",
		"(a,b,c) a,b: <1,2..1,max> = pr: .08", .08)

	test("comp where a > 4",
		"(a,b,c) a: <4,max..max> = pr: .5", .5)
	test("comp where a <= 4",
		"(a,b,c) a: <..4,max> = pr: .5", .5)
	test("comp where a is 2 and b >= 4",
		"(a,b,c) a,b: <2,4..2,max> = pr: .06", .06)
	test("comp where a in (1,2) and b in (3,4)",
		"(a,b,c) a,b: <1,3..1,3,max | 1,4..1,4,max | "+
			"2,3..2,3,max | 2,4..2,4,max> = pr: .04", .04)
	test("comp where a in (1,2) and b > 4",
		"(a,b,c) a,b: <1,4,max..1,max | 2,4,max..2,max> = pr: .1", .1)
	test("comp where a is 1 or a > 3",
		"(a,b,c) a: <1..1,max | 3,max..max> = pr: .7", .7)
	test("comp where a isnt 5",
		"(a,b,c) a: <..5 | 5,max..max> = pr: .9", .9)
	test("comp where a is '' and b isnt 0",
		"(a,b,c) a,b: <..'',0 | '',0,max..'',max> = pr: .09", .09)

	test("comp where b is 2",
		"(a,b,c) +b: <2..2,max> = ir: .5", .5)
	test("comp where F(b)",
		"(a,b,c) = if: .5", .5)
	test("comp where b in (2,3)",
		"(a,b,c) = if: .5", .5)
	test("comp where b is 1 and c in (2,3)",
		"(a,b,c) +b: <1..1,max> = ir: .5 if: .71", d(.5, .5))
	test("comp where b is 2 and c is 3", // skip scan on (b,c)
		"(a,b,c) +b,c: <2,3..2,3,max> = ir: .35", d(.5, .5))
	test("comp where a is 1 and c is 3", // prefix(a) + skip scan(b)
		"(a,b,c) a: <1..1,max> +c: <3..3,max> = pr: .1 ir: .071", d(.1, .5))

	test("comp where b >= 2 and b <= 4",
		"(a,b,c) +b: <2..4,max> = ir: .5", .5)
	test("comp where b > 2",
		"(a,b,c) +b: <2,max..max> = ir: .5", .5)
	test("comp where b < 5",
		"(a,b,c) +b: <..5> = ir: .5", .5)

	test("comp where a > 1 and F(c)", // prefix(a) + indexFilter(c)
		"(a,b,c) a: <1,max..max> = pr: .8 if: .71", d(.5, .8))
	test("comp where a > 1 and F(a)",
		"(a,b,c) a: <1,max..max> = pr: .8 if: .71", d(.5, .8))
	test("comp where a > 1 and F(a) and G(a)",
		"(a,b,c) a: <1,max..max> = pr: .8 if: .59", d(.5, .5, .8))
	test("comp where a is 1 and Foo()", "(a,b,c) a: <1..1,max> = pr: .1 if: 1 df", d(.1, .5))

	// table: key(a) nrows = 100
	test("table where a >= ''",
		"(a) a: <''..max> = pr: 1", 1) //TODO skip useless
	test("table where F()",
		"", .5)
	test("table where F(c)",
		"", .5)

	// inven: key(item) nrows = 100
	test("inven where item >= 5",
		"(item) item: <5..max> = pr: .5", .5)
	test("inven where item < 3 and item > 3",
		"", 0) // conflict
	test("inven where item in (1,2,3,4)",
		"(item) item: <1 | 2 | 3 | 4> = pr: .02", .02)
	test("inven where item > 2 and item < 4",
		"(item) item: <2..4> = pr: .2", .2)
	test("inven where item > 2 and item < 4 and qty",
		"(item) item: <2..4> = pr: .2 df", .2*math.Sqrt(.5))
	test("inven where qty > 5",
		"", .5)

	// comp: additional wfrac tests
	test("comp where a > 1",
		"(a,b,c) a: <1,max..max> = pr: .8", .8)
	test("comp where a > 1 and F(a)",
		"(a,b,c) a: <1,max..max> = pr: .8 if: .71", .5*math.Sqrt(.8))
	test("comp where a > 1 and F(c)",
		"(a,b,c) a: <1,max..max> = pr: .8 if: .71", .5*math.Sqrt(.8))
	test("comp where a is 1",
		"(a,b,c) a: <1..1,max> = pr: .1", .1)

	// hist: key(date,item,id) index(item) nrows = 100
	test("hist where date is 3",
		"(date,item,id) date: <3..3,max> = pr: .1 (item,date,id) +date: <3..3,max> = ir: .5", .1)

	// comp2: index(b) key(a,b,c) nrows = 0
	// (b) will be (b,a,c) after adding key columns to make it unique
	// so it should get a skip scan the same as (a,b,c)
	test("comp2 where a is 1 and b is 2 and c is 3",
		"(a,b,c) a,b,c: <1,2,3> = singleton", 0)
	test("comp2 where c is 1",
		"(a,b,c) +c: <1..1,max> = ir: .5 (b,a,c) +c: <1..1,max> = ir: .5", .5)
	test("comp2 where a is 1 and b is 2",
		"(a,b,c) a,b: <1,2..1,2,max> = pr: .01 (b,a,c) b,a: <2,1..2,1,max> = pr: .01", .01)

	test("ixftab where c is 8",
		"(b,c,a) +c: <8..8,max> = ir: .5", .5)

	// prefix bug
	test("comp where a in ('', '1') and b is ''",
		"(a,b,c) a,b: <..'','',max | '1'..'1','',max> = pr: .11", .11)

	// skip scan bug
	test("comp where b = '' and c = ''",
		"(a,b,c) +b,c: <..'','',max> = ir: .35", d(.5, .5))
}

func TestWhere_singletonSkipsPrefixFrac(t *testing.T) {
	schema := NewAdminParser("comp (a,b,c) key(b) index(a) key(c)").Schema()
	setFields(&schema)
	tran := &overlapTran{QueryTran: testTran{}, schema: &schema,
		info: &meta.Info{Table: "comp", Nrows: 1000, Size: 100_000}}
	w := ParseQuery("comp where a > 1 and c = 3", tran, nil).(*Where)
	w.optInit()
	assert.T(t).That(w.singleton)
	assert.T(t).This(w.idxSels[0].index).Is([]string{"c"})
	assert.T(t).This(tran.rangeFracCalls).Is(0)
}

func TestWhere_supersetPrefix(t *testing.T) {
	test := func(indexes, where string, expected float64) *Where {
		t.Helper()
		schema := NewAdminParser("comp (id,a,b,c) key(id) " + indexes).Schema()
		setFields(&schema)
		tran := &overlapTran{QueryTran: testTran{}, schema: &schema,
			info: &meta.Info{Table: "comp", Nrows: 1000, Size: 100_000}}
		w := ParseQuery("comp where "+where, tran, nil).(*Where)
		nrows, _ := w.Nrows()
		assert.T(t).Msg(indexes, where).This(w.wfrac).Is(expected)
		assert.T(t).This(nrows).Is(int(math.Round(expected * 1000)))
		return w
	}
	// Equal probes: b must not reduce the overall estimate a second time.
	w := test("index(a) index(a,b)", "a = 1 and b = 2", .3)
	a := w.getIdxSel([]string{"a", "id"})
	assert.T(t).This(a.indexRangeFrac).Is(.3)
	assert.T(t).This(a.indexFilterFrac).Is(1.)
	assert.T(t).That(a.hasDataFilter) // b still needs filtering when using (a)
	test("index(a,b) index(a)", "a = 1 and b = 2", .3)
	test("index(a) index(b,a)", "a = 1 and b = 2", .3)
	// Predicates outside the superset probe still reduce the estimate.
	test("index(a) index(a,b)", "a = 1 and b = 2 and c = 3", .3*math.Sqrt(.5))
	// Equal and unrelated prefix sets are not strict supersets.
	test("index(a) index(a,c)", "a = 1 and b = 2", .3*math.Sqrt(.5))
	test("index(a) index(b)", "a = 1 and b = 2", .3*math.Sqrt(.5))
	// Skip scan columns are estimates, not part of the btree probe.
	test("index(a) index(c,a,b)", "a = 1 and b = 2", .3*math.Sqrt(.5))
}

func TestWhere_stats_wfrac(t *testing.T) {
	pack := func(s string) string { return Pack(SuStr(s)) }
	stats := stats.Stats{
		"customer": {
			Count: 100,
			Columns: map[string]stats.ColStats{
				"name": {
					Cardinality: 5,
					Quantiles: []string{
						pack("a"), pack("c"), pack("m"), pack("s")},
					Tops:     []stats.Top{{Value: pack("joe"), Frac: .25}},
					TailFrac: .75,
				},
				"city": {
					Cardinality: 4,
					Quantiles: []string{
						pack("a"), pack("c"), pack("m"), pack("s")},
					Tops:     []stats.Top{{Value: pack("paris"), Frac: .3}},
					TailFrac: .7,
				},
			},
		},
	}
	tran := testTran{stats: stats}
	test := func(query string, expected float64) {
		t.Helper()
		w := ParseQuery(query, tran, nil).(*Where)
		w.optInit()
		assert.T(t).Msg(query).This(w.wfrac).Is(expected)
	}
	// no usable index prefix => use stats
	test("customer where name is 'joe'", .25)
	test("customer where name is 'bob'", .75/4) // tail estimate
	test("customer where name in ('joe','bob')", .25+.75/4)
	test("customer where name >= 'm'", 1.-2./3.)
	test("customer where name < 'c'", 1./3.)
	test("customer where name <= 'c'", 2./3.)
	// city has stats
	test("customer where city is 'paris'", .3)
	test("customer where city is 'london'", .7/3) // tail estimate
	test("customer where city >= 'm'", 1.-2./3.)
	// two columns with stats: fracs sorted, smallest * sqrt(second)
	test("customer where name is 'joe' and city is 'paris'",
		.25*math.Sqrt(.3))
	test("customer where name is 'joe' and city is 'london'",
		.7/3*math.Sqrt(.25))
	test("customer where name is 'bob' and city is 'paris'",
		.75/4*math.Sqrt(.3))
	test("customer where name is 'bob' and city is 'london'",
		.75/4*math.Sqrt(.7/3))
	test("customer where name is 'joe' and city >= 'm'",
		.25*math.Sqrt(1./3.))
	// unspanable
	test("customer where F(name)", .5)
}

func TestWhere_stats_upperTail(t *testing.T) {
	quantiles := make([]string, 51)
	for i := range quantiles {
		quantiles[i] = Pack(DateFromLiteral("19871201"))
	}
	quantiles[49] = Pack(DateFromLiteral("20260629"))
	quantiles[50] = Pack(DateFromLiteral("20260917"))
	tran := upperTailTran{testTran{stats: stats.Stats{
		"ar_payments": {Count: 270021, Columns: map[string]stats.ColStats{
			"arpay_date": {Quantiles: quantiles},
		}},
	}}}
	test := func(date string) {
		t.Helper()
		w := ParseQuery(`ar_payments where bizpartner_num is #20230529.143324
			and arpay_date >= #`+date+` and arpay_type is "PY"
			and arpay_void? isnt true`, tran, nil).(*Where)
		_, _, ap := w.optimize(ReadMode, NoneReq(1))
		approach := ap.(*whereApproach)
		// Check the chosen strategy rather than the exact cost: the
		// highly-selective bizpartner index must win with no bloom whether
		// the date falls in the last interval (20260721) or beyond the
		// sampled bounds (20260918). A bad upper-tail estimate would give
		// the date index a zero/small range frac and let it win instead.
		assert.T(t).Msg(date).This(approach.index).Is([]string{"bizpartner_num", "arpay_num"})
		assert.T(t).This(approach.bloomSel).Is(nil)
	}
	test("20260721")
	test("20260918")
}

type upperTailTran struct {
	testTran
}

func (upperTailTran) GetSchema(string) *Schema {
	schema := NewAdminParser(`ar_payments (arpay_num, bizpartner_num, arpay_date,
		arpay_type, arpay_void?, glacct_num_bank, arpay_deposit, arpay_reconciled)
		key(arpay_num)
		index(glacct_num_bank, arpay_deposit, arpay_reconciled, arpay_date, arpay_num)
		index(bizpartner_num, arpay_num)`).Schema()
	setFields(&schema)
	return &schema
}

func (upperTailTran) GetInfo(string) *meta.Info {
	return &meta.Info{Table: "ar_payments", Nrows: 270021, Size: 100_000_000}
}

func (upperTailTran) RangeFrac(_ string, iIndex int, _, _ string) float64 {
	if iIndex == 2 {
		return 4.0 / 270021
	}
	return 1
}

type wtestTran struct {
	testTran
}

func (t wtestTran) RangeFrac(table string, iIndex int, org, end string) float64 {
	return .5
}

// Verify index selection ranges match actual expression evaluation
func TestWhere_consistent(t *testing.T) {
	assert := assert.T(t)
	strs := []string{"0", "1", "-1", "''", "'foo'", "true", "false", "#20230812"}
	vals := []Value{Zero, One, MinusOne, EmptyStr, SuStr("foo"), True, False,
		DateFromLiteral("20230812")}
	cols := []string{"a"}
	hdr := SimpleHeader(cols)
	test := func(lhs int, op string, rhs int) {
		t.Helper()
		rec := new(RecordBuilder).Add(vals[lhs].(Packable)).Build()
		c := &ast.RowContext{Hdr: hdr, Row: NewRow(rec)}
		query := "table where a " + op + " " + strs[rhs]
		w := ParseQuery(query, wtestTran{}, nil).(*Where)
		w.optInit()
		e := w.expr.Exprs[0]
		assert.That(e.CanEvalRaw(cols))
		eval := e.Eval(c) == True
		// fmt.Println(eval, "\t", strs[lhs], op, strs[rhs])
		var ixrange bool
		if !w.conflict {
			idxsel := w.idxSels[0]
			packed := Pack(vals[lhs].(Packable))
			for _, pr := range idxsel.prefixRanges {
				if pr.isPoint() {
					ixrange = ixrange || packed == pr.Org
					// fmt.Printf("%q == %q\n", packed, pr.org)
				} else { // range
					ixrange = ixrange || pr.Org <= packed && packed < pr.End
					// fmt.Printf("%q <= %q < %q\n", pr.org, packed, pr.end)
				}
			}
		}
		assert.Msg(strs[lhs], op, strs[rhs]).This(ixrange).Is(eval)
	}
	ops := []string{"is", "isnt", "<", "<=", ">", ">="}
	for lhs := range vals {
		for _, op := range ops {
			for rhs := range vals {
				test(lhs, op, rhs)
			}
		}
	}
}

func TestFracPos(t *testing.T) {
	tt := testTran{}
	test := func(expected float64, digits ...int) {
		t.Helper()
		var enc ixkey.Encoder
		for _, d := range digits {
			enc.Add(Pack(SuInt16(d)))
		}
		key := enc.String()
		f := tt.fracPos(key, true)
		assert.T(t).That(math.Abs(f-expected) < .0001)
	}
	test(0)
	test(.5, 5)
	test(.234, 2, 3, 4)
}

func TestWhere_Select(t *testing.T) {
	db := heapDb()
	defer db.Close()
	db.adm("create lin(a,b,c) key(a,b)")
	db.act("insert { a: 1, b: 2, c: 3 } into lin")
	db.act("insert { a: 4, b: 5, c: 6 } into lin")
	db.act("insert { a: 7, b: 5, c: 8 } into lin")
	db.act("insert { a: 9, b: 0, c: 3 } into lin")

	query := "lin where b = 5"
	tran := db.NewReadTran(AllPerms)
	q := ParseQuery(query, tran, nil)
	cols := []string{"a", "b"}
	q = setupIndex(q, CursorMode, tran, cols)
	sels := Sels{{"a", Pack(IntVal(4))}, {"b", Pack(IntVal(5))}}
	q.Select(sels)
	assert.This(queryAll2(q)).Is("a=4 b=5 c=6")
	q.Select(nil)
	assert.This(queryAll2(q)).Is("a=4 b=5 c=6 | a=7 b=5 c=8")

	q = ParseQuery(query, tran, nil)
	q = setupIndex(q, CursorMode, tran, cols)
	sels = Sels{{"a", Pack(IntVal(1))}, {"b", Pack(IntVal(2))}} // conflict
	q.Select(sels)
	assert.This(queryAll2(q)).Is("")
	q.Select(nil)
	assert.This(queryAll2(q)).Is("a=4 b=5 c=6 | a=7 b=5 c=8")

	// select with col not in index fields (c not in key(a,b))
	q = ParseQuery(query, tran, nil)
	q = setupIndex(q, CursorMode, tran, cols)
	q.Select(Sels{{"a", Pack(IntVal(4))}, {"c", Pack(IntVal(6))}})
	assert.This(queryAll2(q)).Is("a=4 b=5 c=6")
}

func TestWhere_fixed(t *testing.T) {
	test := func(query, expected string) {
		t.Helper()
		w := ParseQuery("table where "+query, testTran{}, nil).(*Where)
		assert.T(t).This(w.Fixed().String()).Is(expected)
	}
	test("a", "[]")
	test("a is 1", "[a=(1)]")
	test("a is 1 and b is 2", "[a=(1), b=(2)]")
	test("a in (1,2,3)", "[a=(1,2,3)]")
	test("a is 1 and a is 1", "[a=(1)]")
	test("a in (1,2) and a is 1", "[a=(1)]")
	test("a in (1,2,3) and a in (2,3,4)", "[a=(2,3)]")
	test("a in (1,2) and a in (3,4)", "[]")
}

func TestWhere_skipScan(t *testing.T) {
	db := heapDb()
	defer db.Close()
	db.adm("create table (a,b,c) key(a,b,c)")
	for a := range 3 {
		for b := range 5 {
			for c := range 2 {
				db.act(fmt.Sprintf("insert { a: %d, b: %d, c: %d } into table",
					a+1, b+1, c+1))
			}
		}
	}
	test := func(query, idxSel, result string) {
		t.Helper()
		tran := db.NewReadTran(AllPerms)
		q := ParseQuery(query, tran, nil)
		q, _, _ = Setup(&Thread{}, q, CursorMode, tran)
		w := q.(*Where)
		assert.T(t).This(w.idxSelBase.String()).Is(idxSel)
		assert.This(queryAll2(q)).Is(result)
	}

	// pure prefix, no skip scan
	test("table where a is 2",
		"(a,b,c) a: <2..2,max> = pr: .33",
		"a=2 b=1 c=1 | a=2 b=1 c=2 | a=2 b=2 c=1 | a=2 b=2 c=2 | "+
			"a=2 b=3 c=1 | a=2 b=3 c=2 | a=2 b=4 c=1 | a=2 b=4 c=2 | "+
			"a=2 b=5 c=1 | a=2 b=5 c=2")
	test("table where a = 2 and b >= 4",
		"(a,b,c) a,b: <2,4..2,max> = pr: .13",
		"a=2 b=4 c=1 | a=2 b=4 c=2 | a=2 b=5 c=1 | a=2 b=5 c=2")

	// pure skip scan, no prefix
	test("table where b = 5",
		"(a,b,c) +b: <5..5,max> = ir: .5",
		"a=1 b=5 c=1 | a=1 b=5 c=2 | a=2 b=5 c=1 | a=2 b=5 c=2 | "+
			"a=3 b=5 c=1 | a=3 b=5 c=2")
	test("table where b = 5 and c = 2",
		"(a,b,c) +b,c: <5,2..5,2,max> = ir: .35",
		"a=1 b=5 c=2 | a=2 b=5 c=2 | a=3 b=5 c=2")

	// prefix + skip on adjacent column
	test("table where a > 1 and b = 3",
		"(a,b,c) a: <1,max..max> +b: <3..3,max> = pr: .67 ir: .41",
		"a=2 b=3 c=1 | a=2 b=3 c=2 | a=3 b=3 c=1 | a=3 b=3 c=2")

	// prefix + range skip on non-adjacent column (gap)
	test("table where a > 1 and c > 1",
		"(a,b,c) a: <1,max..max> +c: <1,max..max> = pr: .67 ir: .41",
		"a=2 b=1 c=2 | a=2 b=2 c=2 | a=2 b=3 c=2 | a=2 b=4 c=2 | "+
			"a=2 b=5 c=2 | a=3 b=1 c=2 | a=3 b=2 c=2 | a=3 b=3 c=2 | "+
			"a=3 b=4 c=2 | a=3 b=5 c=2")

	// empty string skip scan (verifies encoding edge case)
	db.adm("create strtab (name, path) key(name, path)")
	for i := range 5 {
		name := fmt.Sprintf("n%02d", i)
		db.act(fmt.Sprintf("insert { name: '%s', path: '' } into strtab", name))
		for j := range 3 {
			db.act(fmt.Sprintf("insert { name: '%s', path: '/x%02d' } into strtab", name, j))
		}
	}
	test("strtab where path = ''",
		"(name,path) +path: <..'',max> = ir: .5",
		"name=n00 | name=n01 | name=n02 | name=n03 | name=n04")
}

func TestWhere_Select_recalcIdxSel(t *testing.T) {
	db := heapDb()
	defer db.Close()
	db.adm("create table (a,b,c) key(a,b,c)")
	for a := range 3 {
		for b := range 5 {
			db.act(fmt.Sprintf("insert { a: %d, b: %d, c: 9 } into table", a+1, b+1))
		}
	}

	tran := db.NewReadTran(AllPerms)
	q := ParseQuery("table where b > 2", tran, nil)
	q = setupIndex(q, CursorMode, tran, []string{"a", "b", "c"})
	w := q.(*Where)
	assert.T(t).That(w.idxSelBase != nil)
	assert.T(t).This(w.idxSelBase.skipLen).Is(1)

	q.Select(Sels{{"a", Pack(IntVal(2))}})
	assert.T(t).This(w.idxSelActive.prefixLen).Is(2)
	assert.T(t).This(w.idxSelActive.skipLen).Is(0)
	assert.This(queryAll2(q)).Is("a=2 b=3 c=9 | a=2 b=4 c=9 | a=2 b=5 c=9")
}

// TestWhere_Select_conflict tests that Select with a value conflicting with
// the where range constraint sets a no-scan conflict marker (not a full scan).
// where a > 1 means a is NOT fixed, so selectFixed doesn't catch a=0;
// the conflict must be detected in mergeColSpans / recalcIdxSel.
func TestWhere_Select_conflict(t *testing.T) {
	setup := func(where string) *Where {
		t.Helper()
		w := ParseQuery("comp where "+where, testTran{}, nil).(*Where)
		w.optInit()
		w.idxSelBase = w.idxSels[0]
		w.fixed = nil
		w.singleton = false
		return w
	}

	// full recalc path: first select, a=0 conflicts with where a>1
	w := setup("a > 1")
	w.Select(Sels{{"a", Pack(SuInt16(0))}})
	assert.T(t).Msg("recalc conflict").That(w.selConflict)

	// fast-path: first select a=2 (non-conflict), then a=0 conflicts
	w = setup("a > 1")
	w.Select(Sels{{"a", Pack(SuInt16(2))}})
	assert.T(t).Msg("non-conflict").That(!w.selConflict)
	w.Select(Sels{{"a", Pack(SuInt16(0))}}) // conflict
	assert.T(t).Msg("conflict").This(w.selConflict)
}

func TestWhere_bug(t *testing.T) {
	db := heapDb()
	defer db.Close()
	db.adm("create table (a,b,c,d) key(a,b,c) index(b)")
	db.act("insert { a: 1, b: 2, c: 3, d: 4 } into table")
	db.act("insert { a: 4, b: 5, c: 6, d: 7 } into table")
	db.act("insert { a: 7, b: 5, c: 8, d: 9 } into table")
	db.act("insert { a: 9, b: 0, c: 3, d: 4 } into table")
	tran := db.NewReadTran(AllPerms)
	q := ParseQuery("table where a=1 and b=2 and c=3", tran, nil)
	q, _, _ = Setup(&Thread{}, q, ReadMode, tran)
	assert.This(Strategy2(q)).Like(`
		table^(a,b,c)
		where*1 a is 1 and b is 2 and c is 3`)
}

func TestWhere_keyfixed(t *testing.T) {
	db := heapDb()
	defer db.Close()
	db.adm("create table (a,b,c,d) key(a)")
	db.act("insert { a: 1, b: 2, c: 3, d: 4 } into table")
	db.act("insert { a: 4, b: 5, c: 6, d: 7 } into table")
	tran := db.NewReadTran(AllPerms)
	q := ParseQuery("table where a=4", tran, nil)
	index := []string{"b"}
	q, _, _ = SetupReq(nil, q, ReadMode, tran, OrderReq(index, 1))
	assert.That(q.fastSingle())
	th := &Thread{}
	sels := Sels{{"b", Pack(IntVal(5))}}
	row := q.Lookup(th, sels)
	hdr := q.Header()
	assert.This(row2str(hdr, row)).Is("a=4 b=5 c=6 d=7")

	q.Select(sels)
	row = q.Get(th, Next)
	assert.This(row2str(hdr, row)).Is("a=4 b=5 c=6 d=7")
	row = q.Get(th, Next)
	assert.That(row.Eof())
}

func TestSplit(t *testing.T) {
	// Test empty
	sels := Sels{}
	index := []string{"a"}
	isels, osels := Split(false, sels, index)
	assert.T(t).This(isels).Is(nil)
	assert.T(t).This(osels).Is(nil)

	// Test all in index
	sels = Sels{{"a", "1"}, {"b", "2"}}
	index = []string{"a", "b"}
	isels, osels = Split(false, sels, index)
	assert.T(t).This(isels).Is(Sels{{"a", "1"}, {"b", "2"}})
	assert.T(t).This(osels).Is(nil)

	// Test none in index
	sels = Sels{{"c", "3"}, {"d", "4"}}
	index = []string{"a", "b"}
	isels, osels = Split(false, sels, index)
	assert.T(t).This(isels).Is(nil)
	assert.T(t).This(osels).Is(Sels{{"c", "3"}, {"d", "4"}})

	// Test mixed
	sels = Sels{{"a", "1"}, {"c", "3"}, {"b", "2"}, {"d", "4"}}
	index = []string{"a", "b"}
	isels, osels = Split(false, sels, index)
	// iflds should contain "a" and "b", in some order, ivals accordingly
	// oflds "c" and "d"
	assert.T(t).This(len(isels)).Is(2)
	assert.T(t).This(len(osels)).Is(2)
	// Check that iflds are in index
	for _, sel := range isels {
		if !slices.Contains(index, sel.col) {
			t.Errorf("isels contains %s not in index", sel.col)
		}
	}
	for _, sel := range osels {
		if slices.Contains(index, sel.col) {
			t.Errorf("osels contains %s which is in index", sel.col)
		}
	}
	// Check vals match flds order
	expected := map[string]string{"a": "1", "b": "2", "c": "3", "d": "4"}
	for _, sel := range isels {
		assert.T(t).This(sel.val).Is(expected[sel.col])
	}
	for _, sel := range osels {
		assert.T(t).This(sel.val).Is(expected[sel.col])
	}
}

func TestWhere_SelOrgNotFull(t *testing.T) {
	db := heapDb()
	defer db.Close()
	db.adm("create table (a,b,c,d) index(a,c) key(a,b)") // index must be first
	// note: index(a,c) will be (a,c,b) with key(a,b) added for uniqueness
	db.act("insert { a: 1, b: 2, c: 3, d: 4 } into table")
	db.act("insert { a: 4, b: 5, c: 6, d: 7 } into table")
	db.act("insert { a: 7, b: 5, c: 8, d: 9 } into table")
	tran := db.NewReadTran(AllPerms)
	q := ParseQuery("table where b=5", tran, nil)
	// b is fixed, so index (a,c) can provide order (a,b)
	// (a,c) and (a,b) have the same cost so Where picks the first (a,c)
	// but (a,c) doesn't support lookups on (a,b) even with fixed
	key := []string{"a", "b"}
	q, _, _ = SetupReq(nil, q, ReadMode, tran, UniqueReq(key, 1))
	q.Lookup(nil, Sels{{"a", Pack(SuInt16(4))}, {"b", Pack(SuInt16(5))}})
}

func TestWhere_Cost(t *testing.T) {
	assert := assert.T(t).This
	type Eg struct {
		// irFrac is the selectivity of the index range (or 1 for all)
		irFrac float64
		// ifFrac is the selectivity of the index filter (or 1 for none)
		ifFrac float64
		kf     bool
		// df is whether there is additional filtering of the data
		df bool
		// inFrac is the amount the caller expects to read
		inFrac float64
	}
	// 1000 rows of 200 byte records read via a non-physical-order index
	const realCost = 360_000
	test := func(eg *Eg, expected Cost) {
		t.Helper()
		// defaults
		if eg.irFrac == 0 {
			eg.irFrac = 1
		}
		if eg.ifFrac == 0 {
			eg.ifFrac = 1
		}
		if eg.inFrac == 0 {
			eg.inFrac = 1
		}
		cost :=
			WhereCost(1000, realCost, eg.inFrac, eg.irFrac, eg.ifFrac, eg.kf || eg.ifFrac < 1, eg.df)
		assert(cost).Is(expected)
	}
	// baseline: all defaults => the scan cost
	test(&Eg{}, 360_000)
	// irFrac only
	test(&Eg{irFrac: 1.0 / 1000}, 360)
	// dataFilter triggers pessimistic guard on inFrac
	test(&Eg{df: true, inFrac: .01}, 92_700)
	// ifFrac < 1 triggers pessimistic guard
	test(&Eg{ifFrac: 0.5}, 255_000)
	// ifFrac < 1 + inFrac with pessimistic guard
	test(&Eg{ifFrac: 0.1, inFrac: 0.5}, 81_875)
	// both irFrac and ifFrac
	test(&Eg{irFrac: 0.1, ifFrac: 0.5}, 25_500)
	// dataFilter + ifFrac
	test(&Eg{df: true, ifFrac: 0.5}, 255_000)
	// all parameters non-default
	test(&Eg{irFrac: 0.5, ifFrac: 0.5, df: true, inFrac: 0.5}, 79_688)
	// inFrac without pessimistic guard (no dataFilter, ifFrac=1)
	test(&Eg{inFrac: 0.5}, 180_000)
	// irFrac + inFrac: no guard (pure index range, ifFrac=1, no dataFilter)
	test(&Eg{irFrac: 0.1, inFrac: 0.5}, 18_000)
	// dataFilter=true with inFrac=1: guard is no-op, same cost as baseline
	test(&Eg{df: true}, 360_000)
	// irFrac + dataFilter + small inFrac: guard applied to narrowed range
	test(&Eg{irFrac: 0.5, df: true, inFrac: 0.01}, 46_350)
	// A key filter still materializes keys when its selectivity is one.
	test(&Eg{kf: true}, 410_000)
	assert(WhereCost(1000, 100_000, 0, 1, 1, true, true)).Is(0)
	assert(WhereCost(1000, 100_000, 1, 1, 0, true, false)).Is(100_000)
	assert(WhereCost(1000, 1_000_000, 1, 1, 0, true, false)).Is(100_000)
	// Low scan estimates must not subtract from the fixed index cost.
	assert(WhereCost(1000, 0, 1, 1, 1, false, false)).Is(50_000)
	assert(WhereCost(1000, 10_000, 1, 1, .5, true, false)).Is(100_000)
	assert(WhereCost(1000, 50_000, 1, 1, .5, true, false)).Is(100_000)
}

func TestWhere_Damp(t *testing.T) {
	frac := .25
	for i := range 5 {
		f := damp(i, frac)
		assert.T(t).This(f).Is(math.Pow(frac, 1.0/float64(int(1)<<i)))
	}
}

func TestWhere_Cost2(t *testing.T) {
	test := func(inFrac, ir1, if1, ir2, mainIf, combined float64,
		kf1, kf2, df bool, fix, variable Cost) {
		t.Helper()
		f, v := WhereCost2(1000, 200_000, inFrac, ir1, if1, ir2, mainIf, combined, kf1, kf2, df)
		assert.T(t).This(f).Is(fix)
		assert.T(t).This(v).Is(variable)
	}
	test(1, 1, 1, 1, 1, 1, false, false, false, 56_500, 204_500)
	test(.5, 1, 1, 1, 1, 1, false, false, false, 56_500, 102_250)
	test(.5, 1, 1, 1, 1, 1, false, false, true, 56_500, 127_813)
	// Bloom-only probes do not allocate keys, even when selective.
	test(1, .1, 1, 1, 1, .1, false, false, false, 6_550, 69_500)
	test(.5, .1, 1, 1, 1, .1, false, false, false, 6_550, 43_438)
	// Key materialization on the build is charged independently of selectivity.
	test(1, .1, 1, 1, 1, .1, true, false, false, 11_550, 69_500)
	test(1, .1, .5, 1, 1, .05, true, false, false, 11_275, 62_000)
	// Only Bloom survivors pay the additional main key cost.
	test(1, .1, 1, 1, .5, .05, false, true, false, 6_550, 67_000)
	// Shared predicates cannot cause more key materializations than probes.
	test(1, .1, 1, 1, .1, .1, false, true, false, 6_550, 119_500)
	test(1, .1, 1, 0, 1, 0, false, true, false, 6_550, 0)
	test(0, .1, 1, 1, 1, .1, false, true, true, 0, 0)
	// Build cost is independent of record size and scan order.
	f, _ := WhereCost2(1000, 2_000_000, 1, .1, 1, 1, 1, .1, false, false, false)
	assert.T(t).This(f).Is(6_550)
}

func TestWhere_combinedIndexFrac(t *testing.T) {
	w := ParseQuery("comp where a > 1 and c > 1", testTran{}, nil).(*Where)
	w.optInit()
	test := func(main, bloom *idxSel, expected float64) {
		t.Helper()
		assert.T(t).This(w.combinedIndexFrac(main, bloom)).Is(expected)
		assert.T(t).This(w.combinedIndexFrac(bloom, main)).Is(expected)
	}
	index := func(cols []string, prefixLen int, prefixFrac, filterFrac float64) *idxSel {
		return &idxSel{index: cols, prefixLen: prefixLen, prefixFrac: prefixFrac,
			indexRangeFrac: prefixFrac, indexFilterFrac: filterFrac}
	}
	a := index([]string{"a"}, 1, .1, 1)
	c := index([]string{"c"}, 1, .2, 1)
	ab := index([]string{"a", "b"}, 1, .1, 1)
	ac := index([]string{"a", "c"}, 1, .1, math.Sqrt(.5))
	test(a, c, .1*math.Sqrt(.2)) // disjoint predicates
	test(ab, index([]string{"c", "b"}, 1, .2, 1),
		.1*math.Sqrt(.2)) // a shared column without a predicate
	test(a, ab, .1)                // identical predicates on different indexes
	test(ab, ac, .1*math.Sqrt(.5)) // partially overlapping predicates
	test(ac, index([]string{"c", "a"}, 1, .2, math.Sqrt(.5)),
		.1*math.Sqrt(.5)) // shared predicates in different stages
	assert.T(t).This(w.combinedIndexFrac(nil, a)).Is(.1)
	assert.T(t).This(ac.indexFilterFrac).Is(math.Sqrt(.5))
	assert.T(t).This(a.index).Is([]string{"a"})

	w = ParseQuery("comp where a > 1 and F(c)", testTran{}, nil).(*Where)
	w.optInit()
	test(ac, index([]string{"a", "b", "c"}, 1, .1, math.Sqrt(.5)),
		.1*math.Sqrt(.5)) // overlapping unspanable predicates

	w = ParseQuery("comp where a > 1 and b > 1 and c > 1", testTran{}, nil).(*Where)
	w.optInit()
	ab = index([]string{"a", "b"}, 1, .1, math.Sqrt(.5))
	test(ab, ac, .1*math.Sqrt(.5)*damp(2, .5))
	assert.T(t).This(testing.AllocsPerRun(10, func() {
		w.combinedIndexFrac(ab, ac)
		w.combinedIndexFrac(ac, ab)
	})).Is(0.)
}

func TestWhere_twoIndexesOverlap(t *testing.T) {
	schema := NewAdminParser(`comp (a,b,c) key(a,b) key(a,c)`).Schema()
	setFields(&schema)
	tran := &overlapTran{tableSetTran: tableSetTran{QueryTran: testTran{}, schema: &schema,
		info: &meta.Info{Table: "comp", Nrows: 10_000, Size: 100_000_000}}}
	test := func(where string, index []string, bloom bool) {
		t.Helper()
		w := ParseQuery("comp where "+where, tran, nil).(*Where)
		w.optInit()
		statsCalls := tran.statsCalls
		fixed, variable, ap := w.optimize(ReadMode, OrderReq(index, 1))
		assert.T(t).This(tran.statsCalls).Is(statsCalls)
		approach := ap.(*whereApproach)
		assert.T(t).This(approach.index).Is(index)
		assert.T(t).This(approach.bloomSel != nil).Is(bloom)
		scanCost := w.tbl.costFor(index, NoneReq(1))
		isel := w.getIdxSel(index)
		nrows, _ := w.tbl.Nrows()
		indexFilter, _ := w.splitExpr(isel)
		assert.T(t).This(isel.hasIndexFilter).Is(indexFilter != nil)
		if bloom {
			bs := approach.bloomSel
			f, v := WhereCost2(nrows, float64(scanCost), 1, bs.indexRangeFrac,
				bs.indexFilterFrac, isel.indexRangeFrac, isel.indexFilterFrac,
				w.combinedIndexFrac(isel, bs), bs.hasIndexFilter, isel.hasIndexFilter, isel.hasDataFilter)
			assert.T(t).This(fixed).Is(f)
			assert.T(t).This(variable).Is(v)
		} else {
			assert.T(t).This(fixed).Is(0)
			assert.T(t).This(variable).Is(WhereCost(nrows, float64(scanCost), 1,
				isel.indexRangeFrac, isel.indexFilterFrac, isel.hasIndexFilter, isel.hasDataFilter))
		}
	}
	test("a > 1", []string{"a", "b"}, false)
	test("a > 1", []string{"a", "c"}, false)
	test("a > 1 and F(a)", []string{"a", "b"}, false)
	test("a > 1 and b > 1 and c > 1", []string{"a", "b"}, true)
}

func BenchmarkWhere_optimizeOverlap(b *testing.B) {
	schema := NewAdminParser(`comp (a,b,c,d,e,f,g,h,i)
		key(a,b) key(a,c) key(a,d) key(a,e)
		key(a,f) key(a,g) key(a,h) key(a,i)`).Schema()
	setFields(&schema)
	tran := &overlapTran{tableSetTran: tableSetTran{QueryTran: testTran{}, schema: &schema,
		info: &meta.Info{Table: "comp", Nrows: 10_000, Size: 100_000_000}}}
	w := ParseQuery("comp where a > 1 and b > 1", tran, nil).(*Where)
	w.optInit()
	b.ReportAllocs()
	for b.Loop() {
		w.optimize(ReadMode, NoneReq(1))
	}
}

func TestWhere_indexCoverage(t *testing.T) {
	schema := NewAdminParser(`comp (a,b,c,d) key(a,b,c) key(d)`).Schema()
	setFields(&schema)
	tran := &overlapTran{tableSetTran: tableSetTran{QueryTran: testTran{}, schema: &schema,
		info: &meta.Info{Table: "comp", Nrows: 10_000, Size: 100_000_000}}}
	test := func(where string, expectedFilter bool, expectedCount int) {
		t.Helper()
		w := ParseQuery("comp where "+where, tran, nil).(*Where)
		w.optInit()
		assert.T(t).That(len(w.idxSels) > 0)
		for _, isel := range w.idxSels {
			// must agree with splitExpr
			indexFilter, _ := w.splitExpr(isel)
			assert.T(t).Msg(where, isel.index).
				This(isel.hasIndexFilter).Is(indexFilter != nil)
			if isel.index[0] == "a" {
				assert.T(t).Msg(where, isel.index).
					This(isel.hasIndexFilter).Is(expectedFilter)
				assert.T(t).Msg(where, isel.index).
					This(isel.coveredCount()).Is(expectedCount)
			}
		}
	}
	test("a is 1", false, 1)
	test("a is 1 and b > 5", false, 2)         // b is in the index range
	test("a is 1 and c > 5", false, 2)         // skip scan makes c part of the range
	test("a > 1 and b > 5 and c > 5", true, 3) // c is beyond the range
	test("a is 1 and F(c)", true, 2)           // unspanable, single column in index
	test("a is 1 and d > 5", false, 1)         // d is not in the index
	test("a is 1 and b is c", true, 2)         // multiple columns, all in the index
	test("a is 1 and b is d", false, 1)        // multiple columns, one not in the index
	test("a is 1 and F(a)", true, 2)           // unspanable on a range column
	test("a is 1 and F(d) and c > 5", false, 2)
}

func TestWhere_indexNearTie(t *testing.T) {
	schema := NewAdminParser(`comp (a,b,c,d,e) key(a,b,c,d,e) key(a,c,b,d)`).Schema()
	setFields(&schema)
	tran := &overlapTran{tableSetTran: tableSetTran{QueryTran: testTran{}, schema: &schema,
		info: &meta.Info{Table: "comp", Nrows: 10_000, Size: 100_000_000}}}
	test := func(where string, preferredCost, winner int) {
		t.Helper()
		w := ParseQuery("comp where "+where, tran, nil).(*Where)
		w.optInit()
		nrows, _ := w.tbl.Nrows()
		costs := []Cost{preferredCost, 10000}
		for i, isel := range w.idxSels {
			scan := w.tbl.costFor(isel.index, NoneReq(1))
			full := WhereCost(nrows, float64(scan), 1, 1, isel.indexFilterFrac,
				isel.hasIndexFilter, isel.hasDataFilter)
			isel.indexRangeFrac = float64(costs[i]) / float64(full)
		}
		f, v, ap := w.optWhereIdx(CursorMode, NoneReq(1))
		a := assert.T(t).Msg(where)
		a.This(ap.(*whereApproach).idxSel).Is(w.idxSels[winner])
		a.This(f).Is(0)
		a.This(v).Is(costs[winner])
		a.This(ap.(*whereApproach).cost).Is(f + v)
	}
	test("a is 1 and F(e)", 10500, 0)                       // more covered predicates
	test("a is 1 and b is 5 and c > 5", 10500, 0)           // no skip scan
	test("a is 1 and b is 5 and c > 5 and d > 5", 10500, 0) // longer prefix
	test("a is 1 and b is 5 and c > 5", 11100, 1)           // outside the band
	test("a is 1", 10500, 1)                                // same preference, lower cost
}

func TestWhere_bloomNearTie(t *testing.T) {
	schema := NewAdminParser(`comp (a,b,c) key(a,b) key(a,c)`).Schema()
	setFields(&schema)
	tran := &overlapTran{tableSetTran: tableSetTran{QueryTran: testTran{}, schema: &schema,
		info: &meta.Info{Table: "comp", Nrows: 10_000, Size: 100_000_000}}}
	// Bloom plans must be strictly cheaper than the plain plan to win,
	// whether or not they cover additional predicates.
	// bloomFrac is the Bloom's indexRangeFrac, mainFrac is the main index's.
	test := func(where string, mainFrac, bloomFrac float64, wantBloom, atMostNearTie bool) {
		t.Helper()
		w := ParseQuery("comp where "+where, tran, nil).(*Where)
		w.optInit()
		main, bloom := w.idxSels[0], w.idxSels[1]
		main.indexRangeFrac, bloom.indexRangeFrac = mainFrac, bloomFrac
		nrows, _ := w.tbl.Nrows()
		scan := float64(w.tbl.costFor(main.index, NoneReq(1)))
		plain := WhereCost(nrows, scan, 1, main.indexRangeFrac, main.indexFilterFrac,
			main.hasIndexFilter, main.hasDataFilter)
		bf, bv := WhereCost2(nrows, scan, 1, bloom.indexRangeFrac, bloom.indexFilterFrac,
			main.indexRangeFrac, main.indexFilterFrac, w.combinedIndexFrac(main, bloom),
			bloom.hasIndexFilter, main.hasIndexFilter, main.hasDataFilter)
		a := assert.T(t).Msg(where)
		a.This(bf+bv < plain).Is(wantBloom)
		a.This(bf+bv <= plain+plain*bestNearTie/100).Is(atMostNearTie)
		f, v, ap := w.optWhereIdx(ReadMode, OrderReq(main.index, 1))
		approach := ap.(*whereApproach)
		a.This(approach.idxSel).Is(main)
		a.This(approach.bloomSel != nil).Is(wantBloom)
		a.This(approach.cost).Is(f + v)
		if wantBloom {
			a.This(f).Is(bf)
			a.This(v).Is(bv)
		} else {
			a.This(f).Is(0)
			a.This(v).Is(plain)
		}
	}
	test("a > 1", .3, .299, false, true)           // Bloom only repeats the main predicate.
	test("a > 1 and c > 5", .3, .299, false, true) // near-tie, Bloom covers more but loses
	test("a > 1 and c > 5", .3, .01, true, true)   // Bloom is much cheaper, wins on cost
}

type overlapTran struct {
	tableSetTran
	statsCalls     int
	rangeFracCalls int
}

func (tr *overlapTran) Stats() stats.Stats {
	tr.statsCalls++
	return tr.tableSetTran.Stats()
}

func (tr *overlapTran) RangeFrac(string, int, string, string) float64 {
	tr.rangeFracCalls++
	return .3
}

func TestWhere_twoIndexes(t *testing.T) {
	db := heapDb()
	defer db.Close()
	db.adm("create table (id,a,b,c) key(id) index(a) index(b)")
	for i := range 100 {
		db.act(fmt.Sprintf("insert {id: %d, a: %d, b: %d, c: %d} into table",
			i, i%10, 99-i, i%2))
	}
	tran := db.NewReadTran(AllPerms)
	defer tran.Complete()
	th := &Thread{}
	test := func(where string, req Require, bloom bool, expected []int) *Where {
		t.Helper()
		w := ParseQuery("table where "+where, tran, nil).(*Where)
		_, _, ap := w.optimize(ReadMode, req)
		w.setApproach(req, ap, tran)
		assert.T(t).This(w.bloomSel != nil).Is(bloom)
		assert.T(t).That(w.singleton || req.SatisfiedByWithFixed(w.srcIndex, w.fixed))
		get := func(dir Dir) []int {
			w.Rewind()
			var ids []int
			for row := w.Get(th, dir); !row.Eof(); row = w.Get(th, dir) {
				ids = append(ids, ToInt(row.GetVal(w.Header(), "id", th, nil)))
			}
			return ids
		}
		assert.T(t).This(get(Next)).Is(expected)
		reverse := slices.Clone(expected)
		slices.Reverse(reverse)
		assert.T(t).This(get(Prev)).Is(reverse)
		w.Rewind()
		return w
	}
	expected := []int{91, 81, 71, 61, 51, 41, 31, 21, 11, 1}
	w := test("a = 1", OrderReq([]string{"b"}, 1), true, expected)
	assert.T(t).That(int(w.tbl.ngets) >= 2*len(expected) && w.tbl.ngets < 200)
	assert.T(t).That(w.dataFilter != nil)
	points := ParseQuery("table where id in (1,11,12)", tran, nil).(*Where)
	SetupReq(nil, points, ReadMode, tran, OrderReq([]string{"id"}, 1))
	points.bloom = w.bloom
	assert.T(t).This(queryAll2(points)).Is("a=1 b=98 c=1 id=1 | a=1 b=88 c=1 id=11")
	// Admit every offset to ensure the final filter rejects false positives.
	for _, row := range ParseQuery("table", tran, nil).Simple(th) {
		w.bloom.Add(db19.RecToOff(tran.GetStore(), row.Get(0)))
	}
	var ids []int
	for row := w.Get(th, Next); !row.Eof(); row = w.Get(th, Next) {
		ids = append(ids, ToInt(row.GetVal(w.Header(), "id", th, nil)))
	}
	assert.T(t).This(ids).Is(expected)
	bloom := w.bloom
	w.Rewind()
	w.SetTran(tran)
	assert.T(t).This(w.bloom).Is(bloom)
	assert.T(t).That(!w.Get(th, Next).Eof())
	w.Select(Sels{{"b", Pack(IntVal(18))}})
	assert.T(t).This(row2str(w.Header(), w.Get(th, Next))).Is("a=1 b=18 c=1 id=81")
	assert.T(t).That(w.Get(th, Next).Eof())
	w.Select(Sels{{"b", Pack(IntVal(17))}})
	assert.T(t).That(w.Get(th, Next).Eof())
	w.Select(nil)
	assert.T(t).This(queryAll2(w)).Is(queryAll2(test("a = 1", GroupReq([]string{"b"}, 1, 5), false, expected)))

	test("a = 1 and b >= 50 and c = 1", OrderReq([]string{"b"}, 1), true,
		[]int{41, 31, 21, 11, 1})
	test("a in (1,3)", OrderReq([]string{"b"}, 1), true,
		[]int{93, 91, 83, 81, 73, 71, 63, 61, 53, 51, 43, 41, 33, 31, 23, 21, 13, 11, 3, 1})
	test("a = 1 and c = 0", OrderReq([]string{"b"}, 1), true, nil)
	test("id in (1,11,12) and id % 10 = 1", OrderReq([]string{"b"}, 1), true,
		[]int{11, 1})
	test("a = 1", NoneReq(1), false, []int{1, 11, 21, 31, 41, 51, 61, 71, 81, 91})
	test("id = 1", OrderReq([]string{"b"}, 1), false, []int{1})
	for _, mode := range []Mode{ReadMode, UpdateMode, CursorMode} {
		w := ParseQuery("table where a < 9", tran, nil).(*Where)
		_, _, ap := w.optimize(mode, OrderReq([]string{"b"}, .01))
		assert.T(t).This(ap.(*whereApproach).bloomSel).Is(nil)
		_, _, ap = w.optimize(mode, UniqueReq([]string{"id"}, 1))
		assert.T(t).This(ap.(*whereApproach).bloomSel).Is(nil)
		w = ParseQuery("table where a = 1", tran, nil).(*Where)
		_, _, ap = w.optimize(mode, OrderReq([]string{"b"}, 1))
		assert.T(t).This(ap.(*whereApproach).bloomSel != nil).Is(mode != CursorMode)
		_, _, ap = w.optimize(mode, GroupReq([]string{"b"}, 1, 5))
		assert.T(t).This(ap.(*whereApproach).bloomSel).Is(nil)
	}

	db.act("insert {id: 101, a: 1, b: 0, c: 1} into table")
	tran2 := db.NewReadTran(AllPerms)
	defer tran2.Complete()
	assert.T(t).That(w.bloom != nil)
	w.SetTran(tran2)
	assert.T(t).This(w.bloom).Is(nil)
	// ReadMode queries cannot be iterated with a different transaction
	// (see ReadTran.IndexIter) so use a new query to read the new data
	tran = tran2 // used by test
	test("a = 1", OrderReq([]string{"b"}, 1), true,
		append([]int{101}, expected...))
}

func TestWhere_CalcFracs(t *testing.T) {
	pc := func(cols ...string) map[string][]span {
		m := make(map[string][]span, len(cols))
		for _, c := range cols {
			m[c] = []span{valSpan(c)}
		}
		return m
	}
	cfs := func(args ...any) []colFrac {
		result := make([]colFrac, 0, len(args)/2)
		for i := 0; i < len(args); i += 2 {
			result = append(result, colFrac{col: args[i].(string), frac: args[i+1].(float64)})
		}
		return result
	}
	d := func(i int, args ...float64) float64 {
		frac := 1.0
		for _, a := range args {
			frac *= damp(i, a)
			i++
		}
		return frac
	}
	test := func(isel *idxSel, cfs []colFrac, pc map[string][]span, irf, iff, of float64) {
		t.Helper()
		overall := isel.calcFracs(cfs, pc, nil, 0)
		// fmt.Println(isel)
		assert.T(t).Msg("indexRangeFrac").This(isel.indexRangeFrac).Is(irf)
		assert.T(t).Msg("indexFilterFrac").This(isel.indexFilterFrac).Is(iff)
		assert.T(t).Msg("overall").This(overall).Is(of)
	}
	var isel *idxSel

	// nothing constrained
	isel = &idxSel{index: []string{"a", "b"}}
	test(isel, cfs(), pc(), 1, 1, 1)

	// prefix only
	isel = &idxSel{index: []string{"a", "b"}, prefixLen: 1, prefixFrac: .1}
	test(isel, cfs(), pc(), .1, 1, .1)

	// prefix only, overlapping
	isel = &idxSel{index: []string{"a", "b"}, prefixLen: 2, prefixFrac: .1}
	test(isel, cfs("a", .1, "b", .2), pc("a", "b"), .1, 1, .1)

	// prefix + filter
	isel = &idxSel{index: []string{"a", "b", "c"}, prefixLen: 2, prefixFrac: .01}
	test(isel, cfs("a", .1, "b", .2, "c", .4), pc("a", "b", "c"),
		.01, d(1, .4), d(0, .01, .4))

	// prefix + skip + filter
	isel = &idxSel{index: []string{"a", "b", "c", "d"},
		prefixLen: 1, prefixFrac: .1, skipStart: 2, skipLen: 1}
	test(isel, cfs("a", .1, "b", .2, "c", .3, "d", .4), pc("a", "b", "c", "d"),
		d(0, .1, .3), d(2, .2, .4), d(0, .1, .2, .3, .4))

	// prefix + filter (no stats for filter col)
	isel = &idxSel{index: []string{"a", "b"}, prefixLen: 1, prefixFrac: .1}
	test(isel, cfs("a", .1), pc("a", "b"),
		.1, d(1, unknownFrac), d(0, .1, unknownFrac))

	// no prefix, filter only
	isel = &idxSel{index: []string{"a", "b"}}
	test(isel, cfs("a", .1, "b", .2), pc("a", "b"),
		1, d(0, .1, .2), d(0, .1, .2))

	// prefix + filter, prefix frac is the range
	isel = &idxSel{index: []string{"a", "b", "c"}, prefixLen: 1, prefixFrac: .3}
	test(isel, cfs("a", .3, "b", .1, "c", .2), pc("a", "b", "c"),
		.3, d(1, .1, .2), d(0, .1, .2, .3))

	// no prefix. index filter with no estimable column (e.g. F(x)) fallback
	isel = &idxSel{index: []string{"a", "b"}}
	test(isel, cfs(), pc("x"), 1, 1, unknownFrac)

	// prefix + index filter with no estimable column (e.g. F(x)) → fallback
	isel = &idxSel{index: []string{"a", "b"}, prefixLen: 1, prefixFrac: .1}
	test(isel, cfs("a", .1), pc("a", "x"), .1, 1, d(0, .1, unknownFrac))
}

func TestWhere_AllSingleValuePrefix(t *testing.T) {
	defer ixkey.SetNewFormat(ixkey.NewFormat())
	for _, newFormat := range []bool{false, true} {
		ixkey.SetNewFormat(newFormat, newFormat)
		testWhere_AllSingleValuePrefix(t)
	}
}

func testWhere_AllSingleValuePrefix(t *testing.T) {
	assert := assert.T(t).This
	sep := ixkey.Sep()

	// helper to create colSpans map with single value spans
	makeColSpans := func(pairs ...string) map[string][]span {
		m := make(map[string][]span)
		for i := 0; i < len(pairs); i += 2 {
			m[pairs[i]] = []span{valSpan(pairs[i+1])}
		}
		return m
	}

	// basic case: two columns with values
	index := []string{"a", "b"}
	colSpans := makeColSpans("a", "x", "b", "y")
	prefixLen, org, ok := allSingleValuePrefix(index, true, colSpans)
	assert(ok).Is(true)
	assert(prefixLen).Is(2)
	assert(org).Is("x" + sep + "y")

	// trailing empty field: (a="x", b="") — org is trimmed to "x"
	colSpans = makeColSpans("a", "x", "b", "")
	prefixLen, org, ok = allSingleValuePrefix(index, true, colSpans)
	assert(ok).Is(true)
	assert(prefixLen).Is(2)
	assert(org).Is("x") // trailing separator trimmed by Encoder.String()

	// multiple trailing empty fields
	index = []string{"a", "b", "c"}
	colSpans = makeColSpans("a", "x", "b", "", "c", "")
	prefixLen, org, ok = allSingleValuePrefix(index, true, colSpans)
	assert(ok).Is(true)
	assert(prefixLen).Is(3)
	assert(org).Is("x") // both trailing separators trimmed

	// middle empty field (not trailing)
	index = []string{"a", "b", "c"}
	colSpans = makeColSpans("a", "x", "b", "", "c", "z")
	prefixLen, org, ok = allSingleValuePrefix(index, true, colSpans)
	assert(ok).Is(true)
	assert(prefixLen).Is(3)
	assert(org).Is("x" + sep + sep + "z")

	// single column (no encoding)
	index = []string{"a"}
	colSpans = makeColSpans("a", "x")
	prefixLen, org, ok = allSingleValuePrefix(index, false, colSpans)
	assert(ok).Is(true)
	assert(prefixLen).Is(1)
	assert(org).Is("x")

	// partial prefix (b has no span)
	index = []string{"a", "b"}
	colSpans = makeColSpans("a", "x")
	prefixLen, org, ok = allSingleValuePrefix(index, true, colSpans)
	assert(ok).Is(true)
	assert(prefixLen).Is(1)
	assert(org).Is("x")
}

func TestBuildIdxSelTrailingEmpty(t *testing.T) {
	defer ixkey.SetNewFormat(ixkey.NewFormat())
	for _, newFormat := range []bool{false, true} {
		ixkey.SetNewFormat(newFormat, newFormat)
		testBuildIdxSelTrailingEmpty(t)
	}
}

func testBuildIdxSelTrailingEmpty(t *testing.T) {
	assert := assert.T(t).This
	sep := ixkey.Sep()

	// Verify the range end construction matches Table's selEnd approach.
	// For prefix values with trailing empty fields, the end must include
	// the empty field separator so that keys with non-empty values are excluded.

	// Case 1: trailing empty field (a="x", b="")
	// Expected end: x sep sep Max (same as selEnd)
	var enc ixkey.Encoder
	enc.Add("x")
	enc.Add("")
	enc.Add(ixkey.Max)
	end := enc.String()
	assert(end).Is("x" + sep + sep + ixkey.Max)

	// Case 2: no trailing empty (a="x", b="y")
	enc.Add("x")
	enc.Add("y")
	enc.Add(ixkey.Max)
	end = enc.String()
	assert(end).Is("x" + sep + "y" + sep + ixkey.Max)

	// Case 3: multiple trailing empty (a="x", b="", c="")
	enc.Add("x")
	enc.Add("")
	enc.Add("")
	enc.Add(ixkey.Max)
	end = enc.String()
	assert(end).Is("x" + sep + sep + sep + ixkey.Max)

	// Verify that a key with non-empty b is excluded from the trailing-empty range
	// Key for (a="x", b="y"): x sep y
	keyWithNonEmptyB := "x" + sep + "y"
	endTrailingEmpty := "x" + sep + sep + ixkey.Max
	assert(keyWithNonEmptyB > endTrailingEmpty).Is(true)

	// Key for (a="x", b=""): "x" (trimmed)
	keyWithEmptyB := "x"
	assert(keyWithEmptyB >= "x").Is(true)
	assert(keyWithEmptyB < endTrailingEmpty).Is(true)
}

func TestWhere_nonexistent(t *testing.T) {
	db := heapDb()
	defer db.Close()
	db.adm(`create table (num, name, parent, group) 
		key(num) key(name,group) index(parent,name)`)
	for i := range 100 {
		s := strconv.Itoa(i)
		if i%10 == 0 {
			db.act("insert { num: " + s + ", name: 'a" + s + "', " +
				"parent: " + s + ", group: " + s + " } into table")
		} else {
			p := strconv.Itoa(rand.IntN(10) * 10)
			db.act("insert { num: " + s +
				", name: 'a" + s + "', parent: " + p + ", group: -1 } into table")
		}
	}

	test := func(parent string) {
		t.Helper()
		tran := db.NewReadTran(AllPerms)
		q := ParseQuery("table where group >= -1 and parent = "+parent, tran, nil)
		// Regression: a nonexistent prefix point must not collapse wfrac
		// to zero and cause the optimizer to pick a worse index.
		// Both existing and nonexistent parent values should select the
		// (parent,name,num) index since parent is the leading prefix column.
		q, _, _ = SetupReq(nil, q, ReadMode, tran, NoneReq(1))
		assert.T(t).That(strings.Contains(String(q), "table^(parent,name,num)"))
	}
	test("20")   // exists
	test("9999") // nonexistent
}

func TestWhere_singleton_lookup(t *testing.T) {
	db := heapDb()
	defer db.Close()
	db.adm("create table (a,b,c,d) key(a,b)")
	db.act("insert { a: 1, b: 2, c: 3, d: 4 } into table")
	db.act("insert { a: 4, b: 5, c: 6, d: 7 } into table")
	tran := db.NewReadTran(AllPerms)
	// where clause matches full key => singleton
	q := ParseQuery("table where a=1 and b=2", tran, nil)
	key := []string{"a", "b"}
	q, _, _ = SetupReq(nil, q, ReadMode, tran, UniqueReq(key, 1))
	w := q.(*Where)
	assert.T(t).That(w.singleton)
	assert.T(t).This(w.idxSelBase.String()).Is("(a,b) a,b: <1,2> = singleton")
	th := &Thread{}
	sels := Sels{{"a", Pack(SuInt16(1))}, {"b", Pack(SuInt16(2))}}
	row := q.Lookup(th, sels)
	hdr := q.Header()
	assert.This(row2str(hdr, row)).Is("a=1 b=2 c=3 d=4")
}

func TestWhere_indexFilter_point(t *testing.T) {
	db := heapDb()
	defer db.Close()
	db.adm("create table (a,b,c) key(a,b)")
	db.act("insert { a: 1, b: 2, c: 3 } into table")
	tran := db.NewReadTran(AllPerms)
	q := ParseQuery("table where a is 1 and b is 2 and a + b > 100", tran, nil)
	q, _, _ = Setup(&Thread{}, q, ReadMode, tran)
	th := &Thread{}
	// singleton: row is only reachable by a full-key point lookup, but the
	// indexFilter (a + b > 100) must still reject it
	assert.T(t).That(q.Get(th, Next).Eof())
	q.Rewind()
	assert.T(t).That(len(q.Simple(th)) == 0)
	q.Select(Sels{{"a", Pack(SuInt16(1))}, {"b", Pack(SuInt16(2))}})
	assert.T(t).That(q.Get(th, Next).Eof())
}

func TestWhere_Simple_filter(t *testing.T) {
	db := heapDb()
	defer db.Close()
	db.adm("create table (a,b,c) key(a)")
	db.act("insert { a: 1, b: 2, c: 3 } into table")
	db.act("insert { a: 2, b: 3, c: 4 } into table")
	tran := db.NewReadTran(AllPerms)
	q := ParseQuery("table where a is 5", tran, nil)
	q, _, _ = Setup(&Thread{}, q, ReadMode, tran)
	th := &Thread{}
	// Simple reads all source rows without any index restriction, so the
	// where expression must still be applied
	assert.T(t).That(len(q.Simple(th)) == 0)
}

func TestWhere_indexRanges(t *testing.T) {
	db := heapDb()
	defer db.Close()
	db.adm("create table (a,b,c,d,e,f) key(a,b,c,d,e,f)")
	vals := []string{"", "1"}
	for _, a := range vals {
		for _, b := range vals {
			for _, c := range vals {
				for _, d := range vals {
					for _, e := range vals {
						for _, f := range vals {
							db.act(fmt.Sprintf(
								`insert 
								{ a: %q, b: %q, c: %q, d: %q, e: %q, f: %q } 
								into table`, a, b, c, d, e, f))
						}
					}
				}
			}
		}
	}
	for _, a := range vals {
		for _, b := range vals {
			query := fmt.Sprintf("table where a is %q and b is %q", a, b)
			db.queryCompare(t, query)
		}
	}
	for _, d := range vals {
		for _, e := range vals {
			query := fmt.Sprintf("table where d is %q and e is %q", d, e)
			db.queryCompare(t, query)
		}
	}
	for _, a := range vals {
		for _, b := range vals {
			for _, d := range vals {
				for _, e := range vals {
					query := fmt.Sprintf(
						"table where a is %q and b is %q and d is %q and e is %q",
						a, b, d, e)
					db.queryCompare(t, query)
				}
			}
		}
	}
}

func TestWhere_rangeBloom(t *testing.T) {
	db := syncHeapDb()
	defer db.Close()
	db.adm("create t (k, a, b) key(k) index(a) index(b)")
	const rangeN = 20000
	values := make([][2]int, rangeN)
	r := rand.New(rand.NewPCG(1, 2))
	// Merge synchronously so index cost estimates don't vary with the timing
	// of the background merger (which would make the plan choice flaky).
	const batch = 5000 // writeMax is 10000 per transaction
	for start := 0; start < rangeN; start += batch {
		ut := db.NewUpdateTran(AllPerms)
		for k := start; k < start+batch && k < rangeN; k++ {
			values[k] = [2]int{r.IntN(rangeN), r.IntN(rangeN)}
			var rb RecordBuilder
			rb.Add(IntVal(k))
			rb.Add(IntVal(values[k][0]))
			rb.Add(IntVal(values[k][1]))
			ut.Output(nil, "t", rb.Build())
		}
		db.CommitMerge(ut)
	}
	tran := db.NewReadTran(AllPerms)
	defer tran.Complete()
	// Selective ranges save enough record reads to offset bloom construction.
	test := func(thresh int, bloom bool) {
		t.Helper()
		q := fmt.Sprintf("t where a > %d and b > %d", thresh, thresh)
		q2, _, _ := Setup(&Thread{}, ParseQuery(q, tran, nil), ReadMode, tran)
		w := q2.(*Where)
		assert.T(t).Msg(q).This(w.bloomSel != nil).Is(bloom)
		expected := make(map[int]bool)
		for k, v := range values {
			if v[0] > thresh && v[1] > thresh {
				expected[k] = true
			}
		}
		th := &Thread{}
		for row := w.Get(th, Next); !row.Eof(); row = w.Get(th, Next) {
			k := ToInt(row.GetVal(w.Header(), "k", th, nil))
			assert.T(t).That(expected[k])
			delete(expected, k)
		}
		assert.T(t).This(len(expected)).Is(0)
	}
	test(0, false)
	test(5000, false)
	test(10000, false)
	test(15000, true)
	test(19000, true)
	// The more selective Bloom index must win in either index position.
	testBloom := func(a, b int, bloomIndex string) {
		t.Helper()
		q := fmt.Sprintf("t where a > %d and b > %d", a, b)
		q2, _, _ := Setup(&Thread{}, ParseQuery(q, tran, nil), ReadMode, tran)
		w := q2.(*Where)
		if w.bloomSel == nil {
			t.Fatalf("%s: expected Bloom index", q)
		}
		assert.T(t).Msg(q).This(w.bloomSel.index[0]).Is(bloomIndex)
	}
	testBloom(18800, 19000, "b")
	testBloom(19000, 18800, "a")
}

func (hdb *heapdb) queryCompare(t *testing.T, query string) {
	db := hdb.Database
	tran := db.NewReadTran(AllPerms)
	q := ParseQuery(query, tran, nil)
	q, _, _ = Setup(&Thread{}, q, ReadMode, tran)

	th := &Thread{}
	hdr := q.Header()

	simple := q.Simple(th)
	hs := NewQueryHasher(hdr).CheckDups()
	for _, row := range simple {
		hs.Row(row)
	}

	q.Rewind()
	hg := NewQueryHasher(hdr).CheckDups()
	var get []Row
	for row := q.Get(th, Next); !row.Eof(); row = q.Get(th, Next) {
		hg.Row(row)
		get = append(get, row)
	}

	if hg.Result(true) == hs.Result(true) {
		return
	}

	fmt.Println("optimized:", String(q))
	for i, row := range simple {
		fmt.Printf("simple[%d]: ", i)
		for _, fld := range hdr.GetFields() {
			if fld != "-" {
				fmt.Printf("%s=%q ", fld, row.GetRawVal(hdr, fld, nil, nil))
			}
		}
		fmt.Println()
	}
	for i, row := range get {
		fmt.Printf("Get[%d]: ", i)
		for _, fld := range hdr.GetFields() {
			if fld != "-" {
				fmt.Printf("%s=%q ", fld, row.GetRawVal(hdr, fld, nil, nil))
			}
		}
		fmt.Println()
	}
	assert.T(t).This(hg.Result(true)).Is(hs.Result(true))
}

// TestWhere_slowFirstIndex verifies that reading by the first (physical)
// index gets double the slow query threshold
func TestWhere_slowFirstIndex(t *testing.T) {
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	DoAdminTest(db, "create tmp (a, b, c) key(a) index(b)")
	tran := db.NewReadTran(AllPerms)
	defer tran.Complete()
	setup := func(query string) *Where {
		t.Helper()
		q := ParseQuery(query, tran, nil)
		q, _, _ = Setup(&Thread{}, q, ReadMode, tran)
		return q.(*Where)
	}
	test := func(w *Where, nIn, nOut int, expected bool) {
		t.Helper()
		w.nIn, w.nOut = nIn, nOut
		assert.T(t).Msg(nIn, nOut).This(w.slow()).Is(expected)
	}
	first := setup("tmp where a > 1 and c is 2")
	assert.T(t).That(first.FirstIndex())
	test(first, 150, 1, false)
	test(first, 201, 1, true)
	test(first, 300, 2, false)
	test(first, 401, 2, true)

	other := setup("tmp where b is 1 and c is 2")
	assert.T(t).That(!other.FirstIndex())
	test(other, 100, 1, false)
	test(other, 150, 1, true)
	test(other, 200, 2, false)
	test(other, 300, 2, true)
}

// TestWhere_dateBounds tests inclusive bounds on a non-encoded date key,
// both the results and formatting the plan
func TestWhere_dateBounds(t *testing.T) {
	defer SetNewPackFormat(NewPackFormat())
	for _, newPack := range []bool{false, true} {
		SetNewPackFormat(newPack)
		db := heapDb()
		db.adm("create table (d,n) key(d)")
		dates := []string{"#20261218", "#20261218.000000000001",
			"#20261218.123456789", "#20261218.123456789012", "#20261219"}
		for i, d := range dates {
			db.act(fmt.Sprintf("insert { d: %s, n: %d } into table", d, i))
		}
		for i, d := range dates {
			test := func(op, idxSel string, n int) {
				t.Helper()
				tran := db.NewReadTran(AllPerms)
				q := ParseQuery("table where d "+op+" "+d, tran, nil)
				q, _, _ = Setup(&Thread{}, q, CursorMode, tran)
				plan, _, _ := strings.Cut(q.(*Where).idxSelBase.String(), " = ")
				assert.T(t).This(plan).Is(idxSel)
				rows := 0
				th := &Thread{}
				for !q.Get(th, Next).Eof() {
					rows++
				}
				assert.T(t).Msg(newPack, op, d).This(rows).Is(n)
			}
			test("<=", "(d) d: <''.."+d+">", i+1)
			test(">", "(d) d: <"+d+"..max>", len(dates)-i-1)
		}
		db.Close()
	}
}

// TestWhere_sharedConstants checks that queries do not share Constant nodes,
// because CanEvalRaw and Unraw modify them.
func TestWhere_sharedConstants(t *testing.T) {
	db := heapDb()
	defer db.Close()
	db.adm("create table (k,d) key(k)")
	db.adm("create table2 (k,e) key(k)")
	for i := range 10 {
		db.act(fmt.Sprintf("insert { k: %d, d: #20200101 } into table", i))
	}
	setup := func(query string) Query {
		tran := db.NewReadTran(AllPerms)
		q := ParseQuery(query, tran, nil)
		q, _, _ = Setup(&Thread{}, q, ReadMode, tran)
		return q
	}
	count := func(q Query) int {
		th := &Thread{}
		n := 0
		for !q.Get(th, Next).Eof() {
			n++
		}
		return n
	}

	for _, where := range []string{"d < Date.End()", "d > Date.Begin()"} {
		query := "table where " + where
		q := setup(query)
		assert.T(t).This(len(setup(query).Simple(&Thread{}))).Is(10)
		assert.T(t).Msg(where).This(count(q)).Is(10)
	}

	// for go test -race
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 10 {
				count(setup("table where d > Date.Begin() and d < Date.End()"))
				count(setup("(table union table2) where e isnt k"))
			}
		})
	}
	wg.Wait()
}

// TestWhere_optInitDeferred tests that parsing does not run optInit
// on a Where that Transform will combine with another one
func TestWhere_optInitDeferred(t *testing.T) {
	var nwheres int
	var check func(s string, q Query)
	check = func(s string, q Query) {
		if w, ok := q.(*Where); ok {
			nwheres++
			assert.T(t).Msg(s).This(w.optInited).Is(optInitNo)
		}
		if q1, ok := q.(q1i); ok {
			check(s, q1.Source())
		}
		if q2, ok := q.(q2i); ok {
			check(s, q2.Source2())
		}
	}
	test := func(s string, expected int) {
		t.Helper()
		nwheres = 0
		q := ParseQuery(s, testTran{}, nil)
		check(s, q)
		check(s, NewView("myview", q))
		assert.T(t).Msg(s).This(nwheres).Is(2 * expected)
	}
	test("table where a is 1 where b is 2 sort c", 2)
	test("table where a is 1 extend x = b where c is 3 sort x", 2)
	test("table where a is 1 rename b to x where c is 3 sort x", 2)
	for _, op := range []string{"union", "minus", "intersect"} {
		test("((table where a is 1) "+op+
			" (table where b is 2)) where c is 3 sort c", 3)
	}
	test("((table where a is 1) times (hist where date is 2)) where c is 3", 3)
}

// TestKeys_reverse tests that Keys is not affected by swapping sources
func TestKeys_reverse(t *testing.T) {
	req := NoneReq(1)
	test := func(s string, reverse func(q Query) any) {
		t.Helper()
		expected := ParseQuery(s, testTran{}, nil).Keys()
		q := ParseQuery(s, testTran{}, nil)
		q.setApproach(req, reverse(q), testTran{})
		assert.T(t).Msg(s).This(q.Keys()).Is(expected)
	}
	test("table times hist", func(q Query) any {
		q.optimize(ReadMode, req) // tries both directions
		return true
	})
	test("(table rename a to x, b to a, x to b) intersect table", func(q Query) any {
		_, _, ap := q.(*Intersect).optDir(ReadMode, req, true)
		return ap
	})
}
