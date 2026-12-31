// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apmckinlay/gsuneido/compile"
	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/llm"
	"github.com/apmckinlay/gsuneido/util/assert"
)

// finishAgent waits for the current request to end and closes the log.
// "complete" is output slightly before the request ends.
func finishAgent(t *testing.T, agent *llm.Agent) {
	t.Helper()
	clear := func() (e any) {
		defer func() { e = recover() }()
		agent.ClearHistory()
		return nil
	}
	for range 500 {
		if clear() == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("request did not complete")
}

func TestAgentInputAttachmentErrors(t *testing.T) {
	assert := assert.T(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "not-an-image.png")
	assert.This(os.WriteFile(file, []byte("not an image"), 0600)).Is(nil)
	valid := filepath.Join(dir, "valid.pdf")
	assert.This(os.WriteFile(valid, []byte("%PDF-1.7\n"), 0600)).Is(nil)
	th := &Thread{}
	test := func(files Value, want string) {
		th.ReturnThrow = false
		// A nil agent ensures validation fails before starting any request.
		result := agent_Input(th, &suAgent{}, []Value{SuStr("draft"), files})
		assert.That(th.ReturnThrow)
		assert.That(strings.Contains(ToStr(result), want))
	}
	test(SuStr(file), "unsupported attachment")
	test(SuStr(filepath.Join(dir, "missing.pdf")), "AiAgent.Input:")
	test(SuObjectOf(SuStr(valid), SuStr(file)), "unsupported attachment")
	test(SuObjectOf(SuStr(valid), SuStr(filepath.Join(dir, "missing.pdf"))), "AiAgent.Input:")

	th = sandboxThread(dir)
	test(SuStr(file), "absolute paths disabled in sandbox")
	test(SuStr("../outside.pdf"), "parent paths disabled in sandbox")
	test(SuStr("not-an-image.png"), "unsupported attachment")
	test(SuObjectOf(SuStr("valid.pdf"), SuStr(file)), "absolute paths disabled in sandbox")
	test(SuObjectOf(SuStr("valid.pdf"), SuStr("../outside.pdf")), "parent paths disabled in sandbox")

	outside := filepath.Join(t.TempDir(), "outside.pdf")
	assert.This(os.WriteFile(outside, []byte("%PDF-1.7\n"), 0600)).Is(nil)
	if os.Symlink(outside, filepath.Join(dir, "link.pdf")) == nil {
		test(SuStr("link.pdf"), "path outside sandbox")
	}
}

func TestAgentInputAttachmentLimits(t *testing.T) {
	assert := assert.T(t)
	t.Chdir(t.TempDir())
	dir := t.TempDir()
	pdf := func(name string, size int64) string {
		path := filepath.Join(dir, name)
		assert.This(os.WriteFile(path, []byte("%PDF-1.7\n"), 0600)).Is(nil)
		assert.This(os.Truncate(path, size)).Is(nil)
		return path
	}
	text := filepath.Join(dir, "oversize.txt")
	assert.This(os.WriteFile(text, []byte(strings.Repeat(" ", 1_000_001)), 0600)).Is(nil)
	valid := pdf("valid.pdf", 9)
	oversize := pdf("oversize.pdf", 10_000_001)
	first := pdf("first.pdf", 10_000_000)
	second := pdf("second.pdf", 10_000_000)
	third := pdf("third.pdf", 5_000_001)
	test := func(files Value) {
		th := &Thread{}
		// No agent: even a valid earlier file must not start a partial request.
		result := agent_Input(th, &suAgent{}, []Value{SuStr("draft"), files})
		assert.That(th.ReturnThrow)
		assert.That(strings.HasPrefix(ToStr(result), "AiAgent.Input:"))
		assert.That(strings.Contains(ToStr(result), "limit"))
	}
	test(SuStr(text))
	test(SuObjectOf(SuStr(valid), SuStr(text)))
	test(SuStr(oversize))
	test(SuObjectOf(SuStr(valid), SuStr(oversize)))
	test(SuObjectOf(SuStr(first), SuStr(second), SuStr(third)))

	assert.This(os.Truncate(third, 5_000_000)).Is(nil)
	started := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()
	th := &Thread{}
	agent := llm.NewAgent(th, server.URL, "", "model", "",
		func(_ string, data string, _ *llm.ToolApproval) {
			if strings.HasPrefix(data, "ERROR:") {
				t.Error(data)
			}
		}, "")
	defer func() {
		close(release)
		finishAgent(t, agent)
	}()
	agent.Input("hold request open")
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("request did not start")
	}
	// Exactly 25,000,000 raw bytes must pass validation and reach the busy guard,
	// without serializing or sending a large HTTP request.
	assert.This(func() {
		agent_Input(th, &suAgent{agent: agent}, []Value{SuStr("draft"),
			SuObjectOf(SuStr(first), SuStr(second), SuStr(third))})
	}).Panics("Input: request already in progress")
	assert.That(!th.ReturnThrow)
}

func TestAgentInputMultipleFiles(t *testing.T) {
	assert := assert.T(t)
	// Keep conversation logs out of the workspace.
	t.Chdir(t.TempDir())
	dir := t.TempDir()
	pdf := filepath.Join(dir, "document.pdf")
	first := filepath.Join(dir, "first.png")
	second := filepath.Join(dir, "second.png")
	pdfData := "%PDF-1.7\n"
	firstData := "\x89PNG\r\n\x1a\nfirst"
	secondData := "\x89PNG\r\n\x1a\nsecond"
	assert.This(os.WriteFile(pdf, []byte(pdfData), 0600)).Is(nil)
	assert.This(os.WriteFile(first, []byte(firstData), 0600)).Is(nil)
	assert.This(os.WriteFile(second, []byte(secondData), 0600)).Is(nil)
	requests := make(chan llm.ChatRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req llm.ChatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		requests <- req
		assert.That(req.Stream)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"reply\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	th := &Thread{}
	agent := llm.NewAgent(th, server.URL, "", "model", "",
		func(_ string, data string, _ *llm.ToolApproval) {
			if strings.HasPrefix(data, "ERROR:") {
				t.Error(data)
			}
		}, "")
	defer finishAgent(t, agent)
	su := &suAgent{agent: agent}
	test := func(input string, files Value, want string, attachments ...llm.ContentPart) {
		assert.This(agent_Input(th, su, []Value{SuStr(input), files})).Is(nil)
		assert.That(!th.ReturnThrow)
		var req llm.ChatRequest
		select {
		case req = <-requests:
		case <-time.After(5 * time.Second):
			t.Fatal("no request")
		}
		assert.This(len(req.Messages)).Is(1)
		assert.This(req.Messages[0].Role).Is("user")
		assert.This(req.Messages[0].Content).Is(want)
		if len(attachments) == 0 {
			assert.This(len(req.Messages[0].Parts)).Is(0)
		} else {
			parts := append([]llm.ContentPart{{Type: "text", Text: want}}, attachments...)
			assert.This(req.Messages[0].Parts).Is(parts)
		}
		finishAgent(t, agent)
	}
	pdfPart := llm.ContentPart{Type: "file", File: &llm.FileData{
		Filename: "document.pdf", Data: "data:application/pdf;base64," + base64.StdEncoding.EncodeToString([]byte(pdfData))}}
	firstPart := llm.ContentPart{Type: "image_url", ImageURL: &llm.ImageURL{
		URL: "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte(firstData))}}
	secondPart := llm.ContentPart{Type: "image_url", ImageURL: &llm.ImageURL{
		URL: "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte(secondData))}}
	text := func(name, data string) (Value, llm.ContentPart) {
		path := filepath.Join(dir, name)
		assert.This(os.WriteFile(path, []byte(data), 0600)).Is(nil)
		return SuStr(path), llm.ContentPart{Type: "text", Text: "Attached file: " + name + "\n\n" + data}
	}
	csv, csvPart := text("report.csv", "name,value\nalpha,1\n")
	log, logPart := text("application.log", "2026-11-13 INFO started\r\n")
	txt, txtPart := text("notes.txt", "plain UTF-8: \xc3\xa9 \xe4\xb8\xad\n")
	md, mdPart := text("README.md", "# Heading\n\n**markdown**\n")
	maxText, maxTextPart := text("maximum.txt", strings.Repeat(" ", 1_000_000))
	test("no files", SuObjectOf(), "no files")
	test("no files", EmptyStr, "no files")
	test("one file", SuStr(pdf), "one file\n\nAttached file: document.pdf", pdfPart)
	test("one file", SuObjectOf(SuStr(first)), "one file\n\nAttached file: first.png", firstPart)
	test("Compare first.png and second.png with document.pdf",
		SuObjectOf(SuStr(pdf), SuStr(first), SuStr(second)),
		"Compare first.png and second.png with document.pdf\n\nAttached files (in attachment order):\n1. document.pdf\n2. first.png\n3. second.png",
		pdfPart, firstPart, secondPart)
	test("", SuObjectOf(SuStr(first), SuStr(second)),
		"Attached files (in attachment order):\n1. first.png\n2. second.png", firstPart, secondPart)
	test("Read CSV", csv, "Read CSV\n\nAttached file: report.csv", csvPart)
	test("Read log", SuObjectOf(log), "Read log\n\nAttached file: application.log", logPart)
	test("Read text", txt, "Read text\n\nAttached file: notes.txt", txtPart)
	test("", md, "Attached file: README.md", mdPart)
	test("At text limit", maxText, "At text limit\n\nAttached file: maximum.txt", maxTextPart)
	test("Compare files", SuObjectOf(csv, SuStr(pdf), txt, SuStr(first), log, md),
		"Compare files\n\nAttached files (in attachment order):\n1. report.csv\n2. document.pdf\n3. notes.txt\n4. first.png\n5. application.log\n6. README.md",
		csvPart, pdfPart, txtPart, firstPart, logPart, mdPart)
}

// TestAgentSandbox checks that code run by an agent is sandboxed
// for as long as it runs, and that nothing else is.
func TestAgentSandbox(t *testing.T) {
	assert := assert.T(t)
	t.Chdir(t.TempDir()) // the sandbox root, and for conversation logs
	outside := filepath.Join(t.TempDir(), "outside.txt")
	write := "File('" + filepath.ToSlash(outside) + "', 'w') { it.Write('x') }"
	wait := func(ch chan struct{}, what string) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatal("timeout waiting for " + what)
		}
	}

	// AgentTestWait lets the test control when the agent's code continues
	running := make(chan struct{}, 1)
	resume := make(chan struct{}, 1)
	defer Global.TestDef("AgentTestWait", nil)
	Global.TestDef("AgentTestWait", &SuBuiltin0{Fn: func() Value {
		running <- struct{}{}
		<-resume
		return nil
	}})
	// AgentTestResult gets the outcome of the agent's code
	results := make(chan string, 1)
	defer Global.TestDef("AgentTestResult", nil)
	Global.TestDef("AgentTestResult", &SuBuiltin1{Fn: func(x Value) Value {
		results <- ToStr(x)
		return nil
	}, BuiltinParams: BuiltinParams{ParamSpec: ParamSpec1}})
	body := "AgentTestWait(); result = 'wrote'; " +
		"try " + write + " catch (e) { result = e }; AgentTestResult(result)"

	run := func(code string, stop func(agent *suAgent, complete chan struct{})) {
		t.Helper()
		args, err := json.Marshal(map[string]string{"code": code})
		assert.This(err).Is(nil)
		chunk, err := json.Marshal(map[string]any{"choices": []any{
			map[string]any{"delta": map[string]any{"tool_calls": []any{
				map[string]any{"id": "c1", "type": "function", "function": map[string]any{
					"name": "suneido_execute", "arguments": string(args)}}}}}}})
		assert.This(err).Is(nil)
		first := true
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			if first {
				first = false
				fmt.Fprintf(w, "data: %s\n\n", chunk)
			}
			fmt.Fprint(w, "data: [DONE]\n\n")
		}))
		defer server.Close()
		complete := make(chan struct{}, 1)
		callback := &SuBuiltinRaw{
			Fn: func(_ *Thread, _ *ArgSpec, args []Value) Value {
				if args[0].Equal(SuStr("complete")) {
					complete <- struct{}{}
				}
				return nil
			},
			BuiltinParams: BuiltinParams{ParamSpec: ParamSpecAt}}
		th := NewThread(nil, AllPerms)
		agent := AiAgent(th, []Value{SuStr(server.URL), EmptyStr, SuStr("model"),
			callback, EmptyStr}).(*suAgent)
		agent.agent.Input("go")
		wait(running, "the agent's code to start")

		// other threads are not sandboxed, even during a request
		assert.That(!sandboxed(th))
		compile.EvalString(th, write)
		assert.This(os.Remove(outside)).Is(nil)

		stop(agent, complete)
		resume <- struct{}{}
		select {
		case result := <-results:
			assert.That(strings.Contains(result, "absolute paths disabled in sandbox"))
		case <-time.After(5 * time.Second):
			t.Fatal("timeout waiting for the agent's code")
		}
		_, err = os.Stat(outside)
		assert.That(os.IsNotExist(err))
		finishAgent(t, agent.agent)
	}
	run(body, func(*suAgent, chan struct{}) {})
	run(body, func(agent *suAgent, _ chan struct{}) { agent_Interrupt(agent) })
	run(body, func(agent *suAgent, _ chan struct{}) { agent_Close(agent) })
	// a thread that is still running after the request is finished
	run("Thread({ "+body+" })", func(agent *suAgent, complete chan struct{}) {
		wait(complete, "the request to complete")
		finishAgent(t, agent.agent)
	})
}

// TestAgentClose checks that the callback can still use the database
// when it's called after Close, and that its connection is closed after that.
func TestAgentClose(t *testing.T) {
	assert := assert.T(t)
	t.Chdir(t.TempDir()) // for conversation logs
	started := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body) // required to detect disconnect
		started <- struct{}{}
		<-r.Context().Done()
	}))
	defer server.Close()
	db := closeDbms{open: new(atomic.Int32)}
	th := &Thread{}
	th.SetDbms(db)
	calls := make(chan string, 10)
	callback := &SuBuiltinRaw{
		Fn: func(th *Thread, _ *ArgSpec, args []Value) Value {
			th.Dbms().(closeDbms).use()
			calls <- ToStr(args[0]) + " " + ToStr(args[1])
			return nil
		},
		BuiltinParams: BuiltinParams{ParamSpec: ParamSpecAt}}
	// next has a timeout because if the callback fails it doesn't send
	next := func() string {
		t.Helper()
		select {
		case s := <-calls:
			return s
		case <-time.After(5 * time.Second):
			t.Fatal("callback was not called, or failed (see log)")
			return ""
		}
	}
	newAgent := func() *suAgent {
		a := AiAgent(th, []Value{SuStr(server.URL), EmptyStr, SuStr("model"),
			callback, EmptyStr}).(*suAgent)
		assert.This(next()).Is("model ")
		return a
	}
	base := db.open.Load()

	// no request in progress, closes immediately
	a := newAgent()
	agentConns := db.open.Load() - base
	agent_Close(a)
	assert.This(db.open.Load() - base).Is(agentConns - 1)

	// request in progress
	base = db.open.Load()
	a = newAgent()
	agent_Input(th, a, []Value{SuStr("hello"), SuObjectOf()})
	assert.This(next()).Is("effort default")
	<-started
	agent_Close(a)
	assert.That(strings.HasPrefix(next(), "output ERROR:"))
	assert.This(next()).Is("complete ")
	finishAgent(t, a.agent)
	for range 500 { // closed slightly after the request ends
		if db.open.Load()-base == agentConns-1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	assert.This(db.open.Load() - base).Is(agentConns - 1)
}

// closeDbms counts the open connections.
// Like DbmsClient it can't be used after it is closed.
type closeDbms struct {
	IDbms
	open   *atomic.Int32
	closed *atomic.Bool
}

func (d closeDbms) New() IDbms {
	d.open.Add(1)
	return closeDbms{open: d.open, closed: new(atomic.Bool)}
}

func (d closeDbms) CloseConn() {
	d.open.Add(-1)
	d.closed.Store(true)
}

func (d closeDbms) use() {
	if d.closed != nil && d.closed.Load() {
		panic("use of closed connection")
	}
}

// TestAgentCallbackError checks that errors in the callback are logged
// and the request continues.
func TestAgentCallbackError(t *testing.T) {
	assert := assert.T(t)
	t.Chdir(t.TempDir()) // for conversation logs
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"reply\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	var logged strings.Builder
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	complete := make(chan struct{}, 1)
	defer Global.TestDef("AgentTestComplete", nil)
	Global.TestDef("AgentTestComplete", &SuBuiltin0{Fn: func() Value {
		complete <- struct{}{}
		return nil
	}})
	th := &Thread{}
	callback := compile.Constant(`function (what, data) {
		if what is 'complete'
			AgentTestComplete()
		if what is 'output'
			throw "bad " $ data
		}`)
	a := AiAgent(th, []Value{SuStr(server.URL), EmptyStr, SuStr("model"),
		callback, EmptyStr}).(*suAgent)
	defer agent_Close(a)
	agent_Input(th, a, []Value{SuStr("hello"), SuObjectOf()})
	select {
	case <-complete:
	case <-time.After(5 * time.Second):
		t.Fatal("request did not complete")
	}
	finishAgent(t, a.agent)
	assert.That(strings.Contains(logged.String(),
		`uncaught in AiAgent callback: "bad reply"`))
}
