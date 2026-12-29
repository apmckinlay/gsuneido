// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"bufio"
	"context"
	"io"
	"log"
	"net"
	"strconv"
	"strings"
	"sync/atomic"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/str"
	"golang.org/x/time/rate"
)

func init() {
	ss := &SuClass{Lib: "builtin", Name: "SocketServer", MemBase: NewMemBase()}
	ss.Data["CallClass"] = &SuBuiltinMethodRaw{Fn: ssCallClass,
		BuiltinParams: BuiltinParams{
			ParamSpec: params("(name = nil, port = nil) :void")}}
	Global.Builtin("SocketServer", ss)
}

func ssCallClass(th *Thread, as *ArgSpec, this Value, args []Value) Value {
	guardSandbox(th, "SocketServer")
	if OnUIThread() {
		panic("SocketServer not allowed on UI thread")
	}
	name, port, as2 := ssArgs(th, as, this, args)
	class := this.(interface{ Class() *SuClass }).Class()
	sm := suServerMaster{SuInstance: class.New(th, as2)}
	sm.SetConcurrent() // since it will be shallow copied per connection thread
	sm.listen(th, ToStr(name), ToInt(port))
	return nil
}

func ssArgs(th *Thread, as *ArgSpec, this Value, args []Value) (
	name, port Value, as2 *ArgSpec) {
	name = this.Get(th, StrVal("Name"))
	port = this.Get(th, StrVal("Port"))
	ai := NewArgsIter(as, args)
	k, v := ai()
	if v != nil && k == nil {
		name = v
		k, v = ai()
		if v != nil && k == nil {
			port = v
			k, v = ai()
		}
	}
	n := len(as.Spec)
	names := make([]Value, 0, n)
	spec := make([]byte, 0, n)
	nargs := byte(0)
	for ; v != nil; k, v = ai() { // copy remaining args, extracting name & port
		if StrVal("name").Equal(k) {
			name = v
		} else if StrVal("port").Equal(k) {
			port = v
		} else {
			nargs++
			th.Push(v)
			if k != nil {
				spec = append(spec, byte(len(names)))
				names = append(names, k)
			}
		}
	}
	if name != nil {
		nargs++
		th.Push(name)
		spec = append(spec, byte(len(names)))
		names = append(names, StrVal("Name"))
	}
	if port != nil {
		nargs++
		th.Push(port)
		spec = append(spec, byte(len(names)))
		names = append(names, StrVal("Port"))
	}
	as2 = &ArgSpec{Nargs: nargs, Names: names, Spec: spec}
	if port == nil {
		panic("SocketServer: no port specified")
	}
	if name == nil {
		name = EmptyStr
	}
	return
}

type suServerMaster struct {
	*SuInstance
}

func (sm *suServerMaster) String() string {
	return "SocketServer master"
}

var nSocketServer atomic.Int32
var _ = AddInfo("server.nSocketServer", &nSocketServer)

var nSocketServerConn atomic.Int32
var _ = AddInfo("server.nSocketServerConn", &nSocketServerConn)

var socketServerLimiter = rate.NewLimiter(rate.Limit(64), 8) // ???
var socketServerContext = context.Background()

// ssmax is the maximum number of connections allowed for all SocketServer's
const ssmax = 500 // ???

func (sm *suServerMaster) listen(th *Thread, name string, port int) {
	nSocketServer.Add(1)
	addr := ":" + strconv.Itoa(port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		panic(err)
	}
	if fn := sm.Lookup(th, "Killer"); fn != nil {
		th.CallThis(fn, sm, &killer{kill: func() { ln.Close() }})
	}
	defer ln.Close()
	ctx := th.Context()
	ctx.SetConcurrent() // mark before sharing with the connection goroutines
	for {
		socketServerLimiter.Wait(socketServerContext)
		conn, err := ln.Accept()
		if err != nil {
			if strings.Contains(err.Error(), "use of closed network connection") {
				return
			}
			panic(err)
		}
		if nSocketServerConn.Load() > ssmax {
			log.Printf("SocketServer: too many connections, stopping (%d %s)",
				port, name)
			return
		}
		go sm.connect(name, conn, ctx) // goroutine per connection
	}
}

func (sm *suServerMaster) connect(name string, conn net.Conn, ctx ThreadContext) {
	nSocketServerConn.Add(1)
	client := suSocketClient{
		conn: conn.(*net.TCPConn), rdr: bufio.NewReader(conn),
		// no timeout to match jSuneido
	}
	sc := &suServerConnect{
		SuInstance: sm.SuInstance.Copy(), // copy of master per connection
		client:     client,
	}
	defer sc.close()
	th := ctx.NewThread()
	defer th.Close()
	th.Name = str.BeforeFirst(th.Name, " ") + " " + name
	if f := sc.Lookup(th, "Run"); f != nil {
		threads.add(th)
		defer func() {
			threads.remove(th.Num)
			if e := recover(); e != nil {
				LogUncaught(th, "SocketServer", e)
			}
		}()
		f.Call(th, sc, &ArgSpec0)
	}
}

type suServerConnect struct {
	*SuInstance
	client      suSocketClient
	manualClose bool
}

func (sc *suServerConnect) Lookup(th *Thread, method string) Value {
	if f, ok := socketServerMethods[method]; ok {
		return f
	}
	if f := sc.client.Lookup(th, method); f != nil {
		return f
	}
	return sc.SuInstance.Lookup(th, method)
}

func (sc *suServerConnect) writer() io.Writer {
	return sc.client.writer()
}

func (sc *suServerConnect) close() {
	if !sc.manualClose {
		sc.Close()
	}
}

func (sc *suServerConnect) Close() {
	if sc.client.conn == nil {
		return // already closed
	}
	nSocketServerConn.Add(-1)
	sc.client.conn.Close()
	sc.client.conn = nil
}

var socketServerMethods = methods("sockserv")

var _ = method(sockserv_RemoteUser, "() :string")

func sockserv_RemoteUser(this Value) Value {
	sc := this.(*suServerConnect)
	addr := sc.client.conn.RemoteAddr().String()
	return StrVal(str.BeforeLast(addr, ":"))
}

var _ = method(sockserv_ManualClose, "() :void")

func sockserv_ManualClose(this Value) Value {
	this.(*suServerConnect).manualClose = true
	return nil
}
