// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

//go:build !gui

package dbms

import (
	"crypto/tls"
	"fmt"
	"math/rand/v2"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/dbms/commands"
	"github.com/apmckinlay/gsuneido/dbms/mux"
	"github.com/apmckinlay/gsuneido/options"
	"github.com/apmckinlay/gsuneido/util/assert"
)

// countConn counts client writes, roughly one per request
type countConn struct {
	net.Conn
	writes atomic.Int64
}

func (c *countConn) Write(b []byte) (int, error) {
	c.writes.Add(1)
	return c.Conn.Write(b)
}

func batchSetup(t *testing.T, nrows int) (*DbmsLocal, *muxSession, *countConn) {
	Global.TestDef("Auth", &SuBuiltinRaw{
		Fn: func(th *Thread, as *ArgSpec, args []Value) Value {
			th.NewPerms().AddTable("tbl", "write")
			return True
		},
		ParamSpec: ParamSpecAt})
	t.Cleanup(Global.UnloadAll)
	options.BuiltDate = "Dec 29 2020 12:34"
	prev := maxBatchTime
	maxBatchTime = time.Minute // so batch sizes don't depend on timing
	t.Cleanup(func() { maxBatchTime = prev })
	db := db19.CreateDb(stor.HeapStor(2 * 1024 * 1024))
	db19.StartConcur(db, 50*time.Millisecond)
	t.Cleanup(db.Close)
	dbmsLocal := NewDbmsLocal(db)
	dbmsLocal.AdminTest("create tbl (k, v) key(k)")
	ut := db.NewUpdateTran(AllPerms)
	big := strings.Repeat("x", 20_000) // to exceed maxBatchBytes
	for i := range nrows {
		var rb RecordBuilder
		rb.Add(IntVal(i))
		if i%7 == 3 {
			rb.Add(SuStr(big))
		} else {
			rb.Add(SuStr("v"))
		}
		ut.Output(nil, "tbl", rb.Build())
	}
	ut.Commit()
	p1, p2 := net.Pipe()
	workers := mux.NewWorkers(doRequest)
	go newServerConn(dbmsLocal, p1, serverTLSConfig(), workers)
	assert.This(checkHello(p2)).Is("")
	p2.Write(hello())
	tlsConn := tls.Client(p2, clientTLSConfig())
	if err := tlsConn.Handshake(); err != nil {
		panic(err)
	}
	cc := &countConn{Conn: tlsConn}
	ses := NewDbmsClient(cc).NewSession()
	ses.Auth(&Thread{}, &SuObject{})
	return dbmsLocal, ses, cc
}

// TestGetBatchMatchesLocal checks that a client query with read ahead
// returns the same rows as a local query for random Next/Prev/Rewind.
func TestGetBatchMatchesLocal(t *testing.T) {
	const nrows = 300
	dbmsLocal, ses, _ := batchSetup(t, nrows)
	th := &Thread{}
	th.SetPerms(AllPerms)
	for _, update := range []bool{false, true} {
		ltran := dbmsLocal.Transaction(update, AllPerms)
		lq := ltran.Query(th, "tbl", nil)
		ctran := ses.Transaction(update, nil)
		cq := ctran.Query(nil, "tbl", nil)
		r := rand.New(rand.NewPCG(1, 2))
		// runs of random length in one direction, so batches grow
		// and direction changes happen partway through a batch
		for range 200 {
			if r.IntN(20) == 0 {
				lq.Rewind()
				cq.Rewind()
			}
			dir := Next
			if r.IntN(3) == 0 {
				dir = Prev
			}
			for range 1 + r.IntN(150) {
				lrow, ltbl, loff := lq.Get(th, dir)
				crow, ctbl, coff := cq.Get(th, dir)
				assert.T(t).This(crow.Eof()).Is(lrow.Eof())
				assert.T(t).This(coff).Is(loff)
				if !lrow.Eof() { // local returns the table name even at eof
					assert.T(t).This(ctbl).Is(ltbl)
				}
			}
		}
		cq.Close()
		lq.Close()
		assert.T(t).This(ctran.Complete()).Is("")
		ltran.Complete()
	}
}

// TestGetBatchRoundTrips checks that reading a query in a read transaction
// takes far fewer requests than one per row.
func TestGetBatchRoundTrips(t *testing.T) {
	const nrows = 1000
	_, ses, cc := batchSetup(t, nrows)
	tran := ses.Transaction(false, nil)
	q := tran.Query(nil, "tbl", nil)
	before := cc.writes.Load()
	n := 0
	for row, _, _ := q.Get(nil, Next); !row.Eof(); row, _, _ = q.Get(nil, Next) {
		n++
	}
	writes := cc.writes.Load() - before
	assert.T(t).This(n).Is(nrows)
	// the big rows limit batches by size, about 1 in 7 rows is 20kb
	assert.T(t).Msg("writes ", writes).That(writes < nrows/10)
	q.Close()
	tran.Complete()
}

// TestGetBatchReadAhead checks how many rows are read ahead
func TestGetBatchReadAhead(t *testing.T) {
	_, ses, _ := batchSetup(t, 100)
	test := func(update bool, nread, ahead int) {
		t.Helper()
		tran := ses.Transaction(update, nil)
		q := tran.Query(nil, "tbl where k > 3 and k < 10", nil).(*muxQuery) // avoid big rows
		for range nread {
			q.Get(nil, Next)
		}
		n := 0
		for _, it := range q.buf[q.pos:] {
			if it.tag == 'r' {
				n++
			}
		}
		assert.T(t).This(n).Is(ahead)
		q.Close()
		tran.Complete()
	}
	test(false, 1, 0)
	test(false, 2, 1)
	test(false, 3, 0)
	test(false, 4, 2) // only 6 rows
	test(false, 7, 0) // to eof
	for n := range 8 {
		test(true, n, 0)
	}
}

// TestGetBatchLargeRow checks that a maximum size row
// following other rows does not exceed the mux message size limit.
func TestGetBatchLargeRow(t *testing.T) {
	dbmsLocal, ses, _ := batchSetup(t, 0)
	ut := dbmsLocal.db.NewUpdateTran(AllPerms)
	// batches are 1, 2, 4 rows; the third has almost maxBatchBytes before k = 5
	for i, size := range []int{1, 1, 1, 32_000, 32_000, 999_900, 1, 1} {
		var rb RecordBuilder
		rb.Add(IntVal(i))
		rb.Add(SuStr(strings.Repeat("x", size)))
		ut.Output(nil, "tbl", rb.Build())
	}
	ut.Commit()
	tran := ses.Transaction(false, nil)
	q := tran.Query(nil, "tbl", nil)
	for i := range 8 {
		row, _, _ := q.Get(nil, Next)
		assert.T(t).This(row.Get(0).GetVal(0)).Is(IntVal(i))
	}
	row, _, _ := q.Get(nil, Next)
	assert.T(t).That(row.Eof())
	q.Close()
	tran.Complete()
}

// TestGetBatchSlow checks that there is no read ahead when rows are slow
func TestGetBatchSlow(t *testing.T) {
	_, ses, _ := batchSetup(t, 20)
	maxBatchTime = time.Millisecond
	Global.TestDef("Slow", &SuBuiltin1{
		Fn: func(k Value) Value {
			time.Sleep(2 * time.Millisecond)
			return k
		},
		BuiltinParams: BuiltinParams{ParamSpec: ParamSpec1}})
	tran := ses.Transaction(false, nil)
	q := tran.Query(nil, "tbl extend z = Slow(k)", nil).(*muxQuery)
	for range 10 {
		q.Get(nil, Next)
		assert.T(t).This(len(q.buf)).Is(1)
	}
	q.Close()
	tran.Complete()
}

// TestGetBatchError checks that an error partway through a batch
// is raised on the Get for that row, after the earlier rows.
func TestGetBatchError(t *testing.T) {
	_, ses, _ := batchSetup(t, 100)
	Global.TestDef("Boom", &SuBuiltin1{
		Fn: func(k Value) Value {
			if k.Equal(IntVal(50)) {
				panic("boom")
			}
			return k
		},
		BuiltinParams: BuiltinParams{ParamSpec: ParamSpec1}})
	tran := ses.Transaction(false, nil)
	q := tran.Query(nil, "tbl extend z = Boom(k)", nil)
	n := 0
	err := assert.Catch(func() {
		for row, _, _ := q.Get(nil, Next); !row.Eof(); row, _, _ = q.Get(nil, Next) {
			n++
		}
	})
	assert.T(t).This(n).Is(50)
	assert.T(t).This(err).Like("boom (from server)")
	q.Close()
	tran.Complete()
}

// TestGetBatchErrorsMatchLocal checks that the position is correct
// after errors are caught, including when the first Get
// after a direction change (with rows to skip) fails.
func TestGetBatchErrorsMatchLocal(t *testing.T) {
	dbmsLocal, ses, _ := batchSetup(t, 100)
	defBoom(func(k int) bool { return k%9 == 5 })
	th := &Thread{}
	th.SetPerms(AllPerms)
	ltran := dbmsLocal.Transaction(false, AllPerms)
	lq := ltran.Query(th, "tbl extend z = Boom(k)", nil)
	ctran := ses.Transaction(false, nil)
	cq := ctran.Query(nil, "tbl extend z = Boom(k)", nil).(*muxQuery)
	r := rand.New(rand.NewPCG(3, 4))
	hits := 0
	for range 1000 {
		dir := Next
		if r.IntN(2) == 0 {
			dir = Prev
		}
		for range 1 + r.IntN(25) {
			skipping := dir != cq.bufDir && cq.pos < len(cq.buf)
			expected := tryGet(lq, th, dir)
			assert.T(t).This(tryGet(cq, th, dir)).Is(expected)
			if skipping && expected == "boom" {
				hits++
			}
		}
	}
	assert.T(t).That(hits > 0)
	cq.Close()
	lq.Close()
	ctran.Complete()
	ltran.Complete()
}

// TestGetBatchSkipError checks that if skipping fails, further Get's fail,
// rather than returning the wrong rows, until Rewind.
func TestGetBatchSkipError(t *testing.T) {
	_, ses, _ := batchSetup(t, 100)
	var failAt atomic.Int64
	failAt.Store(-1)
	defBoom(func(k int) bool { return int64(k) == failAt.Load() })
	tran := ses.Transaction(false, nil)
	q := tran.Query(nil, "tbl extend z = Boom(k)", nil).(*muxQuery)
	test := func(k int64) {
		t.Helper()
		q.Rewind()
		q.batch = 0        // restart batch sizes
		for i := range 4 { // batches are 1, 2, 4 rows
			assert.T(t).This(tryGet(q, nil, Next)).Is(fmt.Sprint(i))
		}
		// server is at 6, so Prev skips 5, 4, 3
		assert.T(t).This(len(q.buf) - q.pos).Is(3)
		failAt.Store(k)
		assert.T(t).This(tryGet(q, nil, Prev)).Is("boom")
		failAt.Store(-1)
		for _, dir := range []Dir{Prev, Next, Next} {
			assert.T(t).This(tryGet(q, nil, dir)).Like(
				"query position lost due to previous error, Rewind required")
		}
	}
	for range 3 { // repeat to check that it can be lost again after Rewind
		test(5) // first skipped row
		test(4) // second skipped row, i.e. partially repositioned
	}
	q.Rewind()
	for i := range 10 {
		assert.T(t).This(tryGet(q, nil, Next)).Is(fmt.Sprint(i))
	}
	q.Close()
	tran.Complete()
}

// TestSkipRowsReusesWrapper checks that repeated errors and rewinds
// do not nest lostQuery wrappers.
func TestSkipRowsReusesWrapper(t *testing.T) {
	base := &errQuery{}
	ss := &serverSession{queries: map[int]IQuery{1: base}}
	var first IQuery
	for range 3 {
		err := assert.Catch(func() { ss.skipRows(1, ss.queries[1], Prev, 1) })
		assert.T(t).This(err).Is("boom")
		lq := ss.queries[1].(*lostQuery)
		assert.T(t).That(lq.lost)
		assert.T(t).That(lq.IQuery == IQuery(base))
		if first == nil {
			first = lq
		}
		assert.T(t).That(ss.queries[1] == first)
		lq.Rewind()
		assert.T(t).That(!lq.lost)
	}
}

// errQuery is an IQuery where Get always fails
type errQuery struct {
	IQuery
}

func (*errQuery) Get(*Thread, Dir) (Row, string, uint64) {
	panic("boom")
}

func (*errQuery) Rewind() {
}

// defBoom defines a Boom function that returns its argument,
// or panics if fn returns true
func defBoom(fn func(k int) bool) {
	Global.TestDef("Boom", &SuBuiltin1{
		Fn: func(k Value) Value {
			if fn(ToInt(k)) {
				panic("boom")
			}
			return k
		},
		BuiltinParams: BuiltinParams{ParamSpec: ParamSpec1}})
}

// tryGet returns the k value, "eof", or the error
func tryGet(q IQuery, th *Thread, dir Dir) (result string) {
	if th != nil {
		defer th.RestoreState(th.GetState()) // like a Suneido catch
	}
	defer func() {
		if e := recover(); e != nil {
			result = strings.TrimSuffix(fmt.Sprint(e), " (from server)")
		}
	}()
	row, _, _ := q.Get(th, dir)
	if row.Eof() {
		return "eof"
	}
	return fmt.Sprint(row.Get(0).GetVal(0))
}

// TestGetBatchSkipLimit checks that the server rejects skip values
// that a valid client could not send.
func TestGetBatchSkipLimit(t *testing.T) {
	test := func(update bool, skip int, valid bool) {
		t.Helper()
		_, ses, _ := batchSetup(t, 100) // an invalid request closes the session
		tran := ses.Transaction(update, nil)
		q := tran.Query(nil, "tbl", nil).(*muxQuery)
		err := assert.Catch(func() {
			q.PutCmd(commands.GetBatch).PutInt(q.id).PutByte(byte(Next)).
				PutInt(skip).PutInt(1)
			q.Request()
		})
		if !valid {
			assert.T(t).That(err != nil)
			assert.T(t).That(strings.Contains(fmt.Sprint(err), "GetBatch invalid skip"))
			return
		}
		assert.T(t).This(err).Is(nil)
		assert.T(t).This(q.GetInt()).Is(1)
		assert.T(t).This(q.GetByte()).Is(byte('r'))
		q.GetInt() // off
		q.GetStr() // table
		assert.T(t).This(q.getRow().Get(0).GetVal(0)).Is(IntVal(skip))
		q.Close()
		tran.Complete()
	}
	test(false, 0, true)
	test(false, maxBatchRows-1, true)
	test(false, maxBatchRows, false)
	test(false, 1_000_000_000, false)
	test(false, -1, false)
	test(true, 0, true)
	test(true, 1, false)
}
