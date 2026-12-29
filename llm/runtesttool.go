// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/apmckinlay/gsuneido/core"
)

// The run test tool takes a name, not code, so that it does not need approval.
// The code tools require approval to create or modify tests.

var _ = addTool(toolSpec{
	name: "suneido_run_test",
	description: "Runs one existing Suneido test class (derived from Test)" +
		" and returns whether it passed and its output,\n" +
		"including the call stack for errors.\n" +
		"Runs all the public methods in the class with names starting with Test,\n" +
		"plus Setup and Teardown.\n" +
		"Use this rather than suneido_execute to run tests.",
	params: []stringParam{{name: "name", required: true,
		description: "Name of the test class e.g. 'Foo_Test'"}},
	summarize: func(args map[string]any) string {
		return mdSummary("Run Test", argReqStr(args, "name"))
	},
	handler: func(ctx context.Context, args map[string]any) (any, error) {
		name, err := requireString(args, "name")
		if err != nil {
			return nil, err
		}
		return runTestTool(ctx, name)
	},
})

type runTestOutput struct {
	Name   string `json:"name" jsonschema:"the name of the test class"`
	Passed bool   `json:"passed" jsonschema:"true if there were no errors"`
	Output string `json:"output" jsonschema:"output from the test runner, including any errors"`
	Print  string `json:"print,omitempty" jsonschema:"output from Print calls"`
}

func runTestTool(ctx context.Context, name string) (result runTestOutput, err error) {
	var th *core.Thread
	defer func() {
		if r := recover(); r != nil {
			msg := fmt.Sprint(r)
			if th != nil {
				if stack := th.StackString(6); stack != "" {
					msg += "\n" + strings.TrimRight(stack, "\n")
				}
			}
			err = fmt.Errorf("run test error: %s", msg)
		}
	}()

	th = toolThread(ctx)
	defer th.Close()
	printed := capturePrint(th)

	// TestRunner does this before it looks up the name.
	// Do it first so we validate the same definition that it will run,
	// since using or reordering Test_lib can change which definition wins.
	test := core.Global.GetName(th, "Test")
	th.CallLookup(test, "EnsureLibrary", th.CallLookup(test, "TestLibName"))

	val := core.Global.FindName(th, name)
	if val == nil {
		return runTestOutput{}, fmt.Errorf("test not found: %s", name)
	}
	if !isTestClass(th, val) {
		return runTestOutput{}, fmt.Errorf("not a test class: %s", name)
	}
	// RunTest catches errors from the test and gives them to the observer,
	// which outputs them with their call stacks.
	// We don't use Test.Debug to get the call stack
	// because on the GUI it opens a debugger window.
	test = core.Global.GetName(th, "Test") // may have been unloaded
	observer := th.Call(core.Global.GetName(th, "TestObserverString"))
	th.CallLookup(test, "RunTest", core.SuStr(name), observer)
	failed := core.ToBool(th.CallLookup(observer, "HasError?"))
	output := core.ToStr(observer.Get(th, core.SuStr("Result")))
	return runTestOutput{
		Name:   name,
		Passed: !failed,
		Output: strings.ReplaceAll(output, "\r\n", "\n"),
		Print:  strings.ReplaceAll(printed.String(), "\r\n", "\n"),
	}, nil
}

// isTestClass returns whether val is a class derived from Test.
// Test itself is not a test.
func isTestClass(th *core.Thread, val core.Value) bool {
	c, ok := val.(*core.SuClass)
	for ok && c != nil && c.Base > 0 {
		if core.Global.Name(c.Base) == "Test" {
			return true
		}
		c = c.Parent(th)
	}
	return false
}

// formatRunTestOutput formats the JSON result of the run test tool into
// the markdown output shown to the user.
func formatRunTestOutput(result string) string {
	var out runTestOutput
	if err := json.Unmarshal([]byte(result), &out); err != nil {
		return "=> " + result + "\n\n"
	}
	s := "```\n"
	for _, text := range []string{out.Print, out.Output} {
		if text = strings.TrimRight(text, "\n"); text != "" {
			s += text + "\n"
		}
	}
	return s + "```\n\n"
}
