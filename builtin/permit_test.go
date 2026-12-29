// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"testing"
	"time"

	"github.com/apmckinlay/gsuneido/compile"
	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/dbms"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestPermitAuthOnly(t *testing.T) {
	th := &Thread{}
	effective := &Perms{}
	test := func(source, message string) {
		t.Helper()
		fn := compile.Constant("function () { " + source + " }")
		assert.T(t).This(func() { th.Call(fn) }).Panics(message)
		th.Reset()
	}
	th.SetPerms(effective)
	test("Permit.Table('private', 'write')", "Permit.Table can only be called from Auth")
	test("Permit.Schema('update')", "Permit.Schema can only be called from Auth")
	test("Permit.ServerEval('Private')", "Permit.ServerEval can only be called from Auth")
	th.SetPerms(AllPerms)
	test("Permit.Table('private', 'write')", "Permit.Table can only be called from Auth")
	test("Permit.Schema('update')", "Permit.Schema can only be called from Auth")
	test("Permit.ServerEval('Private')", "Permit.ServerEval can only be called from Auth")

	th.SetPerms(effective)
	builder := &Perms{}
	th.SetNewPerms(builder)
	th.Call(compile.Constant(`function () {
		Permit.Table('private', 'read')
		Permit.Schema('create')
		Permit.ServerEval('Private')
		}`))
	assert := assert.T(t)
	assert.True(builder.TableActAllowed("private", PermRead))
	assert.True(builder.SchemaActAllowed(PermCreate))
	assert.True(builder.ServerEvalAllowed("Private"))
	assert.False(effective.TableActAllowed("private", PermRead))
	assert.False(effective.SchemaActAllowed(PermCreate))
	assert.False(effective.ServerEvalAllowed("Private"))
}

func TestPermitGetSet(t *testing.T) {
	assert := assert.T(t)

	th := &Thread{}
	effective := &Perms{}
	th.SetPerms(effective)

	// Get returns the current permissions
	get := compile.Constant(`function () { return Permit.Get() }`)
	assert.That(th.Call(get).(suPerms).perms == effective)

	// Set can only be called from Auth
	set := compile.Constant(`function (p) { Permit.Set(p) }`)
	th.SetNewPerms(nil)
	assert.This(func() { th.Call(set, suPerms{perms: effective}) }).
		Panics("Permit.Set can only be called from Auth")
	th.Reset()

	// Set from Auth replaces the current and new permissions
	target := &Perms{}
	target.AddTable("private", "write")
	th.SetPerms(effective)
	th.SetNewPerms(&Perms{})
	th.Call(set, suPerms{perms: target})
	assert.That(th.Perms() == th.NewPerms())
	assert.True(th.Perms().TableActAllowed("private", PermWrite))

	// Set makes a copy, so further changes don't affect the original
	assert.That(th.Perms() != target)
	th.Call(compile.Constant(`function () {
		Permit.ServerEval('Extra')
		Permit.Table('private', '')
		Permit.Schema('update')
		}`))
	assert.True(th.Perms().ServerEvalAllowed("Extra"))
	assert.False(th.Perms().TableActAllowed("private", PermRead))
	assert.True(th.Perms().SchemaActAllowed(PermUpdate))
	assert.False(target.ServerEvalAllowed("Extra"))
	assert.True(target.TableActAllowed("private", PermWrite))
	assert.False(target.SchemaActAllowed(PermCreate))
}

// TestPermitGetServerEval checks that permissions saved inside ServerEval
// e.g. by Auth.Token, are the caller's, although the function has AllPerms
func TestPermitGetServerEval(t *testing.T) {
	assert := assert.T(t)
	defer Global.UnloadAll()
	Global.TestDef("Token", compile.Constant(`function () { return Permit.Get() }`))
	Global.TestDef("Nested", compile.Constant(
		`function () { return ServerEval('Token') }`))
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	th := &Thread{}
	th.SetDbms(dbms.NewDbmsLocal(db))
	user := &Perms{}
	user.AddServerEval("Token")
	user.AddServerEval("Nested")
	th.SetPerms(user)
	for _, name := range []string{"Token", "Nested"} {
		fn := compile.Constant("function () { return ServerEval('" + name + "') }")
		assert.That(th.Call(fn).(suPerms).perms == user)
		assert.That(th.Perms() == user)
	}
	// permissions are restored after an error
	Global.TestDef("Token", compile.Constant(
		`function () { Permit.All() }`))
	fn := compile.Constant("function () { return ServerEval('Token') }")
	assert.This(func() { th.Call(fn) }).Panics("Permit.All can only be called from Auth")
	assert.That(th.Perms() == user)
	assert.That(th.GrantedPerms() == user)
}

// TestPermitGetTrigger checks that permissions saved inside a trigger
// are the invoking session's, although triggers run with AllPerms
func TestPermitGetTrigger(t *testing.T) {
	assert := assert.T(t)
	th := permsTestSetup(t)
	user := th.Perms()
	user.AddServerEval("Insert")
	defer Global.UnloadAll()
	Global.TestDef("Token", compile.Constant(`function () { return Permit.Get() }`))
	Global.TestDef("Insert", compile.Constant(`function (id) {
		Transaction(update:) {|t|
			t.QueryDo('insert {id: ' $ id $ '} into builtin_perm_public')
			}
		}`))
	// triggers use the global Suneido object
	key := SuStr("permit_test")
	defer Suneido.Delete(th, key)
	test := func(trigger, call string) {
		t.Helper()
		Suneido.Delete(th, key)
		Global.TestDef("Trigger_builtin_perm_public", compile.Constant(
			"function (t, oldrec, newrec) { Suneido.permit_test = "+trigger+" }"))
		th.Call(compile.Constant("function () { " + call + " }"))
		saved := Suneido.Get(th, key)
		assert.That(saved.(suPerms).perms == user)
		assert.That(th.Perms() == user)
		assert.That(th.GrantedPerms() == user)
	}
	test("Permit.Get()", "Insert(2)")
	test("ServerEval('Token')", "Insert(3)")
	test("Permit.Get()", "ServerEval('Insert', 4)")

	// permissions are restored after an error
	Global.TestDef("Trigger_builtin_perm_public", compile.Constant(
		"function (t, oldrec, newrec) { throw 'trigger failed' }"))
	fn := compile.Constant("function () { Insert(5) }")
	assert.This(func() { th.Call(fn) }).Panics("trigger failed")
	assert.That(th.Perms() == user)
	assert.That(th.GrantedPerms() == user)
	th.Reset()
}
