// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"bufio"
	"io"
	"net"
	"runtime"
	"strings"
	"testing"
	"time"
	"weak"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
)

// leftover leaves a value on the stack above sp,
// higher than where the arguments for the next call will go
func leftover(th *Thread) weak.Pointer[SuObject] {
	ob := &SuObject{}
	for range 3 {
		th.Push(Zero)
	}
	th.Push(ob)
	for range 4 {
		th.Pop()
	}
	return weak.Make(ob)
}

type testDest struct {
	Value
	sb strings.Builder
}

func (d *testDest) writer() io.Writer {
	return &d.sb
}

// TestSocketReadReleases checks that a thread blocked reading a socket
// does not keep left over stack values in memory.
func TestSocketReadReleases(t *testing.T) {
	assert := assert.T(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	assert.That(err == nil)
	defer ln.Close()
	connect := func() (*suSocketClient, net.Conn) {
		conn, err := net.Dial("tcp", ln.Addr().String())
		assert.That(err == nil)
		peer, err := ln.Accept()
		assert.That(err == nil)
		return &suSocketClient{conn: conn.(*net.TCPConn),
			rdr: bufio.NewReader(conn)}, peer
	}
	readline := func(th *Thread, sc Value) Value {
		return th.CallLookup(sc, "Readline")
	}

	// test sends before, reads a line, and then calls read.
	// after is not sent until the left over value is released,
	// so read is blocked until then.
	test := func(before, after, expected string,
		read func(th *Thread, sc Value) Value) {
		t.Helper()
		sc, peer := connect()
		defer sc.conn.Close()
		defer peer.Close()
		th := NewThread(nil, nil)
		io.WriteString(peer, "first\r\n"+before)
		assert.This(readline(th, sc)).Is(SuStr("first"))
		// the data may arrive separately, so wait for it to be buffered
		_, err := sc.rdr.Peek(len(before))
		assert.That(err == nil)
		assert.This(sc.rdr.Buffered()).Is(len(before))

		wp := leftover(th)
		released := make(chan bool, 1)
		go func() {
			for range 100 {
				runtime.GC()
				if wp.Value() == nil {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			released <- wp.Value() == nil
			io.WriteString(peer, after)
			peer.Close()
		}()
		assert.This(read(th, sc)).Is(SuStr(expected))
		assert.True(<-released)
		runtime.KeepAlive(th)
	}
	read := func(th *Thread, sc Value) Value {
		return th.CallLookup(sc, "Read", IntVal(3))
	}
	copyTo := func(args ...Value) func(th *Thread, sc Value) Value {
		return func(th *Thread, sc Value) Value {
			dest := &testDest{}
			th.CallLookup(sc, "CopyTo", append([]Value{dest}, args...)...)
			return SuStr(dest.sb.String())
		}
	}
	test("", "abc\r\n", "abc", readline)
	test("a", "bc\r\n", "abc", readline) // partial line already buffered
	test("", "abc", "abc", read)
	test("a", "bc", "abc", read)
	test("", "abcd", "abc", copyTo(IntVal(3)))
	test("a", "bcd", "abcd", copyTo())
}
