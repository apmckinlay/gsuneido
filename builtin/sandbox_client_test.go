// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

//go:build !gui

package builtin

import (
	"os"
	"testing"
	"time"

	"github.com/apmckinlay/gsuneido/compile"
	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/dbms"
	"github.com/apmckinlay/gsuneido/options"
	"github.com/apmckinlay/gsuneido/util/assert"
)

// TestSandboxServer checks that the sandbox and read-only on a client thread
// also apply to the code it runs on the server
func TestSandboxServer(t *testing.T) {
	assert := assert.T(t)
	prevDate := options.BuiltDate
	options.BuiltDate = "Dec 29 2020 12:34"
	defer func() { options.BuiltDate = prevDate }()
	defer Global.UnloadAll()
	Global.TestDef("Auth", &SuBuiltinRaw{
		Fn: func(th *Thread, _ *ArgSpec, _ []Value) Value {
			p := th.NewPerms()
			p.AddTable("*", "write")
			p.SetSchema("update")
			p.AddServerEval("*")
			return True
		},
		ParamSpec: ParamSpecAt})

	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	local := dbms.NewDbmsLocal(db)
	local.AdminTest("create tmp (k, Srvread) key(k)")
	local.AdminTest("create trg (k) key(k)")
	local.AdminTest("create log (k) key(k)")
	tran := local.Transaction(true, AllPerms)
	tran.Action(NewThread(local, AllPerms), "insert { k: 1 } into tmp")
	assert.This(tran.Complete()).Is("")

	// the server and the client's sandbox have the same directory,
	// but it is only accessible from the client
	root := t.TempDir()
	t.Chdir(root)
	assert.This(os.WriteFile("in.txt", []byte("data"), 0600)).Is(nil)
	def := func(name, src string) {
		Global.TestDef(name, compile.Constant(src))
	}
	def("SrvRead", "function (@unused) { File('in.txt') {|f| return f.Read() } }")
	def("Rule_srvread", "function () { return SrvRead() }")
	def("Trigger_trg", "function (@unused) { SrvRead() }")
	def("SrvThread", `function (@unused) {
		Thread()
			{
			try
				x = SrvRead()
			catch (e)
				x = e
			Suneido.srvThread = Object(x)
			}
		for ..200
			{
			if Suneido.Member?('srvThread')
				return Suneido.Extract('srvThread')[0]
			Thread.Sleep(10)
			}
		return 'timeout'
		}`)
	def("SrvUpdate", `function (@unused) {
		Transaction(update:) {|t| t.QueryDo('delete log') }
		return 1
		}`)
	def("SrvAdmin", `function (@unused) {
		Database('ensure newtbl (k) key(k)')
		return 1
		}`)

	client, cleanup := dbms.TestClient(local)
	defer cleanup()
	eval := func(th *Thread, src string) string {
		return ToStrOrString(compile.EvalString(th,
			"function () { "+src+" }()"))
	}
	serverEval := func(src string) string {
		def("SrvEval", "function (@unused) { return "+src+" }")
		return "return ServerEval('SrvEval')"
	}
	query := func(where string) string {
		return "return QueryFirst('tmp where " + where + " sort k').k"
	}

	normal := ThreadContext{Dbms: client}.NewThread()
	defer normal.Close()
	// like llm.NewToolClient and readOnlyToolThread
	update := ThreadContext{Dbms: client, Sandbox: root}.NewThread()
	defer update.Close()
	dbms.SandboxServer(update.Dbms())
	readonly := update.NewChild()
	defer readonly.Close()
	readonly.SetDbms(dbms.ReadOnly(readonly.Dbms()))

	readFile := "File('in.txt') {|f| return f.Read() }"
	// interleaved because server workers are reused
	for range 3 {
		assert.This(eval(normal, readFile)).Is("data")
		assert.This(eval(normal, "return ServerEval('SrvRead')")).Is("data")
		assert.This(eval(normal, "return ServerEval('SrvThread')")).Is("data")
		assert.This(eval(normal, query(`srvread is "data"`))).Is("1")

		// the client's own sandbox is unchanged
		for _, th := range []*Thread{update, readonly} {
			assert.This(eval(th, readFile)).Is("data")
			for _, where := range []string{`srvread is 1`, `SrvRead() is 1`} {
				assert.This(func() { eval(th, query(where)) }).
					Panics("sandbox: File disabled on the server")
			}
		}
		assert.This(func() { eval(update, "return ServerEval('SrvRead')") }).
			Panics("sandbox: File disabled on the server")
		assert.This(eval(update, "return ServerEval('SrvThread')")).
			Like("sandbox: File disabled on the server")
	}

	// no access to files, even inside the client's sandbox
	for _, src := range []string{
		"File('out.txt', 'w')",
		"FileExists?('in.txt')",
		"DirExists?('.')",
		"FileSize('in.txt')",
		"Dir('*')",
		"CreateDir('sub')",
		"EnsureDir('sub')",
		"MoveFile('in.txt', 'out.txt')",
		"CopyFile('in.txt', 'out.txt', false)",
		"DeleteFileApi('in.txt')",
		"DeleteDir('sub')",
		"GetTempFileName('.', 'x')",
		"OpenPGP.SymmetricEncrypt('pass', 'in.txt', 'out.txt')",
	} {
		assert.Msg(src).This(func() { eval(update, serverEval(src)) }).
			Panics("disabled on the server")
	}
	for _, src := range []string{
		"System('echo hello')",
		"Database.Dump('tmp')",
	} {
		assert.Msg(src).This(func() { eval(update, serverEval(src)) }).
			Panics("sandbox: ")
	}
	insert := "Transaction(update:) {|t| t.QueryDo('insert { k: 1 } into trg') }"
	assert.This(func() { eval(update, insert) }).
		Panics("sandbox: File disabled on the server")
	files, err := os.ReadDir(".")
	assert.This(err).Is(nil)
	assert.This(len(files)).Is(1)

	// database changes on the server are refused only if read-only
	assert.This(func() { eval(readonly, query("SrvUpdate() is 1")) }).
		Panics("update transaction not allowed (read-only)")
	assert.This(func() { eval(readonly, query("SrvAdmin() is 1")) }).
		Panics("database schema change not allowed (read-only)")
	assert.This(local.Schema("newtbl")).Is("")
	assert.This(eval(update, "return ServerEval('SrvUpdate')")).Is("1")
	assert.This(eval(update, "return ServerEval('SrvAdmin')")).Is("1")
	assert.This(local.Schema("newtbl")).Is("newtbl (k) key(k)")
}
