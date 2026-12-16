// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package db19

import (
	"sync"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
)

type triggers struct {
	disabled map[string]int
	lock     sync.Mutex
}

// MakeSuTran is injected by dbms to avoid import cycle
var MakeSuTran func(tran *UpdateTran) *SuTran

func (t *triggers) DisableTrigger(table string) {
	t.lock.Lock()
	defer t.lock.Unlock()
	if t.disabled == nil {
		t.disabled = make(map[string]int)
	}
	t.disabled[table]++
}

func (t *triggers) EnableTrigger(table string) {
	t.lock.Lock()
	defer t.lock.Unlock()
	t.disabled[table]--
	assert.That(t.disabled[table] >= 0)
}

func (t *triggers) enabled(table string) bool {
	t.lock.Lock()
	defer t.lock.Unlock()
	return t.disabled[table] == 0
}

func (t *triggers) CallTrigger(th *Thread, tran *UpdateTran, table string,
	oldrec, newrec Record) {
	// check for a trigger before building the arguments
	// since most tables don't have one
	if !t.enabled(table) {
		return
	}
	name := "Trigger_" + table
	fn := Global.FindName(th, name)
	if fn == nil {
		return
	}
	sutran := MakeSuTran(tran)
	hdr := SimpleHeader(tran.GetSchema(table).Columns)
	callTrigger(th, fn, name, sutran,
		suRec(oldrec, hdr, sutran), suRec(newrec, hdr, sutran))
}

func suRec(rec Record, hdr *Header, tran *SuTran) Value {
	if rec == "" {
		return False
	}
	return SuRecordFromRow(NewRow(rec), hdr, "", tran, 0)
}

func callTrigger(th *Thread, fn Value, name string, tran *SuTran,
	oldrec, newrec Value) {
	// run trigger with all permissions
	perms := th.SetPerms(AllPerms)
	newPerms := th.SetNewPerms(nil)
	trPerms := tran.SetPerms(AllPerms)
	defer func() {
		tran.SetPerms(trPerms)
		th.SetPerms(perms)
		th.SetNewPerms(newPerms)
		if e := recover(); e != nil {
			WrapPanic(th, e, name)
		}
	}()
	th.Call(fn, tran, oldrec, newrec)
}
