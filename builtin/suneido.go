// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"log"
	"runtime/metrics"
	"slices"

	"github.com/apmckinlay/gsuneido/compile"
	"github.com/apmckinlay/gsuneido/compile/tokens"
	. "github.com/apmckinlay/gsuneido/core"
	qry "github.com/apmckinlay/gsuneido/dbms/query"
	"github.com/apmckinlay/gsuneido/options"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/dnum"
	"github.com/apmckinlay/gsuneido/util/regex"
)

var _ = exportMethods(&SuneidoObjectMethods, "suneido")

var _ = staticMethod(suneido_Compile,
	"(source :string, errob = false, name :string = '') :unknown")

func suneido_Compile(th *Thread, args []Value) Value {
	src := ToStr(args[0])
	name := ToStr(args[2])
	if args[1] == False {
		if name != "" {
			return compile.Standalone(name, src)
		}
		return compile.Constant(src)
	}
	ob := ToContainer(args[1])
	val, checks := compile.CheckedNamed(name, src, th)
	for _, w := range checks {
		ob.Add(StrVal(w))
	}
	return val
}

var _ = staticMethod(suneido_Parse, "(source :string, name :string = '') :unknown")

func suneido_Parse(th *Thread, args []Value) Value {
	src := ToStr(args[0])
	name := ToStr(args[1])
	p := compile.AstParserNamed(name, src)
	ast := p.Const()
	if p.Token != tokens.Eof {
		p.Error("did not parse all input")
	}
	return ast
}

var _ = staticMethod(suneido_Regex, "(pattern :string) :unknown")

func suneido_Regex(arg Value) Value {
	return SuRegex{Pat: regex.Compile(ToStr(arg))}
}

var _ = staticMethod(suneido_GoMetric, "(name = false) :false|number|object")

func suneido_GoMetric(th *Thread, args []Value) Value {
	if args[0] == False {
		all := metrics.All()
		ob := SuObject{}
		for _, d := range all {
			ob.Add(StrVal(d.Name))
		}
		return &ob
	}
	sample := make([]metrics.Sample, 1)
	sample[0].Name = ToStr(args[0])
	metrics.Read(sample)
	switch sample[0].Value.Kind() {
	case metrics.KindUint64:
		return IntVal(sample[0].Value.Uint64())
	case metrics.KindFloat64:
		return SuDnum{Dnum: dnum.FromFloat(sample[0].Value.Float64())}
	default:
		return False
	}
}

// force various kinds of errors for testing

var _ = staticMethod(suneido_CrashX, "() :void")

func suneido_CrashX(th *Thread, _ []Value) Value {
	guardSandbox(th, "Suneido.CrashX")
	go func() { panic("Crash!") }()
	return nil
}

var _ = staticMethod(suneido_AssertFail, "() :void")

func suneido_AssertFail() Value {
	assert.Msg("Suneido.AssertFail").That(false)
	return nil
}

var _ = staticMethod(suneido_ShouldNotReachHere, "() :void")

func suneido_ShouldNotReachHere() Value {
	panic(assert.ShouldNotReachHere())
}

var _ = staticMethod(suneido_RuntimeError, "() :void")

var Nil []Value

func suneido_RuntimeError() Value {
	return Nil[123]
}

var _ = staticMethod(suneido_StrictCompare, "(bool :boolean) :void")

func suneido_StrictCompare(x Value) Value {
	options.StrictCompare = ToBool(x)
	return nil
}

var _ = staticMethod(suneido_StrictCompareDb, "(bool :boolean) :void")

func suneido_StrictCompareDb(x Value) Value {
	options.StrictCompareDb = ToBool(x)
	return nil
}

var _ = staticMethod(suneido_WarningsThrow, "(arg = true) :void")

func suneido_WarningsThrow(x Value) Value {
	switch x {
	case True:
		options.WarningsThrow.Store(options.AllWarningsThrow)
	case False:
		options.WarningsThrow.Store(options.NoWarningsThrow)
	default:
		options.WarningsThrow.Store(regex.Compile(ToStr(x)))
	}
	return nil
}

var _ = staticMethod(suneido_Info, "(name = false) :object|string|number")

func suneido_Info(x Value) Value {
	if x == False {
		list := InfoList()
		slices.Sort(list)
		return SuObjectOfStrs(list)
	}
	return InfoStr(ToStr(x))
}

var _ = method(suneido_Members, "(all :boolean = false) :object")

func suneido_Members(this Value, all Value) Value {
	if !ToBool(all) {
		return NewSuSequence(IterMembers(ToContainer(this), true, true))
	}
	suneido := this.(*SuneidoObject)
	mems := make([]Value, 0, suneido.Size()+len(SuneidoObjectMethods))
	iter := IterMembers(suneido, true, true)
	for v := iter.Next(); v != nil; v = iter.Next() {
		mems = append(mems, v)
	}
	for k := range SuneidoObjectMethods {
		mems = append(mems, StrVal(k))
	}
	return SuObjectOf(mems...)
}

var _ = staticMethod(suneido_IndexUse, "() :object")

func suneido_IndexUse() Value {
	iu := qry.PullIdxUse()
	ob := &SuObject{}
	for k, v := range iu {
		ob.Set(StrVal(k), IntVal(v))
	}
	return ob
}

var _ = staticMethod(suneido_LibraryTags, "(@args) :void")

func suneido_LibraryTags(args Value) Value {
	ob := args.(*SuObject)
	var newTags []string

	if ob.ListSize() == 0 && options.Action == "client" {
		newTags = nil
	} else {
		newTags = make([]string, 1+ob.ListSize())
		newTags[0] = "" // untagged
		for i := range newTags[1:] {
			newTags[i+1] = "__" + ToStr(ob.ListGet(i))
		}
	}
	if !slices.Equal(options.LibraryTags, newTags) {
		options.LibraryTags = newTags
		Global.UnloadAll() // same as Use/Unuse
	}
	return nil
}

var _ = AddInfo("library.tags", func() string {
	return SuObjectOfStrs(options.LibraryTags).String()
})

var _ = staticMethod(suneido_ErrorLog, "(string) :void")

func suneido_ErrorLog(arg Value) Value {
	log.Println(ToStrOrString(arg))
	return nil
}
