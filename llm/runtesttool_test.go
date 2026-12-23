// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package llm

import (
	"strings"
	"testing"

	"github.com/apmckinlay/gsuneido/compile"
	"github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestRunTestTool(t *testing.T) {
	assert := assert.T(t)
	def := func(name, src string) {
		old := core.Global.GetIfPresent(name)
		t.Cleanup(func() { core.Global.TestDef(name, old) })
		core.Global.TestDef(name, compile.NamedConstant("stdlib", name, src, nil))
	}
	// stand-ins for stdlib, just enough for what the tool uses
	def("TestObserverString", `class
		{
		Result: ""
		Output(s) { .Result $= s $ "\r\n" }
		HasError?() { return .Result =~ "ERROR" }
		}`)
	def("Test", `class
		{
		TestLibName() { return "Test_lib" }
		EnsureLibrary(lib) { LlmEnsureLibrary(lib) }
		RunTest(name, observer)
			{
			(Suneido.Print)("printed\r\n")
			if name is "LlmThrow_Test"
				throw "runner failed"
			observer.Output(name)
			observer.Output(name is "LlmFail_Test" ? "ERROR: failed" : "ok")
			}
		}`)
	// simulates Test_lib overriding a definition once it is in use
	def("LlmOverridden_Test", "Test { }")
	oldEnsure := core.Global.GetIfPresent("LlmEnsureLibrary")
	t.Cleanup(func() { core.Global.TestDef("LlmEnsureLibrary", oldEnsure) })
	core.Global.TestDef("LlmEnsureLibrary", &core.SuBuiltin1{
		Fn: func(lib core.Value) core.Value {
			assert.This(core.ToStr(lib)).Is("Test_lib")
			core.Global.TestDef("LlmOverridden_Test",
				compile.NamedConstant("Test_lib", "LlmOverridden_Test",
					"class { }", nil))
			return nil
		},
		ParamSpec: core.ParamSpec1,
	})
	def("LlmFail_Test", "Test { }")
	def("LlmTestBase", "Test { }")
	def("LlmPass_Test", "Test { }")
	def("LlmIndirect_Test", "LlmTestBase { }")
	def("LlmThrow_Test", "Test { }")
	def("LlmNotTest", "class { }")
	def("LlmFunc", "function () { }")

	run := func(name string) (runTestOutput, error) {
		return runTestTool(testToolContext(nil), name)
	}
	bad := func(name, expected string) {
		t.Helper()
		_, err := run(name)
		assert.That(err != nil)
		assert.That(strings.Contains(err.Error(), expected))
	}
	out, err := run("LlmPass_Test")
	assert.This(err).Is(nil)
	assert.This(out).Is(runTestOutput{Name: "LlmPass_Test", Passed: true,
		Output: "LlmPass_Test\nok\n", Print: "printed\n"})
	out, err = run("LlmFail_Test")
	assert.This(err).Is(nil)
	assert.That(!out.Passed)
	assert.This(out.Output).Is("LlmFail_Test\nERROR: failed\n")
	out, err = run("LlmIndirect_Test")
	assert.This(err).Is(nil)
	assert.That(out.Passed)

	bad("LlmThrow_Test", "runner failed")
	bad("LlmNonexistent_Test", "test not found: LlmNonexistent_Test")
	bad("LlmOverridden_Test", "not a test class: LlmOverridden_Test")
	bad("LlmNotTest", "not a test class: LlmNotTest")
	bad("LlmFunc", "not a test class: LlmFunc")
	bad("Test", "not a test class: Test")
}

func TestFormatRunTestOutput(t *testing.T) {
	assert.T(t).This(formatRunTestOutput(
		`{"name":"X_Test","passed":true,"output":"X_Test\nok\n","print":"hi\n"}`)).
		Is("```\nhi\nX_Test\nok\n```\n\n")
}
