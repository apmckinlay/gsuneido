// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package llm

import (
	"context"
	"strings"
	"testing"

	"github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestExecTool(t *testing.T) {
	assert := assert.T(t)
	{
		result, err := execTool(testToolContext(nil), "1 + 2 \n", false)
		assert.This(err).Is(nil)
		assert.This(len(result.Warnings)).Is(0)
		assert.This(len(result.Results)).Is(1)
		assert.This(result.Results[0].Value).Is("3")
		assert.That(!result.Results[0].IsTruncated)
	}
	{
		result, err := execTool(testToolContext(nil), "return", false)
		assert.This(err).Is(nil)
		assert.This(len(result.Warnings)).Is(0)
		assert.This(len(result.Results)).Is(0)
	}
	{
		result, err := execTool(testToolContext(nil), "return 123", false)
		assert.This(err).Is(nil)
		assert.This(len(result.Warnings)).Is(0)
		assert.This(len(result.Results)).Is(1)
		assert.This(result.Results[0].Value).Is("123")
	}
	{
		result, err := execTool(testToolContext(nil), "return 1, 'string'", false)
		assert.This(err).Is(nil)
		assert.This(len(result.Warnings)).Is(0)
		assert.This(len(result.Results)).Is(2)
		assert.This(result.Results[0].Value).Is("1")
		assert.This(result.Results[1].Value).Is(`"string"`)
	}
	{
		result, err := execTool(testToolContext(nil), "x = 1; y = 2", false)
		assert.This(err).Is(nil)
		assert.This(len(result.Results)).Is(1)
		assert.This(result.Results[0].Value).Is("2")
		assert.That(strings.Contains(result.Warnings[0], "initialized but not used: x"))
		assert.That(strings.Contains(result.Warnings[0], "@line:1"))
		assert.That(strings.Contains(result.Warnings[1], "initialized but not used: y"))
		assert.That(strings.Contains(result.Warnings[1], "@line:1"))
	}
	{
		result, err := execTool(testToolContext(nil), "return '"+strings.Repeat("x", 513)+"'", false)
		assert.This(err).Is(nil)
		assert.This(len(result.Results)).Is(1)
		assert.This(result.Results[0].Type).Is("String")
		assert.That(result.Results[0].IsTruncated)
		assert.This(len(result.Results[0].Value)).Is(maxDisplayLen + len("..."))
	}
	{
		_, err := execTool(testToolContext(nil), "throw 'exception'", false)
		assert.That(strings.Contains(err.Error(), `execute error: "exception"`))
		assert.That(strings.Contains(err.Error(), "\n"))
	}
	{
		_, err := execTool(testToolContext(nil), "x", false)
		assert.That(strings.Contains(err.Error(), "execute error: uninitialized variable: x"))
		assert.That(strings.Contains(err.Error(), "\n"))
	}
	{
		_, err := execTool(testToolContext(nil), "if true", false) // syntax error - missing block
		assert.That(err != nil)
		assert.That(strings.Contains(err.Error(), "execute error: syntax error"))
		assert.That(strings.Contains(err.Error(), "@line:2")) // error at closing }
	}
	{
		result, err := execTool(testToolContext(nil), "x = 1\ny = 2", false)
		assert.This(err).Is(nil)
		assert.That(strings.Contains(result.Warnings[0], "@line:1"))
		assert.That(strings.Contains(result.Warnings[1], "@line:2"))
	}
	// Set Print to a function that dispatches to Suneido.Print,
	// matching the pattern of stdlib Print.ss.
	oldPrint := core.Global.GetIfPresent("Print")
	defer core.Global.TestDef("Print", oldPrint)
	core.Global.TestDef("Print", &core.SuBuiltinRaw{
		Fn: func(th *core.Thread, as *core.ArgSpec, args []core.Value) core.Value {
			suneido := core.Global.GetName(th, "Suneido")
			if suneido == nil {
				return nil
			}
			printFn := suneido.Get(th, core.SuStr("Print"))
			if printFn == nil {
				return nil
			}
			th.Call(printFn, args[0])
			return nil
		},
		ParamSpec: core.ParamSpec1,
	})
	{
		result, err := execTool(testToolContext(nil), "Print('hello')", false)
		assert.This(err).Is(nil)
		assert.This(result.Print).Is("hello")
	}
	{
		result, err := execTool(testToolContext(nil), "Print('a')\nPrint('b')", false)
		assert.This(err).Is(nil)
		assert.This(result.Print).Is("ab")
	}
}

func TestCheckTool(t *testing.T) {
	assert := assert.T(t)
	{
		result, err := checkTool(testToolContext(nil), "1 + 2 \n")
		assert.This(err).Is(nil)
		assert.This(len(result.Warnings)).Is(0)
	}
	{
		result, err := checkTool(testToolContext(nil), "x = 1; y = 2")
		assert.This(err).Is(nil)
		assert.That(strings.Contains(result.Warnings[0], "initialized but not used: x"))
		assert.That(strings.Contains(result.Warnings[0], "@line:1"))
		assert.That(strings.Contains(result.Warnings[1], "initialized but not used: y"))
		assert.That(strings.Contains(result.Warnings[1], "@line:1"))
	}
	{
		_, err := checkTool(testToolContext(nil), "throw 'exception'")
		assert.This(err).Is(nil) // checkTool should not throw errors for exceptions in code
	}
	{
		_, err := checkTool(testToolContext(nil), "x")
		assert.This(err).Is(nil) // checkTool should not throw errors for uninitialized variables
	}
	{
		_, err := checkTool(testToolContext(nil), "if true") // syntax error - missing block
		assert.That(err != nil)
		assert.That(strings.Contains(err.Error(), "check error: syntax error"))
		assert.That(strings.Contains(err.Error(), "@line:2")) // error at closing }
	}
	{
		result, err := checkTool(testToolContext(nil), "x = 1\ny = 2")
		assert.This(err).Is(nil)
		assert.That(strings.Contains(result.Warnings[0], "@line:1"))
		assert.That(strings.Contains(result.Warnings[1], "@line:2"))
	}
}

// TestExecToolSuneido tests that the tool uses a copy of the session's
// Suneido object, if it has its own (from Thread.NewSuneidoGlobal)
func TestExecToolSuneido(t *testing.T) {
	assert := assert.T(t)
	defer core.Suneido.Delete(nil, core.SuStr("ExecToolTest"))
	core.Suneido.Set(core.SuStr("ExecToolTest"), core.SuStr("global"))
	run := func(ctx context.Context, expected string) {
		t.Helper()
		result, err := execTool(ctx, `x = Suneido.ExecToolTest
			Suneido.ExecToolTest = "changed"
			return x`, false)
		assert.This(err).Is(nil)
		assert.This(result.Results[0].Value).Is(expected)
	}
	run(testToolContext(nil), `"global"`)
	assert.This(core.Suneido.Get(nil, core.SuStr("ExecToolTest"))).
		Is(core.SuStr("global"))

	ctx := testToolContext(nil)
	own := &core.SuneidoObject{}
	own.Set(core.SuStr("ExecToolTest"), core.SuStr("own"))
	ctx.Value(toolThreadKey{}).(*core.Thread).Suneido.Store(own)
	run(ctx, `"own"`)
	assert.This(own.Get(nil, core.SuStr("ExecToolTest"))).Is(core.SuStr("own"))
	assert.This(own.Get(nil, core.SuStr("Print"))).Is(nil)
}
