// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package mux

import (
	"log"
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
	ch        chan *ServerConn // connections to read a request from
	h         workfn
	killClock atomic.Int64
}

var nWorker atomic.Int64
var _ = core.AddInfo("server.nWorker", &nWorker)

// nReading is the number of workers waiting for a request (one per connection).
// They are included in nWorker but are not available for other work.
var nReading atomic.Int64
var _ = core.AddInfo("server.nReading", &nReading)

type workfn func(wb *WriteBuf, th *core.Thread, id uint64, rb []byte)

// NewWorkers creates a new goroutine pool
func NewWorkers(h workfn) *Workers {
	ch := make(chan *ServerConn) // intentionally unbuffered
	ws := &Workers{ch: ch, h: h}
	go ws.killer()
	return ws
}

// Serve handles the requests from a connection using the workers.
// It does not block.
//
// Rather than one goroutine reading the connection and passing each request
// to a worker, the workers take turns reading (leader/follower).
// The worker that reads a request passes the reading on to another worker
// and then handles the request itself.
// This avoids a goroutine handoff (and usually a thread wakeup)
// between reading a request and handling it.
func (ws *Workers) Serve(sc *ServerConn) {
	select {
	// try to use an existing worker goroutine
	case ws.ch <- sc:
	default:
		// otherwise start a new one
		ws.killClock.Store(0) // prevent immediate kill
		go ws.worker(sc)
	}
}

// read reads the next request from sc.
// If it gets a request it passes the reading on to another worker.
// If there is an error it closes the connection
// and returns nil data to notify the handler.
func (ws *Workers) read(sc *ServerConn) (uint32, []byte) {
	nReading.Add(1)
	defer nReading.Add(-1) // defer in case of panic
	sid, data := sc.readMsg()
	if data == nil {
		sc.Close()
		sc.partial = nil // other workers may still be handling requests
		return 0, nil
	}
	ws.Serve(sc) // pass on reading before handling the request
	return sid, data
}

func (ws *Workers) worker(sc *ServerConn) {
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
		sid, data := ws.read(sc)
		wb.conn = &sc.conn
		wb.id = sid
		ws.h(wb, th, uint64(sc.id)<<32|uint64(sid), data) // handle the request
		// release references so an idle worker doesn't keep them in memory
		wb.conn = nil
		th.Reset()
		th.Invalidate()
		sc = <-ws.ch // blocking, wait for a connection to read
		if sc == nil {
			return // got poison pill so terminate
		}
		th.Validate()
	}
}

func (ws *Workers) killer() {
	const interval = 2 * time.Second
	const createDelay = 10 // * interval
	const minWorkers = 3
	for {
		time.Sleep(interval)
		// exclude reading workers, otherwise with enough connections
		// we would kill all the spare workers
		if ws.killClock.Add(1) > createDelay &&
			nWorker.Load()-nReading.Load() > minWorkers {
			ws.ch <- nil // send poison pill to a worker
		}
	}
}
