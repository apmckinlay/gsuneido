// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package dbms

import (
	"testing"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestReadOnly(t *testing.T) {
	assert := assert.T(t)
	db := db19.CreateDb(stor.HeapStor(8192))
	defer db.Close()
	local := NewDbmsLocal(db)
	local.AdminTest("create tmp (k) key(k)")
	assert.This(ReadOnly(nil)).Is(nil)
	ro := ReadOnly(local)
	assert.This(ReadOnly(ro)).Is(ro)
	_, ok := ro.New().(*DbmsReadOnly)
	assert.That(ok)

	th := NewThread(ro, AllPerms)
	tran := ro.Transaction(false, AllPerms)
	q := tran.Query(th, "tmp", nil)
	row, _, _ := q.Get(th, Next)
	assert.That(row.Eof())
	q.Close()
	assert.This(tran.Complete()).Is("")

	refused := func(f func()) {
		t.Helper()
		assert.This(f).Panics("not allowed (read-only)")
	}
	refused(func() { ro.Transaction(true, AllPerms) })
	refused(func() { ro.Admin("destroy tmp", nil, AllPerms) })
	refused(func() { ro.Exec(th, SuObjectOf(SuStr("Database.Dump"))) })
	refused(func() { ro.Exec(th, SuObjectOf(SuStr("Database.Load"))) })
	refused(func() { ro.Auth(th, &SuObject{}) })
	refused(func() { ro.Kill("x") })
	refused(func() { ro.DisableTrigger("tmp") })
	refused(func() { ro.EnableTrigger("tmp") })
	refused(func() { ro.Use("mylib") })
	refused(func() { ro.Unuse("mylib") })
	assert.This(local.Schema("tmp")).Is("tmp (k) key(k)")
}

// execRecorder stands in for a client dbms, where inspection requires Exec
type execRecorder struct {
	IDbms
	calls int
}

func (er *execRecorder) Exec(*Thread, Value) Value {
	er.calls++
	return True
}

func TestReadOnlyExec(t *testing.T) {
	assert := assert.T(t)
	er := &execRecorder{}
	ro := ReadOnly(er)
	assert.This(ro.Exec(nil, SuObjectOf(SuStr("FormatQuery"), SuStr("tmp")))).Is(True)
	assert.This(ro.Exec(nil, SuObjectOf(SuStr("Database.Corrupted?")))).Is(True)
	assert.This(ro.Exec(nil, SuObjectOf(SuStr("Database.Schema"), SuStr("tmp")))).Is(True)
	assert.This(ro.Exec(nil, SuObjectOf(SuStr("QueryAll"), SuStr("tmp")))).Is(True)
	assert.This(er.calls).Is(4)
	for _, name := range []string{"Date", "Database.Dump", "Database.Load", "Database"} {
		assert.This(func() { ro.Exec(nil, SuObjectOf(SuStr(name))) }).
			Panics("not allowed (read-only)")
	}
	assert.This(func() { ro.Exec(nil, SuObjectOf(SuStr("Foo"))) }).
		Panics("ServerEval(Foo) not allowed (read-only) because it runs on the server")
	assert.This(er.calls).Is(4)
}
