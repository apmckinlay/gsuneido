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
)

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
	const n = 3 // small because the server limits the rate of Auth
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
		q := tran.Query("tbl", nil)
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
