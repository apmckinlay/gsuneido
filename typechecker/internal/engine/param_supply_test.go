// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package engine

import (
	"testing"

	"github.com/apmckinlay/gsuneido/util/assert"
)

// suppliedParam runs the pipeline over src and returns what the named param
// of method ended up as, "unknown" when nothing typed it
func suppliedParam(src, method, param string) string {
	cls, env := runPasses(src, "T")
	return paramTypeOf(cls, env, method, param)
}

func paramTypeOf(cls *ClassObject, env TypeEnv, method, param string) string {
	fn := cls.Methods[method]
	for i := range fn.Params {
		if fn.Params[i].Name.ParamName() == param {
			if t, ok := env.Params[&fn.Params[i]]; ok {
				return t.String()
			}
			return "unknown"
		}
	}
	panic("no param " + param + " on " + method)
}

func TestParamSupply_SingleSite(t *testing.T) {
	got := suppliedParam(`class {
		Run() { .send("abc", 5) }
		send(to, n) { return to $ n }
		}`, "send", "to")
	assert.T(t).This(got).Is("string")
}

func TestParamSupply_TypesTheBody(t *testing.T) {
	_, env := runPasses(`class {
		Run() { return .double(5) }
		double(n) { return n }
		}`, "T")
	assert.T(t).This(env.LookupReturn("double").String()).Is("number")
	assert.T(t).This(env.LookupReturn("Run").String()).Is("number")
}

func TestParamSupply_SitesUnion(t *testing.T) {
	got := suppliedParam(`class {
		A() { .put(5) }
		B() { .put("s") }
		put(v) { return v }
		}`, "put", "v")
	assert.T(t).This(got).Is("number|string")
}

func TestParamSupply_Chain(t *testing.T) {
	src := `class {
		Run() { .outer("abc") }
		outer(a) { .inner(a) }
		inner(b) { return b }
		}`
	assert.T(t).This(suppliedParam(src, "outer", "a")).Is("string")
	assert.T(t).This(suppliedParam(src, "inner", "b")).Is("string")
}

func TestParamSupply_Recursion(t *testing.T) {
	// the recursive call hands n straight back, so it adds nothing
	got := suppliedParam(`class {
		Run() { .count(5) }
		count(n) { if n > 0 { .count(n) } }
		}`, "count", "n")
	assert.T(t).This(got).Is("number")
}

func TestParamSupply_RecursionAfterReassign(t *testing.T) {
	// n is reassigned, so the recursive argument is a new value
	got := suppliedParam(`class {
		Run() { .count(5) }
		count(n) { n = "s"; .count(n) }
		}`, "count", "n")
	assert.T(t).This(got).Is("number|string")
}

func TestParamSupply_DefaultJoinsWhereOmitted(t *testing.T) {
	src := `class {
		A() { .get() }
		B() { .get("s") }
		get(x = false) { return x }
		}`
	assert.T(t).This(suppliedParam(src, "get", "x")).Is("false|string")
}

func TestParamSupply_DefaultNeverUsed(t *testing.T) {
	// every caller passes a value, so the default cannot arrive
	got := suppliedParam(`class {
		A() { .get("s") }
		get(x = false) { return x }
		}`, "get", "x")
	assert.T(t).This(got).Is("string")
}

func TestParamSupply_NamedArgument(t *testing.T) {
	src := `class {
		Run() { .put(1, label: "s") }
		put(n, label = "") { return label }
		}`
	assert.T(t).This(suppliedParam(src, "put", "n")).Is("number")
	assert.T(t).This(suppliedParam(src, "put", "label")).Is("string")
}

func TestParamSupply_ExtraNamedArgumentIgnored(t *testing.T) {
	// `other:` matches no param; it must not land on v
	got := suppliedParam(`class {
		Run() { .put(1, other: "s") }
		put(v) { return v }
		}`, "put", "v")
	assert.T(t).This(got).Is("number")
}

func TestParamSupply_AtArgsSiteIsOpaque(t *testing.T) {
	got := suppliedParam(`class {
		A(@args) { .put(@args) }
		B() { .put(5) }
		put(v) { return v }
		}`, "put", "v")
	assert.T(t).This(got).Is("?|number")
}

func TestParamSupply_UnknownArgumentIsDirty(t *testing.T) {
	got := suppliedParam(`class {
		A(x) { .put(x) }
		B() { .put(5) }
		put(v) { return v }
		}`, "put", "v")
	assert.T(t).This(got).Is("?|number")
}

func TestParamSupply_OnlyUnknownArguments(t *testing.T) {
	got := suppliedParam(`class {
		A(x) { .put(x) }
		put(v) { return v }
		}`, "put", "v")
	assert.T(t).This(got).Is("unknown")
}

func TestParamSupply_NoCallSite(t *testing.T) {
	got := suppliedParam(`class {
		A() { return 1 }
		put(v) { return v }
		}`, "put", "v")
	assert.T(t).This(got).Is("unknown")
}

func TestParamSupply_MethodEscapesAsValue(t *testing.T) {
	// .put is handed out as a callback, so other callers exist
	got := suppliedParam(`class {
		A(ob) { ob.Each(.put) }
		B() { .put(5) }
		put(v) { return v }
		}`, "put", "v")
	assert.T(t).This(got).Is("unknown")
}

func TestParamSupply_SameNameOnAnotherReceiverIsNotAnEscape(t *testing.T) {
	// rec.put is a field of something else, not this class's method
	got := suppliedParam(`class {
		A(rec) { return rec.put }
		B() { .put(5) }
		put(v) { return v }
		}`, "put", "v")
	assert.T(t).This(got).Is("number")
}

func TestParamSupply_MangledNameOnAnotherReceiverEscapes(t *testing.T) {
	// other.T_put(...) calls the private method on another instance
	got := suppliedParam(`class {
		A(other) { other.T_put("s") }
		B() { .put(5) }
		put(v) { return v }
		}`, "put", "v")
	assert.T(t).This(got).Is("unknown")
}

func TestParamSupply_DynamicSelfAccessSwitchesClassOff(t *testing.T) {
	got := suppliedParam(`class {
		A(name) { this[name](1) }
		B() { .put(5) }
		put(v) { return v }
		}`, "put", "v")
	assert.T(t).This(got).Is("unknown")
}

func TestParamSupply_DynamicMemberStoreIsNotAnEscape(t *testing.T) {
	got := suppliedParam(`class {
		A(name) { this[name] = 1 }
		B() { .put(5) }
		put(v) { return v }
		}`, "put", "v")
	assert.T(t).This(got).Is("number")
}

func TestParamSupply_BlockParamShadowsLocal(t *testing.T) {
	// the block's x is not the outer number
	got := suppliedParam(`class {
		A(ob) {
			x = 5
			ob.Each({|x| .put(x) })
			return x
			}
		put(v) { return v }
		}`, "put", "v")
	assert.T(t).This(got).Is("unknown")
}

func TestParamSupply_PublicMethodUntouched(t *testing.T) {
	got := suppliedParam(`class {
		A() { .Put(5) }
		Put(v) { return v }
		}`, "Put", "v")
	assert.T(t).This(got).Is("unknown")
}

func TestParamSupply_AnnotationWins(t *testing.T) {
	got := suppliedParam(`class {
		A() { .put(5) }
		put(v: string) { return v }
		}`, "put", "v")
	assert.T(t).This(got).Is("string")
}

func TestParamSupply_DotParamUntouched(t *testing.T) {
	got := suppliedParam(`class {
		A() { .set(5) }
		set(.v) { }
		}`, "set", "v")
	assert.T(t).This(got).Is("unknown")
}

func TestParamSupply_MemberPicksUpSuppliedType(t *testing.T) {
	// .v must take number from the param, not be marked dirty by it
	_, env := runPasses(`class {
		A() { .keep(5) }
		keep(v) { .v = v }
		}`, "T")
	m, _ := env.LookupMember("v")
	assert.T(t).This(m.String()).Is("number")
}

func TestParamSupply_DerivedPrivateIsItsOwn(t *testing.T) {
	// Base.put and Derived.put are different methods: Base_put, Derived_put
	base := NewClassObject("Base", ParseClass(`class {
		A() { .put(5) }
		put(v) { return v }
		}`))
	derived := NewClassObject("Derived", ParseClass(`Base {
		B() { .put("s") }
		put(v) { return v }
		}`))
	env := NewTypeEnv()
	pctx := NewPassCtx()
	RunPipeline(base, env, pctx, nil)
	RunPipeline(derived, env, pctx, env.SnapshotReturns())
	assert.T(t).This(paramTypeOf(base, env, "put", "v")).Is("number")
	assert.T(t).This(paramTypeOf(derived, env, "put", "v")).Is("string")
}

func TestParamSupply_FunctionRecordUntouched(t *testing.T) {
	cls, env := runPasses(`function (v) { return v }`, "Fn")
	assert.T(t).This(paramTypeOf(cls, env, "Fn", "v")).Is("unknown")
}

func TestParamSupply_PublicDefaultIsNotProof(t *testing.T) {
	// Open's page is false only when its caller omits it
	_, env := runPasses(`class {
		Open(page = false) { return .go(page) }
		go(page) { return page.name }
		}`, "T")
	assert.T(t).This(errorCount(env, "go")).Is(0)
}

func TestParamSupply_PrivateDefaultIsProof(t *testing.T) {
	// open is private and only ever called without the argument
	src := `class {
		Run() { .open() }
		open(page = false) { .go(page) }
		go(page) { return page }
		}`
	assert.T(t).This(suppliedParam(src, "go", "page")).Is("false")
}

func TestParamSupply_DirtyMemberArgument(t *testing.T) {
	// .ctrl holds whatever Find returns, not just its false seed
	src := `class {
		ctrl: false
		Init(x) { .ctrl = x.Find() }
		Run() { .use(.ctrl) }
		use(c) { return c.Hwnd }
		}`
	_, env := runPasses(src, "T")
	assert.T(t).This(suppliedParam(src, "use", "c")).Is("?|false")
	assert.T(t).This(errorCount(env, "use")).Is(0)
}

func TestParamSupply_DirtReachesMemberThroughParam(t *testing.T) {
	// keep's v is ?|number, so .v must end up dirty too
	_, env := runPasses(`class {
		A(x) { .keep(x) }
		B() { .keep(5) }
		keep(v) { .v = v }
		}`, "T")
	m, _ := env.LookupMember("v")
	assert.T(t).This(m.String()).Is("?|number")
}

func TestParamSupply_UnionHeldByOneCallerIsCapped(t *testing.T) {
	// r is false|object in Run only as far as Run's narrowing goes; the
	// finding belongs there, not repeated as an error inside use
	withSigs(t, Reg{Kind: "free", Name: "Query1", Sig: "(query) :object|false"})
	src := `class {
		Run() { r = Query1("t"); return .use(r) }
		use(rec) { return rec.name }
		}`
	_, env := runPasses(src, "T")
	assert.T(t).This(suppliedParam(src, "use", "rec")).Is("false|object")
	assert.T(t).This(errorCount(env, "use")).Is(0)
}

func TestParamSupply_DisagreeingCallersStillError(t *testing.T) {
	// each caller is certain; together they prove put gets a number
	_, env := runPasses(`class {
		A() { .put(5) }
		B() { .put("s") }
		put(v) { .need(v) }
		need(s: string) { return s }
		}`, "T")
	assert.T(t).This(errorCount(env, "put")).Is(1)
}

func TestParamSupply_GuessStaysAGuess(t *testing.T) {
	// n is number only because s.Size() was guessed to be the string
	// method, so a finding on n must not be an error
	withSigs(t, Reg{Receiver: "string", Name: "Size", Sig: "() :number"})
	src := `class {
		Run(s) { .show(s.Size()) }
		Direct() { .show2(5) }
		show(n) { return n $ "x" }
		show2(n) { return n $ "x" }
		}`
	_, env := runPasses(src, "T")
	assert.T(t).This(suppliedParam(src, "show", "n")).Is("number")
	assert.T(t).This(errorCount(env, "show")).Is(0)
	assert.T(t).This(errorCount(env, "show2")).Is(1)
}

func TestParamSupply_GuessCarriesThroughALocal(t *testing.T) {
	withSigs(t, Reg{Receiver: "string", Name: "Size", Sig: "() :number"})
	_, env := runPasses(`class {
		Run(s) { n = s.Size(); .mid(n) }
		mid(a) { .show(a) }
		show(n) { return n $ "x" }
		}`, "T")
	assert.T(t).This(errorCount(env, "show")).Is(0)
}

func TestParamSupply_MismatchReportedInCallee(t *testing.T) {
	withSigs(t, Reg{Kind: "free", Name: "Scanner", Sig: "(string :string) :unknown"})
	_, env := runPasses(`class {
		Run() { .scan(5) }
		scan(s) { return Scanner(s) }
		}`, "T")
	assert.T(t).That(errOn(env, "scan", "not assignable to declared"))
}
