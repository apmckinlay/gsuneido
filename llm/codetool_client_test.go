// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

//go:build !gui

package llm

import (
	"testing"

	"github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/dbms"
	"github.com/apmckinlay/gsuneido/options"
)

// Client-server differs from local because the server discards
// a transaction's queries when it ends, so closing one after that is an error.
func TestCodeToolsChangedDuringApprovalClient(t *testing.T) {
	prevDate := options.BuiltDate
	options.BuiltDate = "Dec 29 2020 12:34" // for the connection hello
	defer func() { options.BuiltDate = prevDate }()
	prevAuth := core.Global.GetIfPresent("Auth")
	defer core.Global.TestDef("Auth", prevAuth)
	core.Global.TestDef("Auth", &core.SuBuiltinRaw{
		Fn: func(th *core.Thread, _ *core.ArgSpec, _ []core.Value) core.Value {
			th.NewPerms().AddTable("stdlib", "write")
			return core.True
		},
		ParamSpec: core.ParamSpecAt})
	testChangedDuringApproval(t, dbms.TestClient)
}
