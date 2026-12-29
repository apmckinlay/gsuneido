// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

//go:build !gui

package builtin

import (
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/apmckinlay/gsuneido/dbms"
	"github.com/apmckinlay/gsuneido/util/assert"
)

// TestHttpsClientReuse checks that separate HttpsClient calls
// reuse a connection, and that idle connections will time out
func TestHttpsClientReuse(t *testing.T) {
	cert, err := tls.X509KeyPair(dbms.ServerCert, dbms.ServerKey)
	assert.T(t).This(err).Is(nil)
	clientCAs := x509.NewCertPool()
	assert.T(t).That(clientCAs.AppendCertsFromPEM(dbms.ClientCert))
	var conns atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			io.Copy(w, r.Body)
		}))
	srv.TLS = &tls.Config{ // same as HttpsServer
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    clientCAs,
	}
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			conns.Add(1)
		}
	}
	srv.StartTLS()
	defer srv.Close()
	defer httpsClient().CloseIdleConnections()
	test := func(src string) {
		t.Helper()
		assert.T(t).This(callHttp(HttpsClient, srv.URL, src)).Is("abc")
		assert.T(t).Msg("connections").This(int(conns.Load())).Is(1)
	}
	for range 3 {
		test(`return http("POST", url, "abc").content`)
		test(`http("POST", url, "abc")
			{|r|
			result = ""
			while false isnt s = r.Read(100)
				result $= s
			}
			return result`)
	}
	transport := httpsClient().Transport.(*http.Transport)
	assert.T(t).That(transport.IdleConnTimeout > 0)
}
