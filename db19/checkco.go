// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package db19

import (
	"log"
	"sync/atomic"
	"time"

	"github.com/apmckinlay/gsuneido/db19/index/iface"
	"github.com/apmckinlay/gsuneido/util/dbg"
	"github.com/apmckinlay/gsuneido/util/exit"
	"github.com/apmckinlay/gsuneido/util/queue"
)

// CheckCo is the concurrent, channel based interface to Check
type CheckCo struct {
	pq           *queue.PriorityQueue
	allDone      chan void
	checker      *Check       // reference to access outstanding count
	waiting      atomic.Int32 // callers sleeping in slowStart above capStartAt
	lastLoggedAt atomic.Int32 // atomic for concurrent logging
}

// message types

type ckStart struct {
	ret chan *CkTran
}

// ckReads is buffered reads, optionally followed by another message
// from the same transaction.
type ckReads struct {
	t     *CkTran
	next  any
	reads []ckRead
}

type ckRead struct {
	table    string
	from, to iface.Key
	index    int
}

type ckOutput struct {
	t     *CkTran
	table string
	keys  []string
}

type ckDelete struct {
	t     *CkTran
	table string
	keys  []string
	off   uint64
}

type ckUpdate struct {
	t       *CkTran
	table   string
	oldkeys []string
	newkeys []string
	oldoff  uint64
}

type ckCounts struct {
	t   *CkTran
	ret chan int
}

type ckCommit struct {
	t   *UpdateTran
	ret chan bool
}

type ckAbort struct {
	t      *CkTran
	reason string
}

type ckAddExcl struct {
	ret   chan bool
	table string
}

type ckEndExcl struct {
	ret   chan struct{}
	table string
}

type ckRunEndExcl struct {
	ckRunExcl
}

type ckRunExcl struct {
	fn    func()
	ret   chan any
	table string
}

type ckPersist struct {
	ret chan *DbState
}

type ckTrans struct {
	ret chan []int
}

type ckFinal struct {
	ret chan int
}

type ckTick struct{}

// Priority levels
const (
	stopPriority   = 0 // stop signal - lowest priority
	lowPriority    = 1 // start, admin, query operations
	mediumPriority = 2 // read, write operations
	highPriority   = 3 // commit, abort
)

func (ck *CheckCo) StartTran() *CkTran {
	if n := int(ck.checker.outstanding.Load()); n >= slowStartAt {
		ck.slowStart(n)
	}
	ret := make(chan *CkTran, 1)
	ck.pq.Put(lowPriority, 0, &ckStart{ret: ret})
	return <-ret
}

// Outstanding transaction counts that slow down starting update transactions,
// to apply back pressure and prevent runaway outstanding.
// The checker gets slower as outstanding grows.
const (
	// slowStartAt is where StartTran starts to sleep
	slowStartAt = 200
	// capStartAt is where starts are also limited server-wide
	capStartAt = 400
	// maxStartDelay limits how long one caller will sleep, same as MaxAge
	maxStartDelay = 20 * time.Second
	// wakeCheck is how often a sleeping caller rechecks outstanding
	wakeCheck = 100 * time.Millisecond
)

// slowStart sleeps for startDelay.
// The sleep is not booked or queued, it only depends on the current state.
// It rechecks outstanding every wakeCheck so callers wake early if it falls,
// e.g. after a long transaction is aborted.
// The delay is only shortened, never lengthened,
// and waiting is kept from the start.
func (ck *CheckCo) slowStart(n int) {
	// log on multiples of 100
	lastLog := ck.lastLoggedAt.Load()
	nextLog := max(lastLog+100, slowStartAt)
	if n >= int(nextLog) {
		if ck.lastLoggedAt.CompareAndSwap(lastLog, nextLog) {
			log.Println("outstanding transactions exceeded", nextLog,
				"slowing starts")
		}
	}
	waiting := 0
	if n > capStartAt {
		waiting = int(ck.waiting.Add(1))
		defer ck.waiting.Add(-1)
	}
	slept := time.Duration(0)
	for {
		d := startDelay(n, waiting) - slept
		if d <= 0 {
			return
		}
		d = min(d, wakeCheck)
		time.Sleep(d)
		slept += d
		n = min(n, int(ck.checker.outstanding.Load()))
	}
}

// startDelay returns how long StartTran should sleep
// for n outstanding transactions with waiting callers (above capStartAt).
//
// From slowStartAt each caller sleeps 3ms per transaction over 199,
// i.e. 3ms at 200, 300ms at 299, 900ms at 499, 1.5s at 699.
//
// Above capStartAt, starts are also limited server-wide.
// gap is the target time between starts for the whole server,
// from 0 at 400 to 200ms (5 per second) at 500 and rising after that.
// Each caller sleeps waiting * gap so the total rate is about 1 / gap
// regardless of how many callers there are.
// e.g. a long update transaction can keep committed transactions
// outstanding until it is aborted after MaxAge (20 seconds).
func startDelay(n, waiting int) time.Duration {
	if n < slowStartAt {
		return 0
	}
	d := time.Duration(n-slowStartAt+1) * 3 * time.Millisecond
	if n > capStartAt {
		gap := time.Duration(n-capStartAt) * 2 * time.Millisecond
		d = max(d, time.Duration(waiting)*gap)
	}
	return min(d, maxStartDelay)
}

func (ck *CheckCo) Read(t *CkTran, table string, iIndex int, from, to string) bool {
	return ck.ReadRange(t, table, iIndex, iface.WholeKey(from), iface.WholeKey(to))
}

// ReadRange buffers the read (see readBuf).
func (ck *CheckCo) ReadRange(t *CkTran, table string, iIndex int, from, to iface.Key) bool {
	if t.Failed() {
		return false
	}
	if t.readBuf.add(table, iIndex, from, to) {
		ck.put(mediumPriority, t, nil)
	}
	return true
}

// put sends msg (if not nil) to the checker, preceded by any buffered reads.
// Combining them in one message avoids extra trips through the queue.
func (ck *CheckCo) put(priority int, t *CkTran, msg any) {
	if reads := t.readBuf.take(); len(reads) > 0 {
		msg = &ckReads{t: t, reads: reads, next: msg}
	}
	if msg != nil {
		ck.pq.Put(priority, t.start, msg)
	}
}

func (ck *CheckCo) Output(t *CkTran, table string, keys []string) bool {
	if t.Failed() {
		return false
	}
	t.readBuf.wrote = true
	ck.put(mediumPriority, t, &ckOutput{t: t, table: table, keys: keys})
	return true
}

func (ck *CheckCo) Delete(t *CkTran, table string, off uint64, keys []string) bool {
	if t.Failed() {
		return false
	}
	t.readBuf.wrote = true
	ck.put(mediumPriority, t, &ckDelete{t: t, table: table, off: off, keys: keys})
	return true
}

func (ck *CheckCo) Update(t *CkTran, table string, oldoff uint64, oldkeys, newkeys []string) bool {
	if t.Failed() {
		return false
	}
	t.readBuf.wrote = true
	ck.put(mediumPriority, t, &ckUpdate{t: t, table: table,
		oldoff: oldoff, oldkeys: oldkeys, newkeys: newkeys})
	return true
}

func (ck *CheckCo) ReadCount(t *CkTran) int {
	if t.Failed() {
		return -1
	}
	ret := make(chan int)
	ck.put(lowPriority, t, &ckCounts{t: t, ret: ret})
	return <-ret
}

func (ck *CheckCo) Commit(ut *UpdateTran) bool {
	if ut.ct.Failed() {
		return false
	}
	ret := make(chan bool, 1)
	if !ut.ct.readBuf.wrote {
		// read conflicts don't matter if there were no writes
		ut.ct.readBuf.reads = nil
	}
	ck.put(highPriority, ut.ct, &ckCommit{t: ut, ret: ret})
	return <-ret
}

func (ck *CheckCo) Abort(t *CkTran, reason string) bool {
	ck.pq.Put(highPriority, t.start, &ckAbort{t: t, reason: reason})
	return true
}

// AddExclusive is used by load table and add index
func (ck *CheckCo) AddExclusive(table string) bool {
	ret := make(chan bool, 1)
	ck.pq.Put(mediumPriority, 0, &ckAddExcl{table: table, ret: ret})
	return <-ret
}

func (ck *CheckCo) EndExclusive(table string) {
	ret := make(chan struct{}, 1)
	ck.pq.Put(highPriority, 0, &ckEndExcl{table: table, ret: ret})
	<-ret
}

func (ck *CheckCo) RunEndExclusive(table string, fn func()) any {
	ret := make(chan any, 1)
	ck.pq.Put(mediumPriority, 0, &ckRunEndExcl{ckRunExcl{table: table, fn: fn, ret: ret}})
	return <-ret
}

func (ck *CheckCo) RunExclusive(table string, fn func()) any {
	ret := make(chan any, 1)
	ck.pq.Put(mediumPriority, 0, &ckRunExcl{table: table, fn: fn, ret: ret})
	return <-ret
}

func (ck *CheckCo) Persist() *DbState {
	ret := make(chan *DbState, 1)
	ck.pq.Put(lowPriority, 0, &ckPersist{ret: ret})
	return <-ret
}

func (ck *CheckCo) Transactions() []int {
	ret := make(chan []int, 1)
	ck.pq.Put(lowPriority, 0, &ckTrans{ret: ret})
	return <-ret
}

func (ck *CheckCo) Final() int {
	ret := make(chan int, 1)
	ck.pq.Put(lowPriority, 0, &ckFinal{ret: ret})
	return <-ret
}

//-------------------------------------------------------------------

func StartCheckCo(db *Database, mergeChan chan todo, allDone chan void) *CheckCo {
	ck := NewCheck(db)
	pq := queue.NewPriorityQueue()
	stopTicker := make(chan struct{})
	go tickGenerator(pq, stopTicker)
	go checker(ck, pq, mergeChan, stopTicker)
	return &CheckCo{
		pq:      pq,
		allDone: allDone,
		checker: ck,
	}
}

func (ck *CheckCo) Stop() {
	exit.Progress("  checker stopping")
	// send nil rather than closing
	// so other threads don't get "send on closed channel"
	ck.pq.Put(stopPriority, 0, nil)
	<-ck.allDone // wait until closed by concur.go merger
	exit.Progress("  checker stopped")
}

func tickGenerator(pq *queue.PriorityQueue, stop chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case <-time.After(time.Second):
			pq.Put(lowPriority, 0, &ckTick{})
		}
	}
}

func checker(ck *Check, pq *queue.PriorityQueue, mergeChan chan todo, stopTicker chan struct{}) {
	defer func() {
		if e := recover(); e != nil {
			dbg.PrintStack()
			log.Fatalln("FATAL: in checker:", e)
		}
		close(stopTicker)
	}()
	for {
		msg := pq.Get()
		if msg == nil { // Stop sends nil
			if mergeChan != nil { // no channel when testing
				close(mergeChan)
			}
			return
		}
		ck.dispatch(msg, mergeChan)
	}
}

// dispatch runs in the checker goroutine
func (ck *Check) dispatch(msg any, mergeChan chan todo) {
	switch msg := msg.(type) {
	case *ckStart:
		msg.ret <- ck.StartTran()
	case *ckReads:
		for i := range msg.reads {
			r := &msg.reads[i]
			if !ck.ReadRange(msg.t, r.table, r.index, r.from, r.to) {
				break
			}
		}
		if msg.next != nil {
			ck.dispatch(msg.next, mergeChan)
		}
	case *ckOutput:
		ck.Output(msg.t, msg.table, msg.keys)
	case *ckDelete:
		ck.Delete(msg.t, msg.table, msg.off, msg.keys)
	case *ckUpdate:
		ck.Update(msg.t, msg.table, msg.oldoff, msg.oldkeys, msg.newkeys)
	case *ckCounts:
		rc := ck.ReadCount(msg.t)
		msg.ret <- rc
	case *ckAbort:
		ck.Abort(msg.t, msg.reason)
	case *ckCommit:
		tablesWritten := ck.commit(msg.t)
		if tablesWritten == nil {
			msg.ret <- false
		} else if len(tablesWritten) == 0 {
			msg.ret <- true
		} else {
			msg.t.commit()
			msg.ret <- true
			mergeChan <- todo{tables: tablesWritten, meta: msg.t.meta}
		}
	case *ckAddExcl:
		msg.ret <- ck.AddExclusive(msg.table)
	case *ckEndExcl:
		ck.EndExclusive(msg.table)
		msg.ret <- struct{}{}
	case *ckRunEndExcl:
		defer ck.EndExclusive(msg.table)
		ck.run(&msg.ckRunExcl, mergeChan)
	case *ckRunExcl:
		if !ck.AddExclusive(msg.table) {
			msg.ret <- "already exclusive: " + msg.table
			return
		}
		defer ck.EndExclusive(msg.table)
		ck.run(msg, mergeChan)
	case *ckPersist:
		ret := make(chan any)
		mergeChan <- todo{ret: ret}
		state := <-ret
		msg.ret <- state.(*DbState)
	case *ckTrans:
		msg.ret <- ck.Transactions()
	case *ckFinal:
		msg.ret <- ck.Final()
	case *ckTick:
		ck.tick()
	default:
		panic("checker unknown message type")
	}
}

func (ck *Check) run(msg *ckRunExcl, mergeChan chan todo) {
	ret := make(chan any)
	td := todo{fn: msg.fn, ret: ret}
	mergeChan <- td
	err := <-ret
	msg.ret <- err
}

// Checker is the interface for Check and CheckCo
type Checker interface {
	StartTran() *CkTran
	Read(t *CkTran, table string, iIndex int, from, to string) bool
	ReadRange(t *CkTran, table string, iIndex int, from, to iface.Key) bool
	Output(t *CkTran, table string, keys []string) bool
	Delete(t *CkTran, table string, off uint64, keys []string) bool
	Update(t *CkTran, table string, oldoff uint64, oldkeys, newkeys []string) bool
	ReadCount(t *CkTran) int
	Abort(t *CkTran, reason string) bool
	Commit(t *UpdateTran) bool
	Persist() *DbState
	Stop()
	Transactions() []int
	Final() int
	AddExclusive(table string) bool
	EndExclusive(table string)
	RunEndExclusive(table string, fn func()) any
	RunExclusive(table string, fn func()) any
}

var _ Checker = (*Check)(nil)
var _ Checker = (*CheckCo)(nil)
