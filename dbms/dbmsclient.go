// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package dbms

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"

	"slices"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/core/trace"
	"github.com/apmckinlay/gsuneido/dbms/commands"
	"github.com/apmckinlay/gsuneido/dbms/mux"
	"github.com/apmckinlay/gsuneido/options"
	"github.com/apmckinlay/gsuneido/util/ascii"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/str"
)

// dbmsClient is the mux client that matches dbmsserver.
type dbmsClient struct {
	cc *mux.ClientConn
}

func NewDbmsClient(conn net.Conn) *dbmsClient {
	cc := mux.NewClientConn(conn)
	return &dbmsClient{cc: cc}
}

type muxSession struct {
	*mux.ClientSession
	// sandboxed and readOnly are the limits set on the server, see limit
	sandboxed bool
	readOnly  bool
}

func (dc *dbmsClient) NewSession() *muxSession {
	cs := dc.cc.NewClientSession()
	return &muxSession{ClientSession: cs}
}

// Dbms interface

var _ IDbms = (*muxSession)(nil)

// New inherits the limits, which costs a request if there are any
func (ms *muxSession) New() IDbms {
	s := &muxSession{ClientSession: ms.NewClientSession()}
	if ms.sandboxed || ms.readOnly {
		s.limit(ms.sandboxed, ms.readOnly)
	}
	return s
}

// limit restricts the code that the server runs for this session,
// and for sessions created from it. Limits can only be added, not removed.
func (ms *muxSession) limit(sandboxed, readOnly bool) {
	ms.PutCmd(commands.Limit).PutBool(sandboxed).PutBool(readOnly)
	ms.Request()
	ms.sandboxed = ms.sandboxed || sandboxed
	ms.readOnly = ms.readOnly || readOnly
}

// SandboxServer makes the code that the server runs for a client session
// sandboxed. It does nothing standalone, where the thread's sandbox applies.
func SandboxServer(dbms IDbms) {
	if ro, ok := dbms.(*DbmsReadOnly); ok {
		dbms = ro.IDbms
	}
	if ms, ok := dbms.(*muxSession); ok {
		ms.limit(true, false)
	}
}

func (ms *muxSession) Admin(admin string, _ *Sviews, _ *Perms) {
	ms.PutCmd(commands.Admin).PutStr(admin)
	ms.Request()
}

func (ms *muxSession) Auth(th *Thread, data Value) bool {
	ms.PutCmd(commands.Auth).PutVal(data)
	ms.Request()
	if ms.GetBool() {
		if options.Mode == "gui" {
			SendErrorLog(ms, th.SessionId(""))
		}
		return true
	}
	return false
}

// SendErrorLog sends the client's error log to the server.
// This is to record errors that occurred on the client
// when the server was not connected.
func SendErrorLog(dbms IDbms, sid string) {
	f, err := os.Open(options.ErrorLog)
	if err != nil {
		return
	}
	defer func() {
		// can't remove error log since it's open as stderr
		if err := os.Truncate(options.ErrorLog, 0); err != nil {
			dbms.Log("can't clear error log: " + fmt.Sprint(err))
		}
		f.Close()
		if e := recover(); e != nil {
			dbms.Log("send previous errors: " + fmt.Sprint(e))
		}
	}()
	in := bufio.NewScanner(f)
	in.Buffer(nil, 1024)
	totalBytes := 0
	const maxBytes = 5 * 1024 // ???
	for in.Scan() {
		s := "PREV: " + in.Text()
		if !strings.Contains(s, sid) {
			s = sid + " " + s
		}
		totalBytes += len(s) + 1 // +1 for newline
		if totalBytes > maxBytes {
			dbms.Log("PREV: too many errors")
			break
		}
		dbms.Log(s)
	}
	if err = in.Err(); err != nil {
		dbms.Log(fmt.Sprintf("PREV: ERROR %v", err))
	}
}

func (ms *muxSession) Check(full bool) string {
	ms.PutCmd(commands.Check).PutBool(full)
	ms.Request()
	return ms.GetStr()
}

func (ms *muxSession) CloseConn() {
	ms.EndSession()
}

func (ms *muxSession) Connections() Value {
	ms.PutCmd(commands.Connections)
	ms.Request()
	return ms.GetVal().(*SuObject)
}

func (ms *muxSession) Cursor(th *Thread, query string, _ *Sviews, _ *Perms) ICursor {
	ms.PutCmd(commands.Cursor).PutStr(query)
	ms.Request()
	cn := ms.GetInt()
	return ms.newClientCursor(cn)
}

func (ms *muxSession) Cursors() int {
	ms.PutCmd(commands.Cursors)
	ms.Request()
	return ms.GetInt()
}

func (ms *muxSession) DisableTrigger(string) {
	panic("DoWithoutTriggers can't be used by a client")
}
func (ms *muxSession) EnableTrigger(string) {
	assert.ShouldNotReachHere()
}

func (ms *muxSession) Exec(_ *Thread, args Value) Value {
	packed := PackValue(args) // do this first because it could panic
	if trace.ClientServer.On() {
		if len(packed) < 100 {
			trace.ClientServer.Println("    ->", args)
		}
	}
	ms.PutCmd(commands.Exec).PutStr_(packed)
	ms.Request()
	return ms.ValueResult()
}

func (ms *muxSession) Final() int {
	ms.PutCmd(commands.Final)
	ms.Request()
	return ms.GetInt()
}

func (ms *muxSession) Get(_ *Thread, query Value, dir Dir) (Row, *Header, string, uint64) {
	return ms.get(0, query, dir)
}

func (ms *muxSession) get(tn int, query Value, dir Dir) (Row, *Header, string, uint64) {
	ms.PutCmd(commands.GetOne).PutByte(byte(dir)).PutInt(tn).PutVal(query)
	ms.Request()
	if !ms.GetBool() {
		return Row{}, nil, "", 0
	}
	off := ms.GetInt()
	hdr := ms.getHdr()
	tbl := ms.GetStr()
	row := ms.getRow()
	return row, hdr, tbl, uint64(off)
}

func (ms *muxSession) Info() Value {
	ms.PutCmd(commands.Info)
	ms.Request()
	return ms.GetVal()
}

func (ms *muxSession) Kill(sessionid string) int {
	ms.PutCmd(commands.Kill).PutStr(sessionid)
	ms.Request()
	return ms.GetInt()
}

func (ms *muxSession) Log(s string) {
	ms.PutCmd(commands.Log).PutStr(s)
	ms.Request()
}

func (ms *muxSession) LibGet(name string) []string {
	ms.PutCmd(commands.LibGet).PutStr(name)
	ms.Request()
	n := ms.GetSize()
	v := make([]string, 2*n)
	sizes := make([]int, n)
	for i := 0; i < 2*n; i += 2 {
		v[i] = ms.GetStr() // library
		sizes[i/2] = ms.GetSize()
	}
	for i := 1; i < 2*n; i += 2 {
		v[i] = ms.GetN(sizes[i/2]) // text
	}
	return v
}

func (ms *muxSession) Libraries() []string {
	ms.PutCmd(commands.Libraries)
	ms.Request()
	return ms.GetStrs()
}

func (ms *muxSession) Schema(table string) string {
	return ToStr(ms.Exec(nil, SuObjectOf(StrVal("Database.Schema"), StrVal(table))))
}

func (ms *muxSession) SessionId(th *Thread, id string) string {
	if s := th.Session(); s != "" && id == "" {
		return s // use cached value
	}
	ms.PutCmd(commands.SessionId).PutStr(id)
	ms.Request()
	s := ms.GetStr()
	th.SetSession(s)
	return s
}

func (ms *muxSession) Size() uint64 {
	ms.PutCmd(commands.Size)
	ms.Request()
	return uint64(ms.GetInt64())
}

func (ms *muxSession) Timestamp() SuDate {
	ms.PutCmd(commands.Timestamp)
	ms.Request()
	return ms.GetVal().(SuDate)
}

func (ms *muxSession) Transaction(update bool, _ *Perms) ITran {
	ms.PutCmd(commands.Transaction).PutBool(update)
	ms.Request()
	tn := ms.GetInt()
	return &muxTran{muxSession: ms, tn: tn}
}

func (ms *muxSession) Transactions() *SuObject {
	ms.PutCmd(commands.Transactions)
	ms.Request()
	return ms.GetVal().(*SuObject)
}

func (ms *muxSession) Unuse(lib string) bool {
	panic("can't Unuse('" + lib + "')\n" +
		"When client-server, only the server can Unuse")
}

func (ms *muxSession) Use(lib string) bool {
	if slices.Contains(ms.Libraries(), lib) {
		return false
	}
	panic("can't Use('" + lib + "')\n" +
		"When client-server, only the server can Use")
}

func (ms *muxSession) getHdr() *Header {
	n := ms.GetInt()
	fields := make([]string, 0, n)
	columns := make([]string, 0, n)
	for range n {
		s := ms.GetStr()
		if ascii.IsUpper(s[0]) {
			s = str.Uncapitalize(s)
		} else if !strings.HasSuffix(s, "_lower!") {
			fields = append(fields, s)
		}
		if s != "-" {
			columns = append(columns, s)
		}
	}
	return NewHeader([][]string{fields}, columns)
}

func (ms *muxSession) getRow() Row {
	return NewRow(ms.GetRec())
}

// ------------------------------------------------------------------

type muxTran struct {
	*muxSession
	tn int
	// ended is set once the server has ended the transaction
	ended bool
}

var _ ITran = (*muxTran)(nil)

// Abort does nothing if the transaction has already ended, the same as local,
// so it can be deferred. (The server gives an error for an ended transaction.)
func (tc *muxTran) Abort() string {
	if tc.ended {
		return ""
	}
	tc.PutCmd(commands.Abort).PutInt(tc.tn)
	tc.Request()
	tc.ended = true
	return ""
}

func (tc *muxTran) Asof(asof int64) int64 {
	tc.PutCmd(commands.Asof).PutInt(tc.tn).PutInt64(asof)
	tc.Request()
	return tc.GetInt64()
}

func (tc *muxTran) Complete() string {
	tc.PutCmd(commands.Commit).PutInt(tc.tn)
	tc.Request()
	tc.ended = true // not set if Request panics, so Abort will still be sent
	if tc.GetBool() {
		return ""
	}
	return tc.GetStr()
}

func (tc *muxTran) Delete(_ *Thread, table string, off uint64) {
	tc.PutCmd(commands.Erase).PutInt(tc.tn).PutStr(table).PutInt(int(off))
	tc.Request()
}

func (tc *muxTran) Get(_ *Thread, query Value, dir Dir) (Row, *Header, string, uint64) {
	return tc.get(tc.tn, query, dir)
}

func (tc *muxTran) Query(th *Thread, query string, _ *Sviews) IQuery {
	tc.PutCmd(commands.Query).PutInt(tc.tn).PutStr(query)
	tc.Request()
	qn := tc.GetInt()
	return tc.muxSession.newClientQuery(qn)
}

func (tc *muxTran) ReadCount() int {
	tc.PutCmd(commands.ReadCount).PutInt(tc.tn)
	tc.Request()
	return tc.GetInt()
}

func (tc *muxTran) Action(_ *Thread, action string) int {
	tc.PutCmd(commands.Action).PutInt(tc.tn).PutStr(action)
	tc.Request()
	return tc.GetInt()
}

func (tc *muxTran) Update(_ *Thread, table string, off uint64, rec Record) uint64 {
	tc.PutCmd(commands.Update).
		PutInt(tc.tn).PutStr(table).PutInt(int(off)).PutRec(rec)
	tc.Request()
	return uint64(tc.GetInt())
}

func (tc *muxTran) WriteCount() int {
	tc.PutCmd(commands.WriteCount).PutInt(tc.tn)
	tc.Request()
	return tc.GetInt()
}

func (tc *muxTran) Num() int {
	return tc.tn
}

// SetPerms can't be done on a client transaction
// because permissions are enforced on the server.
func (tc *muxTran) SetPerms(*Perms) *Perms {
	panic("can't SetPerms on client transaction")
}

func (tc *muxTran) String() string {
	pre := "rt"
	if tc.tn%2 == 1 {
		pre = "ut"
	}
	return pre + strconv.Itoa(tc.tn)
}

// ------------------------------------------------------------------

// muxQueryCursor is the common stuff for muxQuery and muxCursor
type muxQueryCursor struct {
	*muxSession
	hdr  *Header
	keys []string // cache
	id   int
	qc   qcType
}

type qcType byte

const (
	query  qcType = 'q'
	cursor qcType = 'c'
)

func (qc *muxQueryCursor) Close() {
	qc.PutCmd(commands.Close).PutInt(qc.id).PutByte(byte(qc.qc))
	qc.Request()
}

func (qc *muxQueryCursor) Header() *Header {
	if qc.hdr == nil { // cached
		qc.PutCmd(commands.Header).PutInt(qc.id).PutByte(byte(qc.qc))
		qc.Request()
		qc.hdr = qc.getHdr()
	}
	return qc.hdr
}

func (qc *muxQueryCursor) Keys() []string {
	if qc.keys == nil { // cached
		qc.PutCmd(commands.Keys).PutInt(qc.id).PutByte(byte(qc.qc))
		qc.Request()
		qc.keys = qc.GetStrs()
	}
	return qc.keys
}

func (qc *muxQueryCursor) Order() []string {
	qc.PutCmd(commands.Order).PutInt(qc.id).PutByte(byte(qc.qc))
	qc.Request()
	return qc.GetStrs()
}

func (qc *muxQueryCursor) Rewind() {
	qc.PutCmd(commands.Rewind).PutInt(qc.id).PutByte(byte(qc.qc))
	qc.Request()
}

func (qc *muxQueryCursor) Strategy(formatted bool) string {
	qc.PutCmd(commands.Strategy).PutInt(qc.id).PutByte(byte(qc.qc)).PutBool(formatted)
	qc.Request()
	return qc.GetStr()
}

func (qc *muxQueryCursor) StartTiming() {
	panic("query StartTiming is not supported from a client")
}

func (qc *muxQueryCursor) Tree() Value {
	panic("query Tree is not supported from a client")
}

// muxQuery implements IQuery ------------------------------------
type muxQuery struct {
	muxQueryCursor
	// buf holds rows read ahead by GetBatch, pos is the next one to return
	buf    []batchItem
	pos    int
	bufDir Dir
	// batch is the size of the next batch to request.
	// It starts at 1 and doubles while the client keeps reading
	// in the same direction.
	batch int
}

type batchItem struct {
	table string
	err   string
	row   Row
	off   uint64
	tag   byte
}

const maxClientBatch = 64 // the server also limits this

func (ms *muxSession) newClientQuery(qn int) *muxQuery {
	return &muxQuery{muxSession: ms, id: qn, qc: query}
}

var _ IQuery = (*muxQuery)(nil)

// Get returns the next row in the given direction.
// It requests rows in batches (GetBatch) and returns them from buf
// to avoid a round trip per row.
// The server only reads ahead for read-only transactions.
func (q *muxQuery) Get(_ *Thread, dir Dir) (Row, string, uint64) {
	if dir != q.bufDir || q.pos >= len(q.buf) {
		q.fetch(dir)
	}
	it := q.buf[q.pos]
	q.pos++
	switch it.tag {
	case 'e':
		return Row{}, "", 0
	case 'x':
		panic(it.err + " (from server)")
	}
	return it.row, it.table, it.off
}

// fetch gets the next batch of rows from the server.
// If the direction has changed, the unconsumed items are discarded
// and the server is told to step back over them.
func (q *muxQuery) fetch(dir Dir) {
	skip := len(q.buf) - q.pos
	if dir == q.bufDir {
		q.batch = min(2*q.batch, maxClientBatch)
	} else {
		q.batch = 1
	}
	q.clearBuf()
	q.PutCmd(commands.GetBatch).PutInt(q.id).PutByte(byte(dir)).
		PutInt(skip).PutInt(q.batch)
	q.Request()
	n := q.GetInt()
	for range n {
		it := batchItem{tag: q.GetByte()}
		switch it.tag {
		case 'r':
			it.off = uint64(q.GetInt())
			it.table = q.GetStr()
			it.row = q.getRow()
		case 'x':
			it.err = q.GetStr()
		}
		q.buf = append(q.buf, it)
	}
	q.bufDir = dir
}

func (q *muxQuery) clearBuf() {
	clear(q.buf) // allow rows to be garbage collected
	q.buf = q.buf[:0]
	q.pos = 0
	q.bufDir = 0
}

func (q *muxQuery) Rewind() {
	q.clearBuf()
	q.muxQueryCursor.Rewind()
}

func (q *muxQuery) Close() {
	q.clearBuf()
	q.muxQueryCursor.Close()
}

func (q *muxQuery) Output(_ *Thread, rec Record) {
	q.PutCmd(commands.Output).PutInt(q.id).PutRec(rec)
	q.Request()
}

// muxCursor implements IQuery ------------------------------------
type muxCursor struct {
	muxQueryCursor
}

func (ms *muxSession) newClientCursor(cn int) *muxCursor {
	return &muxCursor{muxQueryCursor{muxSession: ms, id: cn, qc: cursor}}
}

var _ ICursor = (*muxCursor)(nil)

func (q *muxCursor) Get(_ *Thread, tran ITran, dir Dir) (Row, string, uint64) {
	t := tran.(*muxTran)
	q.PutCmd(commands.Get).PutByte(byte(dir)).PutInt(t.tn).PutInt(q.id)
	q.Request()
	if !q.GetBool() {
		return Row{}, "", 0
	}
	off := q.GetInt()
	table := q.GetStr()
	row := q.getRow()
	return row, table, uint64(off)
}
