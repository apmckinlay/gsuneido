// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

// Package mux handles multiple concurrent requests & responses
// over a single connection.
package mux

import (
	"encoding/binary"
	"io"
	"sync"
	"sync/atomic"

	"github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/core/trace"
	"github.com/apmckinlay/gsuneido/dbms/commands"
	"github.com/apmckinlay/gsuneido/util/atomics"
	"github.com/apmckinlay/gsuneido/util/slc"
)

const HeaderSize = 4 + 4 + 1 /* size + id + final */

type conn struct {
	rw    io.ReadWriteCloser // the underlying connection
	err   atomics.String
	wlock sync.Mutex       // used by write to keep header and data together
	hdr   [HeaderSize]byte // used by write, guarded by wlock
	// rhdr and partial are used by readMsg.
	// Only one goroutine at a time may read.
	rhdr    [HeaderSize]byte
	partial map[uint32][]byte // incomplete messages per session id
}

func (c *conn) Close() {
	// if err := c.err.Load(); err != "" && err != "EOF" {
	// 	log.Println("mux:", err)
	// }
	c.rw.Close()
}

type ClientConn struct {
	rchs map[uint32]respch // response channel per id, guarded by lock
	conn
	// reading is a lock (send to acquire, receive to release)
	// held by the session that is currently reading the connection.
	// It is a channel so sessions can wait for it or their response.
	// There is no separate reader goroutine, a waiting session reads
	// for itself (and delivers other sessions' responses to their rch)
	// to avoid a goroutine handoff on every response.
	reading     chan struct{}
	lock        sync.Mutex
	nextSession atomic.Uint32 // the next session id
}

type respch chan []byte

// NewClientConn creates a new client connection.
// This should be one to one with the underlying connection.
func NewClientConn(rw io.ReadWriteCloser) *ClientConn {
	return &ClientConn{rw: rw, rchs: make(map[uint32]respch),
		partial: make(map[uint32][]byte), reading: make(chan struct{}, 1)}
}

type ServerConn struct {
	conn
	id uint32
}

var nextServerConn atomic.Uint32

// NewServerConn creates a new server connection.
// Use Workers.Serve to handle its requests.
func NewServerConn(rw io.ReadWriteCloser) *ServerConn {
	connId := nextServerConn.Add(1)
	return &ServerConn{rw: rw, id: connId, partial: make(map[uint32][]byte)}
}

func (sc *ServerConn) Id() uint32 {
	return sc.id
}

type ClientSession struct {
	cc  *ClientConn
	rch respch
	// used is only accessed by the goroutine using this session,
	// which is the same assumption as WriteBuf.
	used bool
	ReadWrite
}

// NewClientSession returns a new ClientSession.
// The WriteBuf, session id, and response channel are allocated lazily
// on first use (see PutCmd) so sessions that are created but never used
// cost nothing on the client or the server.
func (cc *ClientConn) NewClientSession() *ClientSession {
	return &ClientSession{cc: cc}
}

// PutCmd lazily initializes the session, then writes a command.
func (cs *ClientSession) PutCmd(cmd commands.Command) *WriteBuf {
	cs.initSession()
	return cs.WriteBuf.PutCmd(cmd)
}

// initSession allocates the session id and registers the response channel.
// The lock guards the shared rchs map, not cs.used.
func (cs *ClientSession) initSession() {
	if cs.used {
		return
	}
	cc := cs.cc
	cc.lock.Lock()
	defer cc.lock.Unlock()
	sessionId := cc.nextSession.Add(1)
	cs.rch = make(respch, 1)
	cs.WriteBuf = *newWriteBuf(&cc.conn, sessionId)
	cc.rchs[sessionId] = cs.rch
	cs.used = true
}

// EndSession ends the session. If the session was never used
// (no command was written) nothing is sent, since the server has
// no session state to clean up.
func (cs *ClientSession) EndSession() {
	if !cs.used {
		return
	}
	cs.PutCmd(commands.EndSession)
	cs.WriteBuf.EndMsg()
}

// NewClientSession creates a new ClientSession on the same connection
func (cs *ClientSession) NewClientSession() *ClientSession {
	return cs.cc.NewClientSession()
}

// read waits for the response to this session's request.
// If no other session is reading the connection, it reads it itself,
// delivering other sessions' responses, until it gets its own.
func (cs *ClientSession) read() []byte {
	cc := cs.cc
	select {
	case data := <-cs.rch: // delivered by another session
		return data
	case cc.reading <- struct{}{}: // we are now the reader
	}
	defer func() { <-cc.reading }()
	select {
	case data := <-cs.rch: // delivered before we became the reader
		return data
	default:
	}
	for {
		id, data := cc.readMsg()
		if data == nil {
			core.Fatal("lost connection:", cc.err.Load())
		}
		if id == cs.id {
			return data
		}
		cc.getrch(id) <- data // buffered, at most one outstanding response
	}
}

// Request is used by DbmsClient.
// It does Flush and GetBool for the result.
// If the result is false, it does GetStr for the error and panics with it.
func (cs *ClientSession) Request() {
	cs.EndMsg()
	cs.ReadBuf.buf = cs.read()
	if !cs.GetBool() {
		err := cs.GetStr()
		trace.ClientServer.Println(err)
		panic(err + " (from server)")
	}
}

// write is called by writeBuffer to send part of a message.
// final should be true for the last write of a message.
// If the sender can leave HeaderSize bytes of space at the start of data,
// then it can pass hdrSpace = true, and header & data can be written together.
func (c *conn) write(id uint32, data []byte, hdrSpace, final bool) {
	c.wlock.Lock()
	defer c.wlock.Unlock()
	var err error
	if hdrSpace {
		c.putHdr(data, id, len(data)-HeaderSize, final)
		_, err = c.rw.Write(data)
	} else {
		c.putHdr(c.hdr[:], id, len(data), final)
		_, err = c.rw.Write(c.hdr[:])
		if err == nil {
			_, err = c.rw.Write(data)
		}
	}
	if err != nil {
		c.err.Store(err.Error())
		c.Close()
		return
	}
}

func (*conn) putHdr(buf []byte, id uint32, size int, final bool) {
	binary.BigEndian.PutUint32(buf, uint32(size))
	binary.BigEndian.PutUint32(buf[4:], id)
	if final {
		buf[8] = 1
	} else {
		buf[8] = 0
	}
}

// maxSize is the maximum message size.
// It must allow for a maximum size (1 mb) record plus overhead,
// and for GetBatch, up to 64 kb of preceding rows.
const maxSize = (1024 + 128) * 1024

// readMsg reads from the connection until it has a complete message.
// It returns a nil message for any error (after recording it).
func (c *conn) readMsg() (uint32, []byte) {
	hdr := c.rhdr[:]
	for {
		_, err := io.ReadFull(c.rw, hdr)
		if err != nil {
			c.err.Store(err.Error())
			return 0, nil
		}
		size := int(binary.BigEndian.Uint32(hdr))
		sessionId := binary.BigEndian.Uint32(hdr[4:])
		buf := c.partial[sessionId] // nil (empty buf) if not found
		i := len(buf)
		if i+size > maxSize {
			c.err.Store("message size greater than max")
			return 0, nil
		}
		buf = slc.Grow(buf, size)
		_, err = io.ReadFull(c.rw, buf[i:])
		if err != nil {
			c.err.Store(err.Error())
			return 0, nil
		}
		if hdr[8] == 0 { //nolint
			c.partial[sessionId] = buf
		} else if hdr[8] == 1 {
			delete(c.partial, sessionId)
			if len(buf) == 0 {
				c.err.Store("empty message")
				return 0, nil
			}
			return sessionId, buf
		} else {
			c.err.Store("bad final byte")
			return 0, nil
		}
	}
}

func (cc *ClientConn) getrch(id uint32) respch {
	cc.lock.Lock()
	defer cc.lock.Unlock()
	ch, ok := cc.rchs[id]
	if !ok {
		cc.err.Store("no chan for id")
		cc.Close()
	}
	return ch
}
