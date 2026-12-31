// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	"slices"
	"strings"
	"testing"

	"github.com/apmckinlay/gsuneido/compile"
	"github.com/apmckinlay/gsuneido/compile/ast"
	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
)

// defCounted defines a global function and returns a pointer to its call count
func defCounted(name string, fn func(x Value) Value) *int {
	n := new(int)
	Global.TestDef(name, &SuBuiltin1{
		Fn: func(x Value) Value {
			*n++
			return fn(x)
		},
		BuiltinParams: BuiltinParams{ParamSpec: ParamSpec1}})
	return n
}

// foldQuery returns the strategy and the rows
func foldQuery(db heapdb, th *Thread, query string) (string, string) {
	tran := sizeTran{db.NewReadTran(AllPerms)}
	q := ParseQuery(query, tran, nil)
	q, _, _ = Setup(th, q, ReadMode, tran)
	return String(q), queryAll2(q)
}

func foldTestDb() heapdb {
	db := heapDb()
	db.adm("create aa (k, a) key(k)")
	db.adm("create bb (k, b) key(k)")
	for _, s := range []string{"{k: 1, a: 10}", "{k: 2, a: 20}", "{k: 3, a: 30}"} {
		db.act("insert " + s + " into aa")
	}
	for _, s := range []string{"{k: 2, b: 200}", "{k: 3, b: 300}"} {
		db.act("insert " + s + " into bb")
	}
	return db
}

func TestFoldCalls(t *testing.T) {
	db := foldTestDb()
	defer db.Close()
	th := &Thread{}
	var n *int
	test := func(query string, ncalls int, strat, rows string) {
		t.Helper()
		*n = 0
		s, r := foldQuery(db, th, query)
		assert.T(t).Msg(query).This(r).Is(rows)
		assert.T(t).Msg("calls: " + query).This(*n).Is(ncalls)
		assert.T(t).Msg(query).This(s).Is(strat)
	}
	const all = "a=10 k=1 | a=20 k=2 | a=30 k=3"

	n = defCounted("FoldF", func(x Value) Value { return SuBool(x.Equal(One)) })
	test("((aa extend x=1) union (bb extend x=2)) where FoldF(x)", 2,
		`aa^(k) extend x = 1, b = ""`,
		"a=10 k=1 x=1 | a=20 k=2 x=1 | a=30 k=3 x=1")
	test("((aa extend x=1) join (bb extend y=2)) where FoldF(y)", 1,
		"nothing", "")
	test("(aa join bb) where FoldF(2)", 1, "nothing", "")
	*n = 0
	s, r := foldQuery(db, th, "(aa join bb) where FoldF(1)")
	assert.T(t).This(*n).Is(1)
	assert.T(t).That(!strings.Contains(s, "where"))
	assert.T(t).This(r).Is("a=20 b=200 k=2 | a=30 b=300 k=3")
	test("aa where FoldF(1)", 1, "aa^(k)", all)
	test("aa where FoldF(2)", 1, "nothing(aa)", "")
	// stops at first false
	test("aa where FoldF(2) and FoldF(1)", 1, "nothing(aa)", "")
	// already a conflict
	test("aa where k is 1 and k is 2 and FoldF(1)", 0, "nothing(aa)", "")
	// only the branch that is used
	test("aa where FoldF(1) ? k is 1 : FoldF(k)", 1,
		"aa^(k) where*1 k is 1", "a=10 k=1")
	test("aa where true", 0, "aa^(k)", all)
	test("aa where false", 0, "nothing(aa)", "")

	n = defCounted("FoldId", func(x Value) Value { return x })
	test("aa where k is FoldId(2)", 1, "aa^(k) where*1 k is 2", "a=20 k=2")
	test("aa where FoldId(2) is k", 1, "aa^(k) where*1 k is 2", "a=20 k=2")
	test("aa where k in (FoldId(1), FoldId(3))", 2,
		"aa^(k) where k in (1, 3)", "a=10 k=1 | a=30 k=3")
	test("aa where k >= FoldId(2) and k < FoldId(3)", 2,
		"aa^(k) where k >= 2 and k < 3", "a=20 k=2")
	test("aa extend x = FoldId(5)", 1, "aa^(k) extend x = 5",
		"a=10 k=1 x=5 | a=20 k=2 x=5 | a=30 k=3 x=5")
	test("aa extend x = a + FoldId(5)", 1, "aa^(k) extend x = a + 5",
		"a=10 k=1 x=15 | a=20 k=2 x=25 | a=30 k=3 x=35")
	// (divide is displayed as multiply)
	test("aa extend x = a / FoldId(5) project k, x", 1,
		"aa^(k) extend x = a * 5 project-copy k, x",
		"k=1 x=2 | k=2 x=4 | k=3 x=6")
	// not folded
	test("aa where FoldId(k) is 2", 3, "aa^(k) where FoldId(k) is 2", "a=20 k=2")

	alt := False
	n = defCounted("FoldCtr", func(Value) Value {
		alt = SuBool(alt == False)
		if alt == True {
			return One
		}
		return Zero
	})
	test("aa extend x = FoldCtr(0) where x is 1", 1, "aa^(k) extend x = 1",
		"a=10 k=1 x=1 | a=20 k=2 x=1 | a=30 k=3 x=1")

	// constant columns are replaced in later expressions,
	// so the where and the extend use the same value
	next := 0
	n = defCounted("FoldNext", func(Value) Value {
		next++
		return IntVal(next)
	})
	testNext := func(query, strat, rows string) {
		t.Helper()
		next = 0
		test(query, 1, strat, rows)
	}
	const xy = "a=10 k=1 x=1 y=1 | a=20 k=2 x=1 y=1 | a=30 k=3 x=1 y=1"
	testNext("aa extend x = 1, y = FoldNext(x) where y is 1",
		"aa^(k) extend x = 1, y = 1", xy)
	testNext("aa extend x = 1 extend y = FoldNext(x) where y is 1",
		"aa^(k) extend x = 1, y = 1", xy)
	testNext("aa extend x = FoldNext(0), y = x where y is 1",
		"aa^(k) extend x = 1, y = 1", xy)
	// only adjacent after the inner where is moved
	testNext("aa extend x = 1 where k is 1 extend y = FoldNext(x) where y is 1",
		"aa^(k) where*1 k is 1 extend x = 1, y = 1", "a=10 k=1 x=1 y=1")
}

// TestFoldErrors checks that errors happen when the query is created,
// even if no rows would have reached the expression
func TestFoldErrors(t *testing.T) {
	db := foldTestDb()
	defer db.Close()
	test := func(query, expected string) {
		t.Helper()
		tran := sizeTran{db.NewReadTran(AllPerms)}
		q := ParseQuery(query, tran, nil)
		e := assert.Catch(func() { Setup(&Thread{}, q, ReadMode, tran) })
		assert.T(t).Msg(query).That(e != nil)
		assert.T(t).Msg(query).This(ToSuExcept(&Thread{}, e).String()).
			Like(expected)
	}
	bad := defCounted("FoldBad", func(Value) Value { panic("bad") })
	test("aa where a is 5 and FoldBad(1)", `"bad"`)
	assert.T(t).This(*bad).Is(1)
	test("aa where FoldBad(1) is k", `"bad"`)
	test("aa extend x = FoldBad(1)", `"bad"`)
	test("aa extend x = k + FoldBad(1)", `"bad"`)
	test("(aa join bb) where FoldBad(1)", `"bad"`)
	Global.TestDef("FoldThrow", compile.Constant(
		"function (x) { throw 'oops' $ x }"))
	test("aa where a is 5 and FoldThrow(1)", `"oops1"`)

	// not evaluated if it's already false
	*bad = 0
	for _, where := range []string{
		"false and FoldBad(1)", "k is 1 and k is 2 and FoldBad(1)"} {
		strat, _ := foldQuery(db, &Thread{}, "aa where "+where)
		assert.T(t).This(strat).Is("nothing(aa)")
	}
	assert.T(t).This(*bad).Is(0)

	// invalid to combine the result with the rest of the expression
	const math = `"cannot do math on String literal"`
	defCounted("FoldStr", func(Value) Value { return SuStr("str") })
	defCounted("FoldEmpty", func(Value) Value { return EmptyStr })
	test("aa where a is 5 and a + FoldStr(1) is 1", math)
	test("aa where a is 5 and a + FoldEmpty(1) is 1", math)
	test("aa where a is 5 and (FoldStr(1) ? a is 1 : a is 2)",
		`"?: requires boolean"`)
	test("aa extend x = FoldStr(1) where a is 5 and x + a is 3", math)
}

func TestFoldValues(t *testing.T) {
	db := foldTestDb()
	defer db.Close()
	test := func(query, rows string) {
		t.Helper()
		_, r := foldQuery(db, &Thread{}, query)
		assert.T(t).Msg(query).This(r).Is(rows)
	}
	// methods aren't members, and instances are not folded
	Global.TestDef("FoldClass", compile.Constant(
		"class { New(.x) { } Get() { return .x } Add(y) { return .x + y } }"))
	test("aa where k is FoldClass(2).Get()", "a=20 k=2")
	test("aa where FoldClass(1).Add(k) is 3", "a=20 k=2")

	// objects and records are read-only, like literals
	nested := SuObjectOf(Zero)
	orig := SuObjectOf(Zero, nested)
	obCalls := defCounted("FoldOb", func(x Value) Value {
		orig.Set(Zero, x)
		return orig
	})
	defCounted("FoldRec", func(x Value) Value {
		r := NewSuRecord()
		r.Set(SuStr("f"), x)
		return r
	})
	test("aa where FoldOb(5)[0] is 5 and FoldOb(2)[k - k] is k", "a=20 k=2")
	assert.T(t).This(*obCalls).Is(2)
	test("aa where FoldRec(2)['f' $ (k > 9 ? k : '')] is k", "a=20 k=2")
	Global.TestDef("FoldSet", compile.Constant(
		"function (ob, m, x) { ob[m] = x; return 7 }"))
	Global.TestDef("FoldSetNested", compile.Constant(
		"function (ob, x) { ob[1][0] = x; return 7 }"))
	readonly := func(query string) {
		t.Helper()
		assert.T(t).Msg(query).
			This(func() { foldQuery(db, &Thread{}, query) }).
			Panics("can't modify readonly objects")
	}
	readonly("aa where FoldSet(FoldOb(7), 0, k) is 7")
	readonly("aa where FoldSetNested(FoldOb(7), k) is 7")
	readonly("aa where FoldSet(FoldRec(7), 'f', k) is 7")
	readonly("aa extend o = FoldOb(7) where FoldSet(o, 0, k) is 7")
	// the function's own object is not affected
	assert.T(t).That(!orig.IsReadOnly())
	assert.T(t).That(!nested.IsReadOnly())

	// default values are lost by packing, the same as when stored
	defCounted("FoldDef", func(Value) Value {
		ob := &SuObject{}
		ob.SetDefault(SuStr("def"))
		return ob
	})
	test("aa where FoldDef(1)[5] is 'def' and k is 1", "a=10 k=1")
	assert.T(t).This(func() {
		foldQuery(db, &Thread{}, "aa where FoldDef(1)[k] is 'def'")
	}).Panics("member not found")

	// self-referencing objects can't be packed
	defCounted("FoldCycle", func(Value) Value {
		ob := SuObjectOf(Zero)
		ob.Add(ob)
		return ob
	})
	test("aa where FoldCycle(1)[k - k] is 0 and k is 1", "a=10 k=1")

	// strings
	Global.TestDef("FoldAbc", compile.Constant("function (x) { return 'abc' $ x }"))
	test("aa where FoldAbc(1)[k ..] is 'c1'", "a=20 k=2")
	test("aa where FoldAbc(1)[k] is 'c'", "a=20 k=2")

	// a capitalized column takes priority over a global
	n := defCounted("FoldF2", func(x Value) Value { return x })
	Global.TestDef("Kk", SuInt16(99))
	test("aa rename k to Kk where FoldF2(Kk) is 2", "Kk=2 a=20")
	assert.T(t).This(*n).Is(3)
	// but otherwise can be used in a folded expression
	*n = 0
	test("aa extend x = FoldF2(Kk) where k is 1", "a=10 k=1 x=99")
	assert.T(t).This(*n).Is(1)
}

func TestSharedConst(t *testing.T) {
	same := func(val Value) {
		t.Helper()
		assert.T(t).That(sharedConst(val).Val == val)
	}
	same(True)
	same(IntVal(123))
	same(SuStr("str"))
	same(NewSuConcat().Add("concat"))
	same(BuiltinSuExcept("except"))
	same(Now())

	copied := func(val Value) {
		t.Helper()
		c := sharedConst(val).Val
		assert.T(t).This(c).Is(val)
		assert.T(t).That(c != val)
		ob, _ := c.ToContainer()
		assert.T(t).That(ob.IsReadOnly())
	}
	copied(SuObjectOf(Zero, SuObjectOf(One)))
	copied(NewSuRecord())

	not := func(val Value) {
		t.Helper()
		assert.T(t).That(sharedConst(val) == nil)
	}
	fn := compile.Constant("function () { }")
	class := compile.Constant("class { }")
	instance := NewInstance(&Thread{}, class.(*SuClass))
	for _, val := range []Value{fn, class, instance} {
		not(val)
		not(SuObjectOf(val))
	}
}

func TestFoldNilThread(t *testing.T) {
	db := foldTestDb()
	defer db.Close()
	defCounted("FoldF3", func(x Value) Value { return True })
	for _, query := range []string{
		"aa where FoldF3(1)", "aa extend x = FoldF3(1)"} {
		assert.T(t).Msg(query).
			This(func() { foldQuery(db, nil, query) }).
			Panics("query folding requires thread")
	}
	// only required if there is something to evaluate
	_, rows := foldQuery(db, nil, "aa extend x = 5 where FoldF3(k) and k is 2")
	assert.T(t).This(rows).Is("a=20 k=2 x=5")
}

func TestFoldAction(t *testing.T) {
	db := foldTestDb()
	defer db.Close()
	n := defCounted("FoldF4", func(x Value) Value { return x })
	act := func(action string) int {
		ut := db.NewUpdateTran(AllPerms)
		defer ut.Commit()
		*n = 0
		return DoAction(&Thread{}, ut, action)
	}
	assert.T(t).This(act("update aa where k >= FoldF4(2) set a = 0")).Is(2)
	assert.T(t).This(*n).Is(1)
	assert.T(t).This(act("delete aa where FoldF4(false)")).Is(0)
	assert.T(t).This(*n).Is(1)
	assert.T(t).This(act("delete aa where k is FoldF4(2)")).Is(1)
	assert.T(t).This(*n).Is(1)
	assert.T(t).This(queryAll(db.Database, "aa")).Is("a=10 k=1 | a=0 k=3")
}

// TestFoldSameRows checks that evaluating in advance
// gives the same rows as evaluating for each row.
// Simple is used as the reference because it does not Transform.
func TestFoldSameRows(t *testing.T) {
	db := foldTestDb()
	defer db.Close()
	defCounted("FoldId", func(x Value) Value { return x })
	folded := func(query string) string {
		_, r := foldQuery(db, &Thread{}, query)
		list := strings.Split(r, " | ")
		slices.Sort(list)
		return strings.Join(list, " | ")
	}
	simple := func(query string) string {
		q := ParseQuery(query, db.NewReadTran(AllPerms), nil)
		var list []string
		for _, row := range q.Simple(&Thread{}) {
			list = append(list, row2str(q.Header(), row))
		}
		slices.Sort(list)
		return strings.Join(list, " | ")
	}
	for _, src := range []string{
		"aa",
		"aa extend x = FoldId(2)",
		"aa extend x = FoldId(2), y = x + k",
		"aa extend r, x = FoldId(2)",
		"aa rename a to x",
		"aa project k",
		"aa join bb",
		"aa leftjoin bb",
		"aa leftjoin (bb extend x = FoldId(2))",
		"aa leftjoin (bb extend c = 1, x = not (b is 200))",
		"aa leftjoin ((bb extend c = 1, x = -b) union (bb extend c = 2, x = b))",
		"aa semijoin bb",
		"aa union bb",
		"(aa extend x = FoldId(1)) union (bb extend x = FoldId(2))",
		"(aa project k) minus (bb project k)",
		"(aa project k) intersect (bb project k)",
		"aa times (bb rename k to k2)",
		"aa summarize k, x = total a",
		"(aa where FoldId(true)) union (bb where FoldId(false))",
	} {
		for _, where := range []string{
			"FoldId(true)",
			"FoldId(false)",
			"k is FoldId(2)",
			"k > FoldId(1) and FoldId(true)",
			"k is 3 or FoldId(false)",
			"k is 3 or FoldId(true)",
			"not FoldId(false)",
			"k in (1, FoldId(3))",
			"(FoldId(false) ? k : k + 1) is 3",
			"FoldId('abc')[k] is 'c'",
			"FoldId('abc')[k .. FoldId(3)] is 'c'",
			"FoldId(5) > 4 and FoldId(5) < 6 and k is 2",
			"k * FoldId(3) / FoldId(2) is 3",
		} {
			query := "(" + src + ") where " + where
			assert.T(t).Msg(query).This(folded(query)).Is(simple(query))
		}
	}
}

// TestFoldUnchanged checks that expressions are not rebuilt
// when there is nothing to replace or evaluate.
// Join etc. repeat Transform until nothing changes,
// so rebuilding every time would be infinite recursion.
func TestFoldUnchanged(t *testing.T) {
	db := foldTestDb()
	defer db.Close()
	defNotFolded()
	exprs := []string{
		"a", "5", "Zero?",
		"not a", "-a", "+a", "~a", "(a)", "(a + 1)", "not (a is 1 or k is 2)",
		"a is 1", "a =~ 'x'", "a % 2", "a << 1",
		"a ? k : 1", "a + k + 1", "a - k", "a * k", "a / k", "1 / a",
		"a $ 'x' $ k", "a | k", "a & k", "a ^ k",
		"a is 1 and k is 2", "a is 1 or k is 2", "a > 1 and a < 5",
		"a in (1, 2)", "a in (k, 2)",
		"a[1]", "a.x", "a[k ..]", "a[1 .. k]", "a[k :: 1]",
		"NotFolded(a)", "NotFolded()", "NotFolded(x: -a)", "a.Foo(-k)",
	}
	th := &Thread{}
	cols := []string{"k", "a"}
	for _, s := range exprs {
		tran := sizeTran{db.NewReadTran(AllPerms)}
		e := ParseQuery("aa extend x = "+s, tran, nil).(*Extend).exprs[0]
		assert.T(t).Msg("replace: " + s).
			That(replaceExpr(e, []string{"zz"}, []ast.Expr{e}, false) == e)
		assert.T(t).Msg("fold: " + s).That(foldExpr(th, e, cols) == e)
	}
}
