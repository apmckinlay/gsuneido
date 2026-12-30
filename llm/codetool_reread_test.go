// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package llm

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/dbms"
	"github.com/apmckinlay/gsuneido/util/assert"
)

// The code tools read the record, wait for approval, then update it.
// If the record changes while waiting (e.g. the user edits it in the IDE)
// the tool must not save, and the user's change must be kept.
func TestCodeToolsChangedDuringApproval(t *testing.T) {
	testChangedDuringApproval(t,
		func(d *dbms.DbmsLocal) (core.IDbms, func()) { return d, func() {} })
}

// testChangedDuringApproval runs the tools on the result of connect,
// which also returns a cleanup function.
// The user's changes are always made locally.
func testChangedDuringApproval(t *testing.T,
	connect func(*dbms.DbmsLocal) (core.IDbms, func())) {
	t.Helper()
	db := db19.CreateDb(stor.HeapStor(8192))
	db.CheckerSync()
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	dbmsLocal := dbms.NewDbmsLocal(db)
	dbmsLocal.AdminTest("create stdlib (name, text, path, lib_before_text, lib_before_path, lib_modified, lib_committed, group, num, parent) key(num) key(name, group) index(text)")
	toolDbms, cleanup := connect(dbmsLocal)
	defer cleanup()

	action := func(act string) {
		t.Helper()
		th := core.NewThread(dbmsLocal, nil)
		defer th.Close()
		tran := dbmsLocal.Transaction(true, core.AllPerms)
		tran.Action(th, act)
		assert.T(t).This(tran.Complete()).Is("")
	}
	text := func(where string) string {
		t.Helper()
		th := core.NewThread(dbmsLocal, nil)
		defer th.Close()
		tran := dbmsLocal.Transaction(false, core.AllPerms)
		defer tran.Complete()
		q := tran.Query(&core.Thread{}, "stdlib where "+where, nil)
		hdr := q.Header()
		row, _, _ := q.Get(th, core.Next)
		if row.Eof() {
			return "<none>"
		}
		return core.ToStr(row.GetVal(hdr, "text", th, core.NewSuTran(tran, false)))
	}
	userEdit := func(act string) context.Context {
		return context.WithValue(testToolContext(toolDbms), approvalFnKey{},
			func(before, after string) (bool, error) {
				action(act) // the user changes the record while we wait
				return true, nil
			})
	}
	changed := func(err error) bool {
		return err != nil && strings.Contains(err.Error(), "changed since it was read")
	}

	action("insert { name: 'Foo', text: 'function()\n\t{\n\treturn 1\n\t}', group: -1, num: 1, parent: 0 } into stdlib")

	// edit
	ctx := userEdit("update stdlib where name = 'Foo' set text = 'function() { return 99 }'")
	_, err := editCodeTool(ctx, "stdlib", "Foo", "replace_lines", 3, 1, "\treturn 2")
	assert.T(t).That(changed(err))
	assert.T(t).This(text("name = 'Foo' and group = -1")).Is("function() { return 99 }")

	// delete
	ctx = userEdit("update stdlib where name = 'Foo' set text = 'function() { return 100 }'")
	_, err = deleteCodeTool(ctx, "stdlib", "Foo")
	assert.T(t).That(changed(err))
	assert.T(t).This(text("name = 'Foo' and group = -1")).Is("function() { return 100 }")

	// create (restoring a soft-deleted record)
	action("insert { name: 'Bar', text: 'function(){}', lib_committed: #20240203, group: -2, num: 2, parent: 0 } into stdlib")
	ctx = userEdit("update stdlib where name = 'Bar' set group = -1, text = 'function() { return 101 }'")
	_, err = createCodeTool(ctx, "stdlib", "", "Bar", "function() { return 1 }")
	assert.T(t).That(changed(err))
	assert.T(t).This(text("name = 'Bar' and group = -1")).Is("function() { return 101 }")

	// the record is deleted while waiting
	ctx = userEdit("delete stdlib where name = 'Foo'")
	_, err = editCodeTool(ctx, "stdlib", "Foo", "replace_lines", 1, 1, "function() { return 3 }")
	assert.T(t).That(changed(err))
	assert.T(t).This(text("name = 'Foo'")).Is("<none>")

	// the field layout changes while waiting, but not the record's values.
	// Re-adding a dropped column puts it in a new slot.
	alter := context.WithValue(testToolContext(toolDbms), approvalFnKey{},
		func(before, after string) (bool, error) {
			dbmsLocal.AdminTest("alter stdlib drop (lib_before_text)")
			dbmsLocal.AdminTest("alter stdlib create (lib_before_text)")
			return true, nil
		})
	layoutChanged := func(err error) {
		t.Helper()
		assert.T(t).That(err != nil &&
			strings.Contains(err.Error(), "fields of stdlib were changed"))
	}
	action("insert { name: 'Baz', text: 'function(){}', lib_committed: #20240203, group: -2, num: 3, parent: 0 } into stdlib")
	_, err = editCodeTool(alter, "stdlib", "Bar", "replace_lines", 1, 1, "function() { return 5 }")
	layoutChanged(err)
	_, err = deleteCodeTool(alter, "stdlib", "Bar")
	layoutChanged(err)
	_, err = createCodeTool(alter, "stdlib", "", "Baz", "function() { return 1 }")
	layoutChanged(err)
	assert.T(t).This(text("name = 'Bar' and group = -1")).Is("function() { return 101 }")
	assert.T(t).This(text("name = 'Baz' and group = -2")).Is("function(){}")

	// a column is dropped while waiting, and there is a rule with its name.
	// The rule should not be run.
	ruleCalled := false
	prevRule := core.Global.GetIfPresent("Rule_lib_before_path")
	defer core.Global.TestDef("Rule_lib_before_path", prevRule)
	core.Global.TestDef("Rule_lib_before_path", &core.SuBuiltinRaw{
		Fn: func(*core.Thread, *core.ArgSpec, []core.Value) core.Value {
			ruleCalled = true
			return core.EmptyStr
		},
		ParamSpec: core.ParamSpec0})
	drop := context.WithValue(testToolContext(toolDbms), approvalFnKey{},
		func(before, after string) (bool, error) {
			dbmsLocal.AdminTest("alter stdlib drop (lib_before_path)")
			return true, nil
		})
	_, err = editCodeTool(drop, "stdlib", "Bar", "replace_lines", 1, 1, "function() { return 5 }")
	layoutChanged(err)
	assert.T(t).That(!ruleCalled)
	dbmsLocal.AdminTest("alter stdlib create (lib_before_path)")

	// the library is renamed while waiting, so the tools panic.
	// The transaction should not be left open.
	rename := context.WithValue(testToolContext(toolDbms), approvalFnKey{},
		func(before, after string) (bool, error) {
			dbmsLocal.AdminTest("rename stdlib to stdlib2")
			return true, nil
		})
	renamed := func(fn func()) {
		t.Helper()
		assert.T(t).This(fn).Panics("nonexistent table")
		assert.T(t).This(dbmsLocal.Transactions().Size()).Is(0)
		dbmsLocal.AdminTest("rename stdlib2 to stdlib")
	}
	renamed(func() {
		editCodeTool(rename, "stdlib", "Bar", "replace_lines", 1, 1, "function() { return 5 }")
	})
	renamed(func() { deleteCodeTool(rename, "stdlib", "Bar") })
	renamed(func() { // restore
		createCodeTool(rename, "stdlib", "", "Baz", "function() { return 1 }")
	})
	renamed(func() { // new
		createCodeTool(rename, "stdlib", "", "New", "function() { return 1 }")
	})
	renamed(func() { // new, with path
		createCodeTool(rename, "stdlib", "Folder", "New", "function() { return 1 }")
	})

	// and with no change while waiting, it still saves
	ctx = context.WithValue(testToolContext(toolDbms), approvalFnKey{},
		func(before, after string) (bool, error) { return true, nil })
	_, err = editCodeTool(ctx, "stdlib", "Bar", "replace_lines", 1, 1, "function() { return 4 }")
	assert.T(t).This(err).Is(nil)
	assert.T(t).This(text("name = 'Bar' and group = -1")).Is("function() { return 4 }\r\n")
	// lib_before_text is saved in its current slot
	assert.T(t).This(text("name = 'Bar' and lib_before_text = 'function() { return 101 }'")).
		Is("function() { return 4 }\r\n")

	assert.T(t).This(dbmsLocal.Transactions().Size()).Is(0)
	db.MustCheck()
}
