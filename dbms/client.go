// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package dbms

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	_ "embed"
	"errors"
	"io"
	"math/rand"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	. "github.com/apmckinlay/gsuneido/core"
)

//go:embed server.crt
var ServerCert []byte

//go:embed client.crt
var ClientCert []byte

//go:embed client.key
var ClientKey []byte

var VersionMismatch func(string) // injected by gsuneido.go

func ConnectClient(addr string, port string) net.Conn {
	// Start with plain TCP connection to handle version mismatch
	conn, err := dialWithRetry(addr, port)
	if err != nil {
		checkServerStatus(addr, port)
		cantConnect(err.Error())
	}
	conn.Write(hello())
	errmsg, flags := readHello(conn)
	if errmsg != "" {
		if strings.HasPrefix(errmsg, "version mismatch") {
			clientVersionMismatch(conn)
		}
		cantConnect(errmsg)
	}
	// pack values with the server database's pack format
	SetNewPackFormat(isNewPackFormat(flags))
	// Upgrade to TLS after successful hello
	tlsConn := tls.Client(conn, clientTLSConfig())
	if err := tlsConn.Handshake(); err != nil {
		cantConnect("TLS handshake failed: " + err.Error())
	}
	return tlsConn
}

// clientTLSConfig pins the server via the embedded server cert
// and identifies this client via the embedded client key pair.
func clientTLSConfig() *tls.Config {
	caCertPool := x509.NewCertPool()
	ok := caCertPool.AppendCertsFromPEM(ServerCert)
	if !ok {
		cantConnect("Failed to append embedded cert to pool")
	}
	cert, err := tls.X509KeyPair(ClientCert, ClientKey)
	if err != nil {
		cantConnect("Failed to load embedded client key pair: " + err.Error())
	}
	return &tls.Config{
		RootCAs:      caCertPool,
		ServerName:   "localhost", // Must match CN or SAN
		Certificates: []tls.Certificate{cert},
	}
}

// dialWithRetry does DialTimeout with a retry
// partly to handle Windows Filtering Platform (WFP) used by security software
// which can cause the first dial to fail
func dialWithRetry(addr, port string) (net.Conn, error) {
	const timeout = 5 * time.Second
	const baseDelay = 10 * time.Millisecond
	target := net.JoinHostPort(addr, port)
	tries := 2
	for {
		conn, err := net.DialTimeout("tcp", target, timeout)
		if err == nil {
			return conn, nil
		}
		var netErr net.Error
		if tries--; tries <= 0 || !errors.As(err, &netErr) {
			return nil, err
		}
		time.Sleep(baseDelay + time.Duration(rand.Intn(5))*time.Millisecond)
	}
}

func clientVersionMismatch(conn net.Conn) {
	buf := make([]byte, 2)
	io.ReadFull(conn, buf)
	n := int(buf[0])<<8 | int(buf[1])
	if n == 0 {
		return
	}
	buf = make([]byte, n)
	io.ReadFull(conn, buf)
	VersionMismatch(string(buf))
}

func checkServerStatus(addr string, port string) {
	p, err := strconv.Atoi(port)
	if err != nil {
		return
	}
	url := "http://" + addr + ":" + strconv.Itoa(p+1) + "/"
	client := http.Client{Timeout: time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	buf := make([]byte, 1024)
	io.ReadFull(resp.Body, buf)
	if bytes.Contains(buf, []byte("Checking database ...")) {
		cantConnect("Database is being checked, please try again later")
	}
	if bytes.Contains(buf, []byte("Rebuilding database ...")) ||
		bytes.Contains(buf, []byte("Repairing database ...")) {
		cantConnect("Database is being repaired, please try again later")
	}
}

func cantConnect(s string) {
	Fatal("client: connect failed:", s)
}
