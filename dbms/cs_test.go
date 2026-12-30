// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

//go:build !gui

package dbms

import (
	"crypto/tls"
	"crypto/x509"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/dbms/mux"
	"github.com/apmckinlay/gsuneido/options"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestClientServer(t *testing.T) {
	// trace.Set(int(trace.ClientServer))
	Global.TestDef("Auth", &SuBuiltinRaw{
		Fn: func(th *Thread, as *ArgSpec, args []Value) Value {
			th.NewPerms().AddTable("tables", "read")
			th.Perms().AddTable("tmp", "read")
			return True
		},
		ParamSpec: ParamSpecAt})
	defer Global.UnloadAll()
	options.BuiltDate = "Dec 29 2020 12:34"
	db := db19.CreateDb(stor.HeapStor(8192))
	db19.StartConcur(db, 50*time.Millisecond)
	defer db.Close()
	dbmsLocal := NewDbmsLocal(db)
	dbmsLocal.AdminTest("create tmp (k) key(k)")
	var rb RecordBuilder
	rb.Add(One)
	ut := db.NewUpdateTran(AllPerms)
	ut.Output(nil, "tmp", rb.Build())
	ut.Commit()
	th := &Thread{}
	th.SetPerms(AllPerms)
	getArgs := SuObjectOf(SuStr("tmp"))
	_, _, _, expectedOff := dbmsLocal.Get(th, getArgs, Only)
	assert.T(t).That(expectedOff != 0)
	p1, p2 := net.Pipe()
	workers := mux.NewWorkers(doRequest)
	go newServerConn(dbmsLocal, p1, serverTLSConfig(), workers)
	// Exchange hello over plain connection
	errmsg := checkHello(p2)
	assert.This(errmsg).Is("")
	p2.Write(hello())
	// Upgrade client side to TLS
	tlsConn := tls.Client(p2, clientTLSConfig())
	if err := tlsConn.Handshake(); err != nil {
		panic(err)
	}
	c := NewDbmsClient(tlsConn)
	ses := c.NewSession()
	ses.Auth(&Thread{}, &SuObject{})
	args := SuObjectOf(SuStr("tables sort table"))
	ses.Get(nil, args, Next)

	check := func(row Row, hdr *Header, table string, off uint64) {
		t.Helper()
		assert.T(t).This(table).Is("tmp")
		assert.T(t).This(off).Is(expectedOff)
		assert.T(t).This(row.GetVal(hdr, "k", nil, nil)).Is(One)
	}
	check(ses.Get(nil, getArgs, Only))
	tran := ses.Transaction(false, nil)
	check(tran.Get(nil, getArgs, Only))
	q := tran.Query(nil, "tmp", nil)
	hdr := q.Header()
	row, table, off := q.Get(nil, Next)
	check(row, hdr, table, off)
	row, _, off = q.Get(nil, Next)
	assert.T(t).That(row.Eof())
	assert.T(t).This(off).Is(uint64(0))
	q.Close()
	cur := ses.Cursor(nil, "tmp", nil, nil)
	hdr = cur.Header()
	row, table, off = cur.Get(nil, tran, Next)
	check(row, hdr, table, off)
	row, _, off = cur.Get(nil, tran, Next)
	assert.T(t).That(row.Eof())
	assert.T(t).This(off).Is(uint64(0))
	cur.Close()
	assert.T(t).This(tran.Complete()).Is("")

	ses2 := c.NewSession()
	ses2.Get(nil, args, Prev)
	ses2.CloseConn()

	time.Sleep(25 * time.Millisecond)
}

func TestTLSPinning(t *testing.T) {
	assert := assert.T(t)
	// with the expected certs on both ends, the connection is established
	assert.That(tryHandshake(serverTLSConfig(), clientTLSConfig()))
	// a client without a client certificate (i.e. built before mutual
	// pinning was added) is rejected by the server
	assert.That(!tryHandshake(serverTLSConfig(), oldClientConfig()))
	// a client with a certificate the server does not trust is rejected
	serverPair, err := tls.X509KeyPair(ServerCert, ServerKey)
	assert.That(err == nil)
	assert.That(!tryHandshake(serverTLSConfig(), &tls.Config{
		InsecureSkipVerify: true,
		Certificates:       []tls.Certificate{serverPair},
	}))
	// a server with a certificate the client does not trust is rejected
	clientPair, err := tls.X509KeyPair(ClientCert, ClientKey)
	assert.That(err == nil)
	assert.That(!tryHandshake(&tls.Config{
		Certificates: []tls.Certificate{clientPair},
	}, clientTLSConfig()))
}

// oldClientConfig is like clientTLSConfig but without a client certificate
func oldClientConfig() *tls.Config {
	caCertPool := x509.NewCertPool()
	ok := caCertPool.AppendCertsFromPEM(ServerCert)
	if !ok {
		panic("failed to append embedded cert to pool")
	}
	return &tls.Config{
		RootCAs:    caCertPool,
		ServerName: "localhost",
	}
}

// tryHandshake attempts a TLS handshake over TCP loopback.
// It returns true only if both ends accept the connection.
// Both ends must be checked because, with TLS 1.3, a client can finish
// its own handshake before the server has validated its certificate.
// It uses TCP rather than net.Pipe so a rejected handshake can't deadlock
// on writing the alert.
func tryHandshake(serverConfig, clientConfig *tls.Config) bool {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	assert.That(err == nil)
	defer l.Close()
	srvErr := make(chan error, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			srvErr <- err
			return
		}
		sconn := tls.Server(conn, serverConfig)
		srvErr <- sconn.Handshake()
		sconn.Close()
	}()
	conn, err := net.Dial("tcp", l.Addr().String())
	assert.That(err == nil)
	cconn := tls.Client(conn, clientConfig)
	err = cconn.Handshake()
	serr := <-srvErr
	cconn.Close()
	return err == nil && serr == nil
}

var A atomic.Bool
var M sync.Mutex

func BenchmarkOne(b *testing.B) {
	for b.Loop() {
		func() {
			if A.Load() {
				M.Lock()
				defer M.Unlock()
			}
		}()
	}
}

func BenchmarkTwo(b *testing.B) {
	for b.Loop() {
		func() {
			M.Lock()
			defer M.Unlock()
		}()
	}
}
