// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

//go:build !gui

package dbms

import (
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/options"
	"github.com/apmckinlay/gsuneido/util/assert"
	"golang.org/x/time/rate"
)

func init() {
	// Otherwise, each client connection waits up to 250 ms to Auth,
	// which was almost all of the time for the tests in this package.
	authLimiter.SetLimit(rate.Inf)
}

// TestTestClientCleanup checks that cleanup doesn't leave anything running.
// If the shutdown was treated as a lost connection
// it would be fatal and exit the test process.
func TestTestClientCleanup(t *testing.T) {
	prevDate := options.BuiltDate
	options.BuiltDate = "Dec 29 2020 12:34"
	defer func() { options.BuiltDate = prevDate }()
	defer Global.UnloadAll()
	auth := func(result Value) {
		Global.TestDef("Auth", &SuBuiltinRaw{
			Fn: func(*Thread, *ArgSpec, []Value) Value {
				return result
			},
			ParamSpec: ParamSpecAt})
	}
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	dbmsLocal := NewDbmsLocal(db)
	nconns := func() int {
		serverConnsLock.Lock()
		defer serverConnsLock.Unlock()
		return len(serverConns)
	}
	prevConns := nconns()
	prevGoroutines := muxGoroutines()
	check := func() {
		t.Helper()
		assert.T(t).This(nconns()).Is(prevConns)
	}

	auth(True)
	for range 3 {
		client, cleanup := TestClient(dbmsLocal)
		assert.T(t).This(nconns()).Is(prevConns + 1)
		client.New().Libraries() // a second session
		cleanup()
		check()
	}
	// it should also clean up if it fails
	auth(False)
	assert.T(t).This(func() { TestClient(dbmsLocal) }).Panics("Auth failed")
	check()

	// the client reader finishes asynchronously
	for range 200 {
		if muxGoroutines() <= prevGoroutines {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	assert.T(t).That(muxGoroutines() <= prevGoroutines)
}

// muxGoroutines returns the number of connection and worker goroutines.
// It ignores others because the database starts some of its own later.
func muxGoroutines() int {
	buf := make([]byte, 1024*1024)
	buf = buf[:runtime.Stack(buf, true)]
	n := 0
	for g := range strings.SplitSeq(string(buf), "\n\n") {
		if strings.Contains(g, "gsuneido/dbms/mux.") {
			n++
		}
	}
	return n
}

// TestTestClientOverlap checks that each TestClient has its own workers,
// so cleaning up one doesn't affect others that overlap it.
func TestTestClientOverlap(t *testing.T) {
	prevDate := options.BuiltDate
	options.BuiltDate = "Dec 29 2020 12:34"
	defer func() { options.BuiltDate = prevDate }()
	defer Global.UnloadAll()
	Global.TestDef("Auth", &SuBuiltinRaw{
		Fn: func(*Thread, *ArgSpec, []Value) Value {
			return True
		},
		ParamSpec: ParamSpecAt})
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	dbmsLocal := NewDbmsLocal(db)
	const n = 3
	var clients [n]IDbms
	var cleanups [n]func()
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			clients[i], cleanups[i] = TestClient(dbmsLocal)
		})
	}
	wg.Wait()
	for i := range n {
		cleanups[i]()
		for _, c := range clients[i+1:] {
			c.Libraries() // the rest should still work
		}
	}
}

// TestTestClientAbortsTransactions checks that cleanup aborts transactions
// that were left open, so they don't affect later use of the database.
func TestTestClientAbortsTransactions(t *testing.T) {
	prevDate := options.BuiltDate
	options.BuiltDate = "Dec 29 2020 12:34"
	defer func() { options.BuiltDate = prevDate }()
	defer Global.UnloadAll()
	Global.TestDef("Auth", &SuBuiltinRaw{
		Fn: func(th *Thread, _ *ArgSpec, _ []Value) Value {
			th.NewPerms().AddTable("tbl", "write")
			return True
		},
		ParamSpec: ParamSpecAt})
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	dbmsLocal := NewDbmsLocal(db)
	dbmsLocal.AdminTest("create tbl (a) key(a)")
	client, cleanup := TestClient(dbmsLocal)
	tran := client.Transaction(true, nil)
	tran.Action(nil, "insert { a: 1 } into tbl")
	client.New().Transaction(true, nil) // in a second session
	client.Transaction(false, nil)
	assert.T(t).This(dbmsLocal.Transactions().Size()).Is(2)

	cleanup()
	assert.T(t).This(dbmsLocal.Transactions().Size()).Is(0)

	// would conflict if the first insert was still active or had been committed
	th := NewThread(dbmsLocal, nil)
	defer th.Close()
	tran = dbmsLocal.Transaction(true, AllPerms)
	tran.Action(th, "insert { a: 1 } into tbl")
	assert.T(t).This(tran.Complete()).Is("")
}

// TestClientAbortAfterEnd checks that the client Abort does nothing
// if the transaction has already ended, so it can be deferred.
func TestClientAbortAfterEnd(t *testing.T) {
	prevDate := options.BuiltDate
	options.BuiltDate = "Dec 29 2020 12:34"
	defer func() { options.BuiltDate = prevDate }()
	defer Global.UnloadAll()
	Global.TestDef("Auth", &SuBuiltinRaw{
		Fn: func(th *Thread, _ *ArgSpec, _ []Value) Value {
			th.NewPerms().AddTable("tbl", "write")
			return True
		},
		ParamSpec: ParamSpecAt})
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	dbmsLocal := NewDbmsLocal(db)
	dbmsLocal.AdminTest("create tbl (a) key(a)")
	client, cleanup := TestClient(dbmsLocal)
	defer cleanup()
	count := func() int {
		th := NewThread(dbmsLocal, nil)
		defer th.Close()
		tran := dbmsLocal.Transaction(false, AllPerms)
		defer tran.Complete()
		q := tran.Query(&Thread{}, "tbl", nil)
		n := 0
		for {
			row, _, _ := q.Get(th, Next)
			if row.Eof() {
				return n
			}
			n++
		}
	}

	tran := client.Transaction(true, nil)
	tran.Action(nil, "insert { a: 1 } into tbl")
	assert.T(t).This(tran.Complete()).Is("")
	assert.T(t).This(tran.Abort()).Is("")
	assert.T(t).This(count()).Is(1)

	tran = client.Transaction(true, nil)
	tran.Action(nil, "insert { a: 2 } into tbl")
	assert.T(t).This(tran.Abort()).Is("")
	assert.T(t).This(tran.Abort()).Is("")
	assert.T(t).This(count()).Is(1)
	assert.T(t).This(dbmsLocal.Transactions().Size()).Is(0)
}

func TestLimitSession(t *testing.T) {
	assert := assert.T(t)
	prevDate := options.BuiltDate
	options.BuiltDate = "Dec 29 2020 12:34"
	defer func() { options.BuiltDate = prevDate }()
	defer Global.UnloadAll()
	Global.TestDef("Auth", &SuBuiltinRaw{
		Fn: func(th *Thread, _ *ArgSpec, _ []Value) Value {
			p := th.NewPerms()
			p.AddTable("*", "write")
			p.AddServerEval("*")
			return True
		},
		ParamSpec: ParamSpecAt})
	Global.TestDef("SrvSandbox", &SuBuiltinRaw{
		Fn: func(th *Thread, _ *ArgSpec, _ []Value) Value {
			return SuStr(th.Sandbox())
		},
		ParamSpec: ParamSpecAt})
	Global.TestDef("SrvUpdate", &SuBuiltinRaw{
		Fn: func(th *Thread, _ *ArgSpec, _ []Value) Value {
			th.Dbms().Transaction(true, th.Perms()).Abort()
			return True
		},
		ParamSpec: ParamSpecAt})
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	client, cleanup := TestClient(NewDbmsLocal(db))
	defer cleanup()

	sandbox := func(ms IDbms) string {
		return ToStr(ms.Exec(nil, SuObjectOf(SuStr("SrvSandbox"))))
	}
	update := func(ms IDbms) {
		ms.Exec(nil, SuObjectOf(SuStr("SrvUpdate")))
	}

	ms := client.New().(*muxSession)
	assert.This(sandbox(ms)).Is("")
	update(ms)
	SandboxServer(ms)
	assert.This(sandbox(ms)).Is(NoFiles)
	update(ms)
	ReadOnly(ms)
	ms.limit(false, false) // can't be turned off
	assert.This(sandbox(ms)).Is(NoFiles)
	assert.This(func() { update(ms) }).Panics("not allowed (read-only)")

	// new sessions inherit the limits
	ms = client.New().(*muxSession)
	SandboxServer(ms)
	assert.This(sandbox(ms.New())).Is(NoFiles)
	update(ms.New())
	ro := ReadOnly(client.New())
	child := ro.New().(*DbmsReadOnly).IDbms // without the client check
	assert.This(sandbox(child)).Is("")
	assert.This(func() { update(child) }).Panics("not allowed (read-only)")

	// a closed session can't be used to get around the limits
	// but new sessions from it still inherit them
	ms.CloseConn()
	assert.This(func() { sandbox(ms) }).Panics("session has ended")
	assert.This(sandbox(ms.New())).Is(NoFiles)

	SandboxServer(ro)
	assert.This(sandbox(ro.New().(*DbmsReadOnly).IDbms)).Is(NoFiles)

	// other sessions on the same connection are not affected
	assert.This(sandbox(client)).Is("")
	update(client)
}

type panicTran struct {
	ITran
}

func (panicTran) Abort() string {
	panic("test abort panic")
}

// TestEndSessionPanic checks that the server does not respond to EndSession,
// even if it fails, because that would close the client's connection
func TestEndSessionPanic(t *testing.T) {
	prevDate := options.BuiltDate
	options.BuiltDate = "Dec 29 2020 12:34"
	defer func() { options.BuiltDate = prevDate }()
	defer Global.UnloadAll()
	Global.TestDef("Auth", &SuBuiltinRaw{
		Fn: func(*Thread, *ArgSpec, []Value) Value {
			return True
		},
		ParamSpec: ParamSpecAt})
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	client, cleanup := TestClient(NewDbmsLocal(db))
	defer cleanup()

	ms := client.New().(*muxSession)
	ms.Libraries()
	id := ms.Id()
	find := func() *serverSession {
		serverConnsLock.Lock()
		defer serverConnsLock.Unlock()
		for _, sc := range serverConns {
			sc.sessionsLock.Lock()
			ss := sc.sessions[id]
			sc.sessionsLock.Unlock()
			if ss != nil {
				return ss
			}
		}
		return nil
	}
	find().trans[999] = panicTran{}
	ms.CloseConn()
	for i := 0; i < 100 && find() != nil; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	assert.T(t).That(find() == nil)
	time.Sleep(50 * time.Millisecond) // time for an incorrect response
	client.Libraries()                // the connection still works
}
