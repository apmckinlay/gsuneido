// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

//go:build !gui

package llm

import (
	"context"
	"testing"
	"time"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/dbms"
	"github.com/apmckinlay/gsuneido/options"
	"github.com/apmckinlay/gsuneido/util/assert"
)

// TestToolClientServer checks that tool threads are also limited on the server
func TestToolClientServer(t *testing.T) {
	assert := assert.T(t)
	prevDate := options.BuiltDate
	options.BuiltDate = "Dec 29 2020 12:34"
	defer func() { options.BuiltDate = prevDate }()
	defer Global.UnloadAll()
	def := func(name string, fn func(th *Thread)) {
		Global.TestDef(name, &SuBuiltinRaw{
			Fn: func(th *Thread, _ *ArgSpec, _ []Value) Value {
				fn(th)
				return True
			},
			ParamSpec: ParamSpecAt})
	}
	def("Auth", func(th *Thread) { th.NewPerms().AddTable("*", "write") })
	// SrvProbe is run on the server, by the query
	var sandbox string
	var readOnly bool
	def("SrvProbe", func(th *Thread) {
		sandbox = th.Sandbox()
		_, readOnly = th.Dbms().(*dbms.DbmsReadOnly)
	})

	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	client, cleanup := dbms.TestClient(dbms.NewDbmsLocal(db))
	defer cleanup()

	check := func(th *Thread, wantSandbox string, wantReadOnly bool) {
		t.Helper()
		sandbox, readOnly = "not run", false
		th.Dbms().Get(th,
			SuObjectOf(SuStr("tables where SrvProbe() is true sort table")), Next)
		assert.This(sandbox).Is(wantSandbox)
		assert.This(readOnly).Is(wantReadOnly)
	}
	sessions := func() int {
		return ToContainer(client.Connections()).ListSize()
	}
	test := func(root, want string) {
		t.Helper()
		before := sessions()
		parent := NewThread(client, AllPerms)
		tc, err := NewToolClient(parent, root)
		assert.This(err).Is(nil)
		assert.Msg("NewToolClient sessions").This(sessions()).Is(before)
		ctx := context.WithValue(context.Background(), toolThreadKey{}, tc.thread)
		th := toolThread(ctx)
		ro := readOnlyToolThread(ctx)
		child := ro.NewChild()
		check(th, want, false)
		check(ro, want, true)
		check(child, want, true)
		check(parent, "", false)
		assert.This(sessions()).Is(before + 3)
		child.Close()
		ro.Close()
		th.Close()
		for range 100 { // the server does not reply to EndSession
			if sessions() == before {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		assert.Msg("closed sessions").This(sessions()).Is(before)
	}
	test("", "")
	test(t.TempDir(), NoFiles)
}
