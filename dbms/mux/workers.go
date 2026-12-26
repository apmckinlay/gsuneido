// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package mux

import (
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/dbg"
)

// Workers creates worker goroutines on demand.
// It is not used by mux directly, but can be used by server handlers.
// The number of workers is not limited.
// Unnecessary workers will be terminated.
type Workers struct {
	ch        chan task
	h         workfn
	done      chan struct{} // closed by Stop
	wg        sync.WaitGroup
	killClock atomic.Int64
}

type task struct {
	c    *conn
	data []byte
	id   uint64
}

var nWorker atomic.Int64
var _ = core.AddInfo("server.nWorker", &nWorker)

type workfn func(wb *WriteBuf, th *core.Thread, id uint64, rb []byte)

// NewWorkers creates a new goroutine pool
func NewWorkers(h workfn) *Workers {
	ch := make(chan task) // intentionally unbuffered
	ws := &Workers{ch: ch, h: h, done: make(chan struct{})}
	ws.wg.Go(ws.killer)
	return ws
}

// Stop terminates the workers and waits for them to finish.
// Submit must not be called during or after Stop, and Stop only called once.
func (ws *Workers) Stop() {
	close(ws.done)
	ws.wg.Wait()
}

// Submit passes a task to a worker
func (ws *Workers) Submit(c *conn, id uint64, data []byte) {
	t := task{c: c, id: id, data: data}
	select {
	// try to use an existing worker goroutine
	case ws.ch <- t:
	default:
		// otherwise start a new one
		ws.killClock.Store(0) // prevent immediate kill
		ws.wg.Go(func() { ws.worker(t) })
	}
}

func (ws *Workers) worker(t task) {
	nWorker.Add(1)
	defer nWorker.Add(-1)
	// each worker has its own WriteBuf and Thread
	wb := newWriteBuf(nil, 0)
	th := core.NewThread(nil, nil)
	defer func() {
		if e := recover(); e != nil {
			log.Println("ERROR: worker panic:", e)
			dbg.PrintStack()
			if se, ok := e.(*core.SuExcept); ok {
				core.PrintStack(se.Callstack)
			} else {
				th.PrintStack()
			}
		}
	}()
	for {
		wb.conn = t.c
		wb.id = uint32(t.id)
		ws.h(wb, th, t.id, t.data) // do the task
		// release references so an idle worker doesn't keep them in memory
		wb.conn = nil
		th.Reset()
		th.Invalidate()
		t = <-ws.ch // blocking, wait for message
		if t.c == nil {
			return // got poison pill (or ch was closed) so terminate
		}
		th.Validate()
	}
}

func (ws *Workers) killer() {
	// Close ch here, rather than in Stop, because killer sends on it.
	// This terminates all the workers, once they are idle.
	defer close(ws.ch)
	const interval = 2 * time.Second
	const createDelay = 10 // * interval
	const minWorkers = 3
	for {
		select {
		case <-time.After(interval):
		case <-ws.done:
			return
		}
		if ws.killClock.Add(1) > createDelay && nWorker.Load() > minWorkers {
			select {
			case ws.ch <- task{}: // send poison pill to a worker
			case <-ws.done:
				return
			}
		}
	}
}
