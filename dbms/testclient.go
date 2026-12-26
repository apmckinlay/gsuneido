// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

//go:build !gui

package dbms

import (
	"crypto/tls"
	"net"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/dbms/mux"
)

// TestClient returns a client session connected to an in-process server
// for the given dbms. It is for tests in other packages.
// The caller must define Auth (see Global.TestDef) to give permissions.
//
// The caller must call the returned cleanup function, once,
// after it is finished with the client and before closing the database.
// It shuts down the connection and the server workers,
// and aborts any transactions the client left open.
func TestClient(dbms *DbmsLocal) (client IDbms, cleanup func()) {
	p1, p2 := net.Pipe()
	workers := mux.NewWorkers(doRequest)
	serverDone := make(chan *serverConn, 1)
	go func() {
		serverDone <- newServerConn(dbms, p1, serverTLSConfig(), workers)
	}()
	closeConn := func() { p2.Close() }
	cleanup = func() {
		closeConn()
		sc := <-serverDone // after this, nothing will submit to the workers
		workers.Stop()     // waits for the connection to be removed from serverConns
		if sc != nil {
			// The server leaves these to time out because of the locking required,
			// but here the workers have stopped so nothing else is using them.
			for _, ss := range sc.sessions {
				ss.abort()
			}
		}
	}
	ok := false
	defer func() {
		if !ok {
			cleanup()
		}
	}()
	if errmsg := checkHello(p2); errmsg != "" {
		panic(errmsg)
	}
	p2.Write(hello())
	conn := tls.Client(p2, clientTLSConfig())
	if err := conn.Handshake(); err != nil {
		panic(err)
	}
	dc := NewDbmsClient(conn)
	closeConn = dc.cc.Shutdown
	ses := dc.NewSession()
	if !ses.Auth(&Thread{}, &SuObject{}) {
		panic("TestClient: Auth failed")
	}
	ok = true
	return ses, cleanup
}
