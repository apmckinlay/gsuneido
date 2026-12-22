// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package mux

import (
	"bytes"
	"io"
	"net"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"weak"

	"github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/race"
	"github.com/apmckinlay/gsuneido/util/str"
)

func TestMux(t *testing.T) {
	p1, p2 := net.Pipe()
	client := NewClientConn(p1)
	var n atomic.Int32
	workers := NewWorkers(func(wb *WriteBuf, _ *core.Thread, id uint64, data []byte) {
		if data == nil {
			return // connection closed
		}
		n.Add(1)
		wb.Write(bytes.ToUpper(data)).EndMsg()
	})
	go NewServerConn(p2).Run(workers.Submit)
	nmsgs := 1000
	nthreads := 11
	if testing.Short() || race.Enabled {
		nmsgs = 100
		nthreads = 5
	}
	var wg sync.WaitGroup
	clientThread := func() {
		session := client.NewClientSession()
		session.initSession() // raw writes below bypass PutCmd
		for range nmsgs {
			a := str.Random(1, 100)
			b := str.Random(1, 2*bufSize)
			session.WriteString(a)
			session.WriteString(b)
			session.EndMsg()
			data := session.read()
			assert.This(string(data)).Is(str.ToUpper(a + b))
		}
	}
	for range nthreads {
		wg.Go(clientThread)
	}
	wg.Wait()
	assert.T(t).This(n.Load()).Is(nmsgs * nthreads)
}

// TestConcurrentRequests checks that requests on one connection
// are handled concurrently
func TestConcurrentRequests(t *testing.T) {
	const nthreads = 3
	p1, p2 := net.Pipe()
	client := NewClientConn(p1)
	var barrier sync.WaitGroup
	workers := NewWorkers(func(wb *WriteBuf, _ *core.Thread, _ uint64, data []byte) {
		if data == nil {
			return // connection closed
		}
		barrier.Done()
		barrier.Wait() // hangs if the requests are not concurrent
		wb.Write(data).EndMsg()
	})
	go NewServerConn(p2).Run(workers.Submit)
	request := func() {
		session := client.NewClientSession()
		session.initSession() // raw writes below bypass PutCmd
		session.WriteString("x")
		session.EndMsg()
		assert.This(string(session.read())).Is("x")
	}
	for range 3 {
		barrier.Add(nthreads)
		var wg sync.WaitGroup
		for range nthreads {
			wg.Go(request)
		}
		wg.Wait()
	}
}

func TestEmptyMessage(t *testing.T) {
	p1, p2 := net.Pipe()
	p1.SetDeadline(time.Now().Add(5 * time.Second)) // fail rather than hang
	closed := make(chan bool, 1)
	workers := NewWorkers(func(_ *WriteBuf, _ *core.Thread, _ uint64, data []byte) {
		closed <- data == nil
	})
	sc := NewServerConn(p2)
	go sc.Run(workers.Submit)
	hdr := make([]byte, HeaderSize)
	sc.putHdr(hdr, 1, 0, true)
	_, err := p1.Write(hdr)
	assert.T(t).This(err).Is(nil)
	_, err = p1.Read(hdr)
	assert.T(t).This(err).Is(io.EOF) // server closed the connection
	assert.T(t).That(<-closed)       // and notified the handler
	assert.T(t).This(sc.err.Load()).Is("empty message")
}

// TestDisconnectReleases checks that an idle worker
// does not keep a closed connection in memory
func TestDisconnectReleases(t *testing.T) {
	p1, p2 := net.Pipe()
	closed := make(chan bool, 1)
	workers := NewWorkers(func(_ *WriteBuf, _ *core.Thread, _ uint64, data []byte) {
		closed <- data == nil
	})
	sc := NewServerConn(p2)
	go sc.Run(workers.Submit)
	const size = 100
	msg := make([]byte, HeaderSize+size)
	sc.putHdr(msg, 1, size, false) // not final
	_, err := p1.Write(msg)
	assert.T(t).This(err).Is(nil)
	p1.Close()
	assert.T(t).That(<-closed)
	wp := weak.Make(sc)
	sc = nil
	// retry because the worker may not be idle yet
	for i := 0; i < 100 && wp.Value() != nil; i++ {
		runtime.GC()
		time.Sleep(time.Millisecond)
	}
	assert.T(t).That(wp.Value() == nil)
}

// TestIdleWorkerThread checks that threads are usable when workers are reused
// and that idle workers do not keep request data in memory
func TestIdleWorkerThread(t *testing.T) {
	p1, p2 := net.Pipe()
	client := NewClientConn(p1)
	var sv weak.Pointer[core.Sviews] // set by the last request
	workers := NewWorkers(func(wb *WriteBuf, th *core.Thread, _ uint64, data []byte) {
		if data == nil {
			return // connection closed
		}
		th.Push(core.True) // would panic if the thread was still invalid
		x := new(core.Sviews)
		th.SetSviews(x)
		sv = weak.Make(x)
		wb.Write(data).EndMsg()
	})
	go NewServerConn(p2).Run(workers.Submit)
	session := client.NewClientSession()
	session.initSession() // raw writes below bypass PutCmd
	for range 20 {        // enough to reuse workers
		session.WriteString("x")
		session.EndMsg()
		assert.T(t).This(string(session.read())).Is("x")
	}
	// retry because the worker may not be idle yet
	for i := 0; i < 100 && sv.Value() != nil; i++ {
		runtime.GC()
		time.Sleep(time.Millisecond)
	}
	assert.T(t).That(sv.Value() == nil)
}

func TestLazySession(t *testing.T) {
	p1, _ := net.Pipe()
	client := NewClientConn(p1)
	session := client.NewClientSession()

	// a new session allocates nothing
	assert.T(t).That(!session.used)
	assert.T(t).That(session.id == 0)
	assert.T(t).That(session.WriteBuf.buf == nil)
	assert.T(t).That(len(client.rchs) == 0)

	// ending an unused session sends nothing and allocates nothing
	session.EndSession()
	assert.T(t).That(client.nextSession.Load() == 0)
	assert.T(t).That(len(client.rchs) == 0)

	// the first command allocates the session id, buffer, and channel
	session.PutCmd(0)
	assert.T(t).That(session.used)
	assert.T(t).That(session.id == 1)
	assert.T(t).That(session.WriteBuf.buf != nil)
	assert.T(t).That(len(client.rchs) == 1)

	// a later command does not allocate again
	session.PutCmd(0)
	assert.T(t).That(client.nextSession.Load() == 1)
}
