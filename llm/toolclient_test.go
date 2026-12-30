// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package llm

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/dbms"
	"github.com/apmckinlay/gsuneido/dbms/query"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestToolClientGetTools(t *testing.T) {
	resetToolSpecsForTests(t)
	_ = addTool(toolSpec{
		name:        "test_tool",
		description: "A test tool",
		summarize: func(args map[string]any) string {
			return mdSummary("Test Tool")
		},
		handler: func(ctx context.Context, args map[string]any) (any, error) {
			return "test result", nil
		},
	})

	client, err := NewToolClient(testToolThread(), "")
	assert.T(t).This(err, nil)
	defer client.Close()

	tools := client.GetTools()
	assert.T(t).True(len(tools) == 1)
	assert.T(t).This(tools[0].Function.Name, "test_tool")
}

func TestToolClientSandbox(t *testing.T) {
	assert := assert.T(t)
	resetToolSpecsForTests(t)
	var got []string
	_ = addTool(toolSpec{
		name:        "test_tool",
		description: "A test tool",
		summarize:   func(map[string]any) string { return "" },
		handler: func(ctx context.Context, _ map[string]any) (any, error) {
			got = []string{toolThread(ctx).Sandbox(), readOnlyToolThread(ctx).Sandbox()}
			return "", nil
		},
	})
	test := func(parent *core.Thread, sandbox, want string) {
		t.Helper()
		before := parent.Sandbox()
		client, err := NewToolClient(parent, sandbox)
		assert.This(err).Is(nil)
		defer client.Close()
		_, err = client.CallTool(context.Background(), "test_tool", nil)
		assert.This(err).Is(nil)
		assert.This(got).Is([]string{want, want})
		assert.This(parent.Sandbox()).Is(before)
	}
	test(testToolThread(), "", "")
	test(testToolThread(), "root", "root")
	// an agent created by sandboxed code can't change the root
	sandboxed := core.ThreadContext{Sandbox: "root"}.NewThread()
	test(sandboxed, "", "root")
	test(sandboxed, "other", "root")
}

func TestToolClientCallTool(t *testing.T) {
	resetToolSpecsForTests(t)
	_ = addTool(toolSpec{
		name:        "echo",
		description: "Echo back the input",
		params: []stringParam{
			{name: "message", kind: paramString},
		},
		summarize: func(args map[string]any) string {
			return mdSummary("Echo", argReqStr(args, "message"))
		},
		handler: func(ctx context.Context, args map[string]any) (any, error) {
			s, _ := args["message"].(string)
			return s, nil
		},
	})

	client, err := NewToolClient(testToolThread(), "")
	assert.T(t).This(err, nil)
	defer client.Close()

	result, err := client.CallTool(context.Background(), "echo", map[string]any{"message": "hello"})
	assert.T(t).This(err, nil)
	assert.T(t).This(result, "hello")
}

func TestToolClientCallToolFromLLM(t *testing.T) {
	resetToolSpecsForTests(t)
	_ = addTool(toolSpec{
		name:        "add",
		description: "Add two numbers",
		summarize: func(args map[string]any) string {
			return mdSummary("Add", mdAny(args["a"]), mdAny(args["b"]))
		},
		handler: func(ctx context.Context, args map[string]any) (any, error) {
			a := int(args["a"].(float64))
			b := int(args["b"].(float64))
			return intStr(a + b), nil
		},
	})

	client, err := NewToolClient(testToolThread(), "")
	assert.T(t).This(err, nil)
	defer client.Close()

	tc := ToolCall{
		ID:   "call_123",
		Type: "function",
		Function: ToolCallFunction{
			Name:      "add",
			Arguments: `{"a": 2, "b": 3}`,
		},
	}

	result, err := client.CallToolFromLLM(context.Background(), tc)
	assert.T(t).This(err, nil)
	assert.T(t).This(result, "5")
}

func TestToolClientCallToolStructuredResult(t *testing.T) {
	resetToolSpecsForTests(t)
	_ = addTool(toolSpec{
		name: "obj",
		summarize: func(args map[string]any) string {
			return mdSummary("Obj")
		},
		handler: func(ctx context.Context, args map[string]any) (any, error) {
			return map[string]any{"ok": true}, nil
		},
	})
	client, err := NewToolClient(testToolThread(), "")
	assert.T(t).This(err, nil)
	defer client.Close()

	result, err := client.CallTool(context.Background(), "obj", nil)
	assert.T(t).This(err, nil)

	var got map[string]any
	err = json.Unmarshal([]byte(result), &got)
	assert.T(t).This(err, nil)
	assert.T(t).This(got["ok"], true)
}

func TestToolClientFormatToolCallForDisplay(t *testing.T) {
	resetToolSpecsForTests(t)
	_ = addTool(toolSpec{
		name: "suneido_demo",
		summarize: func(args map[string]any) string {
			return mdSummary("Demo", "X: "+mdAny(args["x"]))
		},
		handler: func(ctx context.Context, args map[string]any) (any, error) {
			return nil, nil
		},
	})

	client, err := NewToolClient(testToolThread(), "")
	assert.T(t).This(err, nil)
	defer client.Close()

	tc := ToolCall{
		ID:   "call_123",
		Type: "function",
		Function: ToolCallFunction{
			Name:      "suneido_demo",
			Arguments: `{"x": 3}`,
		},
	}

	result, err := client.FormatToolCallForDisplay(tc)
	assert.T(t).This(err, nil)
	assert.T(t).True(strings.Contains(result, "**Demo**"))
	assert.T(t).True(strings.Contains(result, "X: `3`"))
}

func TestToolClientFormatToolCallForDisplayDefault(t *testing.T) {
	resetToolSpecsForTests(t)
	_ = addTool(toolSpec{
		name: "suneido_demo",
		summarize: func(args map[string]any) string {
			return mdSummary("Demo",
				argReqStr(args, "a"),
				argOptBool(args, "b"))
		},
		handler: func(ctx context.Context, args map[string]any) (any, error) {
			return nil, nil
		},
	})

	client, err := NewToolClient(testToolThread(), "")
	assert.T(t).This(err, nil)
	defer client.Close()

	tc := ToolCall{
		ID:   "call_123",
		Type: "function",
		Function: ToolCallFunction{
			Name:      "suneido_demo",
			Arguments: `{"b": true, "a": "x"}`,
		},
	}

	result, err := client.FormatToolCallForDisplay(tc)
	assert.T(t).This(err, nil)
	assert.T(t).True(strings.Contains(result, "**Demo**"))
	assert.T(t).True(strings.Contains(result, "`x`"))
	assert.T(t).True(strings.Contains(result, "b"))
}

func TestToolClientPermissions(t *testing.T) {
	assert := assert.T(t)
	db := db19.CreateDb(stor.HeapStor(8192))
	defer db.Close()
	dbmsLocal := dbms.NewDbmsLocal(db)

	query.DoAdminTest(db, "create public (a) key(a)")
	query.DoAdminTest(db, "create private (a) key(a)")
	perms := &core.Perms{}
	perms.AddTable("public", "read")
	parent := core.NewThread(dbmsLocal, perms)
	parent.SetNewPerms(core.AllPerms)
	client, err := NewToolClient(parent, "")
	assert.This(err).Is(nil)
	defer client.Close()
	assert.That(client.thread != parent)
	assert.This(client.thread.NewPerms()).Is(nil)

	// Register a thread-aware query primitive without importing builtin,
	// which imports llm. It exercises the execute tool's execution permissions.
	oldRead := core.Global.GetIfPresent("LlmTestRead")
	defer core.Global.TestDef("LlmTestRead", oldRead)
	core.Global.TestDef("LlmTestRead", &core.SuBuiltinRaw{
		Fn: func(th *core.Thread, _ *core.ArgSpec, args []core.Value) core.Value {
			tran := th.Dbms().Transaction(false, th.Perms())
			defer tran.Complete()
			q := tran.Query(&core.Thread{}, core.ToStr(args[0]), nil)
			defer q.Close()
			q.Get(th, core.Next)
			return core.True
		},
		ParamSpec: core.ParamSpec1,
	})
	ctx := context.Background()
	_, err = client.CallTool(ctx, "suneido_query", map[string]any{"query": "public"})
	assert.This(err).Is(nil)
	_, err = client.CallTool(ctx, "suneido_query", map[string]any{"query": "private"})
	assert.That(err != nil)
	assert.That(strings.Contains(err.Error(), "not authorized: private"))
	_, err = client.CallTool(ctx, "suneido_execute", map[string]any{"code": "LlmTestRead('public')"})
	assert.This(err).Is(nil)
	_, err = client.CallTool(ctx, "suneido_execute", map[string]any{"code": "LlmTestRead('private')"})
	assert.That(err != nil)
	assert.That(strings.Contains(err.Error(), "not authorized: private"))
}

func TestToolClientDefaultPermissions(t *testing.T) {
	assert := assert.T(t)
	db := db19.CreateDb(stor.HeapStor(8192))
	defer db.Close()
	dbmsLocal := dbms.NewDbmsLocal(db)
	query.DoAdminTest(db, "create private (a) key(a)")
	parent := core.NewThread(dbmsLocal, nil)
	client, err := NewToolClient(parent, "")
	assert.This(err).Is(nil)
	defer client.Close()
	ctx := context.Background()
	_, err = client.CallTool(ctx, "suneido_query", map[string]any{"query": "private"})
	assert.That(err != nil)
	assert.That(strings.Contains(err.Error(), "not authorized: private"))

	missingParent := core.NewThread(dbmsLocal, nil)
	missing, err := NewToolClient(missingParent, "")
	assert.This(err).Is(nil)
	defer missing.Close()
	_, err = missing.CallTool(ctx, "suneido_query", map[string]any{"query": "private"})
	assert.That(err != nil)
	assert.That(strings.Contains(err.Error(), "not authorized: private"))
	noPermsThread := core.NewThread(dbmsLocal, nil)
	ctxWithDbms := context.WithValue(ctx, toolThreadKey{}, noPermsThread)
	_, err = queryTool(ctxWithDbms, "private")
	assert.That(err != nil)
	assert.That(strings.Contains(err.Error(), "not authorized: private"))
}

func resetToolSpecsForTests(t *testing.T) {
	saved := toolSpecs
	t.Cleanup(func() { toolSpecs = saved })
	toolSpecs = nil
}

func intStr(n int) string {
	if n == 0 {
		return "0"
	}
	var neg bool
	if n < 0 {
		neg = true
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte(n%10) + '0'
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

func TestExecToolReadOnlyDbms(t *testing.T) {
	assert := assert.T(t)
	db := db19.CreateDb(stor.HeapStor(8192))
	defer db.Close()
	db.CheckerSync()
	db19.StartConcur(db, 50*time.Millisecond)
	query.DoAdminTest(db, "create tbl (a) key(a)")
	parent := core.NewThread(dbms.NewDbmsLocal(db), core.AllPerms)
	client, err := NewToolClient(parent, "")
	assert.This(err).Is(nil)
	defer client.Close()

	// Register thread-aware primitives without importing builtin,
	// which imports llm.
	def := func(name string, fn func(th *core.Thread)) {
		old := core.Global.GetIfPresent(name)
		t.Cleanup(func() { core.Global.TestDef(name, old) })
		core.Global.TestDef(name, &core.SuBuiltinRaw{
			Fn: func(th *core.Thread, _ *core.ArgSpec, _ []core.Value) core.Value {
				fn(th)
				return core.True
			},
			ParamSpec: core.ParamSpec0,
		})
	}
	def("LlmTestRead", func(th *core.Thread) {
		tran := th.Dbms().Transaction(false, th.Perms())
		defer tran.Complete()
		q := tran.Query(&core.Thread{}, "tbl", nil)
		defer q.Close()
		q.Get(th, core.Next)
	})
	def("LlmTestUpdate", func(th *core.Thread) {
		tran := th.Dbms().Transaction(true, th.Perms())
		defer tran.Complete()
		tran.Action(th, "insert { a: 1 } into tbl")
	})
	def("LlmTestReadTranAction", func(th *core.Thread) {
		tran := th.Dbms().Transaction(false, th.Perms())
		defer tran.Complete()
		tran.Action(th, "insert { a: 1 } into tbl")
	})
	def("LlmTestAdmin", func(th *core.Thread) {
		th.Dbms().Admin("destroy tbl", th.Sviews(), th.Perms())
	})
	def("LlmTestExec", func(th *core.Thread) {
		th.Dbms().Exec(th, core.SuObjectOf(core.StrVal("LlmTestAdmin")))
	})
	def("LlmTestChild", func(th *core.Thread) {
		child := th.NewChild()
		defer child.Close()
		child.Dbms().Transaction(true, child.Perms())
	})

	ctx := context.Background()
	exec := func(code string) error {
		_, err := client.CallTool(ctx, "suneido_execute",
			map[string]any{"code": code})
		return err
	}
	assert.This(exec("LlmTestRead()")).Is(nil)
	for _, fn := range []string{"LlmTestUpdate", "LlmTestReadTranAction",
		"LlmTestAdmin", "LlmTestExec", "LlmTestChild"} {
		err := exec(fn + "()")
		assert.Msg(fn).That(err != nil && strings.Contains(err.Error(), "read-only"))
		// update would not help a write in a read-only transaction
		assert.Msg(fn).This(strings.Contains(err.Error(), "use update: true")).
			Is(fn != "LlmTestReadTranAction")
	}
	// no hint for other errors
	err = exec("throw 'other'")
	assert.That(err != nil && !strings.Contains(err.Error(), "use update: true"))

	// update refused if not approved
	var asked []string
	allow := false
	ctx = context.WithValue(ctx, approvalFnKey{},
		func(before, after string) (bool, error) {
			assert.This(before).Is("")
			asked = append(asked, after)
			return allow, nil
		})
	execUpdate := func(code string, update any) error {
		_, err := client.CallTool(ctx, "suneido_execute",
			map[string]any{"code": code, "update": update})
		return err
	}
	err = execUpdate("LlmTestUpdate()", true)
	assert.That(err != nil && strings.Contains(err.Error(), "DENIED"))
	assert.This(asked).Is([]string{"LlmTestUpdate()"})

	// not asked for read-only, invalid code, or invalid update
	asked = nil
	assert.This(execUpdate("LlmTestRead()", false)).Is(nil)
	assert.That(execUpdate("LlmTestUpdate()", false) != nil)
	assert.That(execUpdate("if true", true) != nil)
	assert.That(execUpdate("LlmTestUpdate()", "maybe") != nil)
	assert.This(len(asked)).Is(0)

	// nothing was changed
	tran := parent.Dbms().Transaction(false, core.AllPerms)
	defer tran.Complete()
	q := tran.Query(&core.Thread{}, "tbl", nil)
	defer q.Close()
	row, _, _ := q.Get(parent, core.Next)
	assert.That(row.Eof())

	// update allowed once approved
	allow = true
	assert.This(execUpdate("LlmTestUpdate()", true)).Is(nil)
	assert.This(asked).Is([]string{"LlmTestUpdate()"})
	tran2 := parent.Dbms().Transaction(false, core.AllPerms)
	defer tran2.Complete()
	q2 := tran2.Query(&core.Thread{}, "tbl", nil)
	defer q2.Close()
	row, _, _ = q2.Get(parent, core.Next)
	assert.That(!row.Eof())

	// approval does not carry over to the next call
	err = exec("LlmTestUpdate()")
	assert.That(err != nil && strings.Contains(err.Error(), "read-only"))

	// the other tools are not read-only (the code tools need to write)
	th := toolThread(context.WithValue(ctx, toolThreadKey{}, client.thread))
	defer th.Close()
	_, ok := th.Dbms().(*dbms.DbmsReadOnly)
	assert.That(!ok)
}
