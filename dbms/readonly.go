// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package dbms

import (
	. "github.com/apmckinlay/gsuneido/core"
)

// DbmsReadOnly wraps another IDbms and refuses anything that could change
// the database or the session: update transactions, schema changes,
// ServerEval on a client (except for readOnlyExec), Dump and Load (via Exec),
// Kill, trigger enable/disable, library Use/Unuse, and Auth.
// Reads are passed through.
//
// It works the same standalone or client, unlike Perms which the client
// does not enforce. It is meant to stop accidental damage, for example
// from code run by the AI agent's execute tool, not a determined attack.
//
// A client session is also made read-only on the server,
// for code that runs there e.g. functions, rules, and triggers.
type DbmsReadOnly struct {
	IDbms
}

var _ IDbms = (*DbmsReadOnly)(nil)

// ReadOnly returns a read-only wrapper around dbms (nil stays nil).
// For a client, it permanently makes the session read-only on the server
// so it should be a new session, not one that is shared.
func ReadOnly(dbms IDbms) IDbms {
	if dbms == nil {
		return nil
	}
	if ro, ok := dbms.(*DbmsReadOnly); ok {
		return ro
	}
	if ms, ok := dbms.(*muxSession); ok {
		ms.limit(false, true)
	}
	return &DbmsReadOnly{IDbms: dbms}
}

func readOnlyPanic(op string) {
	panic(op + " not allowed (read-only)")
}

// New wraps the new IDbms so threads started from this one stay read-only
func (ro *DbmsReadOnly) New() IDbms {
	return &DbmsReadOnly{IDbms: ro.IDbms.New()}
}

func (ro *DbmsReadOnly) Transaction(update bool, perms *Perms) ITran {
	if update {
		readOnlyPanic("update transaction")
	}
	return ro.IDbms.Transaction(false, perms)
}

func (*DbmsReadOnly) Admin(string, *Sviews, *Perms) {
	readOnlyPanic("database schema change")
}

func (*DbmsReadOnly) Auth(*Thread, Value) bool {
	readOnlyPanic("Auth")
	return false
}

// readOnlyExec is the functions that a read-only client can run on the server.
// The session is also read-only on the server (see cmdLimit)
// but other changes are not prevented so these must not make any.
var readOnlyExec = map[string]bool{
	// builtin
	"Database.Schema":     true,
	"ExePath":             true,
	"GetCurrentDirectory": true,
	"MemoryArena":         true,
	"OSName":              true,
	// stdlib
	"ExeDir":               true,
	"QueryAll":             true,
	"QueryHistory.Collect": true,
}

// Exec is used by ServerEval and by Database.Dump and Load when client-server
// (and standalone, since DbmsReadOnly is not a *DbmsLocal).
// FormatQuery and Database.Corrupted? also come here, for the same reason,
// but they only inspect so they are allowed.
//
// Standalone, other functions are allowed because they run on this thread,
// which has the read-only dbms, so they still can't make changes.
func (ro *DbmsReadOnly) Exec(th *Thread, v Value) Value {
	name := ""
	c, ok := v.ToContainer()
	if ok && c.ListSize() > 0 {
		name, _ = c.ListGet(0).AsStr()
	}
	switch name {
	case "FormatQuery", "Database.Corrupted?":
		return ro.inspect(th, name, c)
	case "Database.Dump", "Database.Load":
		// must not get to local.Exec, it would recurse infinitely, see inspect
		readOnlyPanic(name)
	}
	if _, ok := ro.IDbms.(*DbmsLocal); ok || readOnlyExec[name] {
		return ro.IDbms.Exec(th, v)
	}
	panic("ServerEval(" + name + ") not allowed (read-only)" +
		" because it runs on the server, where it could make changes")
}

func (ro *DbmsReadOnly) inspect(th *Thread, name string, args Container) Value {
	local, ok := ro.IDbms.(*DbmsLocal)
	if !ok {
		return ro.IDbms.Exec(th, args)
	}
	// Don't use local.Exec, it would call the builtin,
	// which would call our Exec again, recursing infinitely.
	if name == "FormatQuery" {
		return StrVal(local.FormatQuery(ToStr(args.ListGet(1)), th.Perms()))
	}
	return SuBool(local.Corrupted())
}

func (*DbmsReadOnly) Kill(string) int {
	readOnlyPanic("Kill")
	return 0
}

func (*DbmsReadOnly) DisableTrigger(string) {
	readOnlyPanic("DoWithoutTriggers")
}

func (*DbmsReadOnly) EnableTrigger(string) {
	readOnlyPanic("DoWithoutTriggers")
}

func (*DbmsReadOnly) Use(string) bool {
	readOnlyPanic("Use")
	return false
}

func (*DbmsReadOnly) Unuse(string) bool {
	readOnlyPanic("Unuse")
	return false
}
