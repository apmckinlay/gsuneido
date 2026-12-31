// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/apmckinlay/gsuneido/compile"
	"github.com/apmckinlay/gsuneido/core"
)

var _ = addTool(toolSpec{
	name: "suneido_execute",
	description: "Executes Suneido code for its result or side effects.\n" +
		"Use this for calculations or data manipulation.\n" +
		"By default the database is read-only: update transactions,\n" +
		"schema changes, and Database.Dump and Load are refused.\n" +
		"On a client, ServerEval is also refused, except for common functions\n" +
		"that only read e.g. Database.Schema, QueryAll, QueryHistory.Collect.\n" +
		"Set update to true only if the code needs these;\n" +
		"the user must approve the code before it runs.\n" +
		"Use the code tools to change libraries.\n" +
		"Errors will include the call stack trace",
	params: []stringParam{
		{name: "code", required: true,
			description: "Suneido code to execute (as the body of a function)"},
		{name: "update", kind: paramBool,
			description: "Allow database changes, requires user approval (default false)"},
	},
	summarize: func(args map[string]any) string {
		code := argString(args, "code")
		trimmed := strings.TrimSpace(code)
		label := ""
		// optionalBool (not argBool) to match what the handler accepts
		if update, _ := optionalBool(args, "update", false); update {
			label = "update"
		}
		if strings.Contains(trimmed, "\n") || strings.Contains(trimmed, "\r") {
			return mdSummary("Execute", label) + "\n" + summarizeCodeBlock(code)
		}
		return mdSummary("Execute", label, mdInline(trimmed))
	},
	handler: func(ctx context.Context, args map[string]any) (any, error) {
		code, err := requireString(args, "code")
		if err != nil {
			return nil, err
		}
		update, err := optionalBool(args, "update", false)
		if err != nil {
			return nil, err
		}
		return execTool(ctx, code, update)
	},
})

type execResult struct {
	Type        string `json:"type" jsonschema:"the type of the value"`
	Value       string `json:"value" jsonschema:"the result value (truncated if large)"`
	IsTruncated bool   `json:"is_truncated,omitempty" jsonschema:"true if the value was truncated"`
}

type execOutput struct {
	Code     string       `json:"code" jsonschema:"the code that was executed"`
	Warnings []string     `json:"warnings" jsonschema:"compiler warnings"`
	Results  []execResult `json:"results" jsonschema:"array of return values with type, value, and is_truncated"`
	Print    string       `json:"print,omitempty" jsonschema:"output from Print calls"`
}

// execTool compiles and runs code.
// The database is read-only unless update is true, which requires approval.
func execTool(ctx context.Context, code string, update bool) (result execOutput, err error) {
	var savedCode string
	var th *core.Thread
	defer func() {
		if r := recover(); r != nil {
			msg := convertPositions(fmt.Sprintf("%v", r), savedCode)
			if !update && strings.Contains(msg, "not allowed (read-only)") {
				if strings.Contains(msg, "ServerEval(") {
					msg += "\nIf it only reads data, look for another way to get it."
				}
				msg += "\nIf this is required, use update: true (requires user approval)"
			}
			if th != nil {
				if stack := th.StackString(6); stack != "" {
					msg += "\n" + strings.TrimRight(stack, "\n")
				}
			}
			err = fmt.Errorf("execute error: %s", msg)
		}
	}()

	if update {
		th = toolThread(ctx)
	} else {
		th = readOnlyToolThread(ctx)
	}
	defer th.Close()

	printed := capturePrint(th)

	src := funcWrap(code)
	savedCode = src
	v, warnings := compile.Checked(th, src)
	if warnings == nil {
		warnings = []string{}
	}
	for i, w := range warnings {
		warnings[i] = convertPositions(w, src)
	}
	fn := v.(*core.SuFunc)

	// after compiling, so the user isn't asked to approve invalid code
	if update {
		if err := requireApproval(ctx, "execTool", "", code); err != nil {
			return execOutput{}, err
		}
	}

	res := th.Call(fn)
	results := []execResult{}
	if res != nil {
		results = append(results, resultItem(th, res))
	} else if len(th.ReturnMulti) > 0 {
		for _, v := range slices.Backward(th.ReturnMulti) {
			results = append(results, resultItem(th, v))
		}
		th.ClearReturnMulti()
	}
	result = execOutput{
		Code:     code,
		Warnings: warnings,
		Results:  results,
		Print:    printed.String(),
	}
	return
}

// printCapture accumulates Print output.
// It is locked because the code may start threads that Print.
type printCapture struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (pc *printCapture) String() string {
	pc.mu.Lock()
	defer pc.mu.Unlock()
	return pc.buf.String()
}

// capturePrint gives th its own copy of the Suneido object
// with a Print that captures the output.
// It is a shallow copy so the code sees the session's context.
// This means changes to nested objects do affect the session.
func capturePrint(th *core.Thread) *printCapture {
	pc := &printCapture{}
	suneido := th.Suneido.Load() // from Thread.NewSuneidoGlobal
	if suneido == nil {
		suneido = core.Suneido
	}
	suneido = suneido.Clone()
	suneido.Set(core.StrVal("Print"), &core.SuBuiltin1{
		Fn: func(s core.Value) core.Value {
			pc.mu.Lock()
			defer pc.mu.Unlock()
			pc.buf.WriteString(core.ToStr(s))
			return nil
		},
		ParamSpec: core.ParamSpec1,
	})
	th.Suneido.Store(suneido)
	return pc
}

func funcWrap(code string) string {
	return "function () {\n" + code + "\n}"
}

var atOffsetRe = regexp.MustCompile(`@(\d+)`)

// convertPositions replaces @<byteoffset> with @line:<linenum> in s.
// src is the full wrapped source (including srcPrefix).
func convertPositions(s, src string) string {
	return atOffsetRe.ReplaceAllStringFunc(s, func(m string) string {
		n, _ := strconv.Atoi(m[1:])
		return "@line:" + strconv.Itoa(offsetToLine(src, n))
	})
}

// offsetToLine converts a byte offset in src (which includes srcPrefix)
// to a 1-based line number within src,
// then subtracts 1 for the srcPrefix line to give the line in user code.
func offsetToLine(src string, offset int) int {
	if offset > len(src) {
		offset = len(src)
	}
	line := strings.Count(src[:offset], "\n") + 1
	return line - 1 // subtract the srcPrefix line
}

const maxDisplayLen = 512

func resultItem(th *core.Thread, val core.Value) execResult {
	t := val.Type().String()
	display := core.Display(th, val)
	if len(display) > maxDisplayLen {
		return execResult{Type: t, Value: display[:maxDisplayLen] + "...",
			IsTruncated: true}
	}
	return execResult{Type: t, Value: display}
}

// formatExecToolOutput formats the JSON result of the execute tool into
// the markdown output shown to the user. It returns an empty string when
// there is nothing to show.
func formatExecToolOutput(result string) string {
	var execOut execOutput
	if err := json.Unmarshal([]byte(result), &execOut); err != nil {
		return "=> " + result + "\n\n"
	}
	if execOut.Print == "" && len(execOut.Results) == 0 {
		return ""
	}
	output := "```\n"
	if execOut.Print != "" {
		output += execOut.Print + "\n"
	}
	results := formatExecToolResults(execOut.Results)
	if results != "" {
		if strings.Contains(results, "\n") {
			output += "=>\n" + results + "\n"
		} else {
			output += "=> " + results + "\n"
		}
	}
	output += "```\n\n"
	return output
}

func formatExecToolResults(results []execResult) string {
	if len(results) == 0 {
		return ""
	}
	const singleLine = 80
	n := 0
	for _, r := range results {
		n += 2 + len(r.Value)
	}
	sep := ", "
	if n > singleLine {
		sep = ",\n"
	}
	var sb strings.Builder
	for i, r := range results {
		if i > 0 {
			sb.WriteString(sep)
		}
		sb.WriteString(r.Value)
	}
	return sb.String()
}
