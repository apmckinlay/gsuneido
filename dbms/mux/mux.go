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
	lock        sync.Mutex
	nextSession atomic.Uint32 // the next session id
	closing     atomic.Bool   // set by Shutdown
}

type respch chan []byte

// NewClientConn creates a new client connection.
// This should be one to one with the underlying connection.
func NewClientConn(rw io.ReadWriteCloser) *ClientConn {
	m := ClientConn{rw: rw, rchs: make(map[uint32]respch)}
	go m.conn.reader(m.client)
	return &m
}

// Shutdown closes the connection deliberately,
// so unlike losing the connection, it is not fatal.
// The caller must be finished with all the connection's sessions.
// There must not be any requests in progress, because they would
// wait forever for a response, and sessions must not be used after this.
func (cc *ClientConn) Shutdown() {
	cc.closing.Store(true) // must be before Close, which ends the reader
	cc.Close()
}

type ServerConn struct {
	conn
	id uint32
}

type handler func(c *conn, id uint64, r []byte)

var nextServerConn atomic.Uint32

// NewServerConn creates a new server connection.
// The supplied handler will be called with each received message.
// For dbms server the handler is Workers.Submit
func NewServerConn(rw io.ReadWriteCloser) *ServerConn {
	connId := nextServerConn.Add(1)
	return &ServerConn{rw: rw, id: connId}
}

func (sc *ServerConn) Id() uint32 {
	return sc.id
}

func (sc *ServerConn) Run(h handler) {
	sc.conn.reader(func(sessionId uint32, data []byte) {
		h(&sc.conn, uint64(sc.id)<<32|uint64(sessionId), data)
	})
}

type ClientSession struct {
	cc  *ClientConn
	rch respch
	// used is only accessed by the goroutine using this session,
	// which is the same assumption as WriteBuf.
	used bool
	// ended is set by EndSession, also only accessed by that goroutine
	ended bool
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
	if cs.ended {
		panic("dbms client: session has ended")
	}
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
// The response channel is removed so any late response will be ignored.
// Using the session after this is an error. It must not start a new one
// because that would not have the same state on the server e.g. sandboxed.
func (cs *ClientSession) EndSession() {
	if !cs.used || cs.ended {
		cs.ended = true
		return
	}
	cs.PutCmd(commands.EndSession)
	cs.WriteBuf.EndMsg()
	cs.ended = true
	cs.cc.lock.Lock()
	defer cs.cc.lock.Unlock()
	delete(cs.cc.rchs, cs.WriteBuf.id)
}

// NewClientSession creates a new ClientSession on the same connection
func (cs *ClientSession) NewClientSession() *ClientSession {
	return cs.cc.NewClientSession()
}

func (cs *ClientSession) read() []byte {
	return <-cs.rch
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

// reader reads from one connection
// and calls handler when it has a complete message.
// client and server have different handlers.
// Any errors close the connection.
func (c *conn) reader(handler func(uint32, []byte)) {
	partial := make(map[uint32][]byte)
	hdr := make([]byte, HeaderSize)
	for {
		_, err := io.ReadFull(c.rw, hdr)
		if err != nil {
			c.err.Store(err.Error())
			break
		}
		size := int(binary.BigEndian.Uint32(hdr))
		sessionId := binary.BigEndian.Uint32(hdr[4:])
		buf := partial[sessionId] // nil (empty buf) if not found
		i := len(buf)
		if i+size > maxSize {
			c.err.Store("message size greater than max")
			break
		}
		buf = slc.Grow(buf, size)
		_, err = io.ReadFull(c.rw, buf[i:])
		if err != nil {
			c.err.Store(err.Error())
			break
		}
		if hdr[8] == 0 { //nolint
			partial[sessionId] = buf
		} else if hdr[8] == 1 {
			delete(partial, sessionId)
			if len(buf) == 0 {
				c.err.Store("empty message")
				break
			}
			handler(sessionId, buf) // process message
		} else {
			c.err.Store("bad final byte")
			break
		}
	}
	handler(0, nil) // notify handler
	c.Close()
}

func (cc *ClientConn) client(id uint32, data []byte) {
	// need to send id for client to pipeline messages
	if data == nil {
		if cc.closing.Load() {
			return
		}
		core.Fatal("lost connection:", cc.err.Load())
	}
	if ch := cc.getrch(id); ch != nil {
		ch <- data
	} else if id == 0 || id > cc.nextSession.Load() {
		cc.Close()
		core.Fatal("lost connection: response for invalid session", id)
	}
	// else ignore a late response for a session that has ended
}

// getrch returns nil if there is no such session, or it has ended
func (cc *ClientConn) getrch(id uint32) respch {
	cc.lock.Lock()
	defer cc.lock.Unlock()
	return cc.rchs[id]
}
