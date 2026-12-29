// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/dbms"
	"github.com/apmckinlay/gsuneido/util/hacks"
	"github.com/apmckinlay/gsuneido/util/str"
)

var _ = builtin(HttpClient2, `(method :string, url :string,
	content = '', header = #(), timeout = 60, block = false) :object|void`)

// HttpClient2 is a wrapper around Go net/http
func HttpClient2(th *Thread, args []Value) Value {
	guardSandbox(th, "HttpClient2")
	return httpRequest(th, http.DefaultClient, args)
}

var _ = builtin(HttpsClient, `(method :string, url :string,
	content = '', header = #(), timeout = 60, block = false) :void|object`)

// HttpsClient makes an HTTPS request using the embedded cert
func HttpsClient(th *Thread, args []Value) Value {
	guardSandbox(th, "HttpsClient")
	url := ToStr(args[1])
	if len(url) < 8 || !strings.EqualFold(url[:8], "https://") {
		panic("HttpsClient: URL must start with 'https://', got " + url)
	}
	return httpRequest(th, httpsClient(), args)
}

// httpsClient returns the client shared by all HttpsClient calls.
// It must be shared for connections to be reused,
// because each http.Transport has its own pool of idle connections.
var httpsClient = sync.OnceValue(func() *http.Client {
	caCertPool := x509.NewCertPool()
	ok := caCertPool.AppendCertsFromPEM(dbms.ServerCert)
	if !ok {
		panic("Failed to append embedded cert to pool")
	}
	cert, err := tls.X509KeyPair(dbms.ClientCert, dbms.ClientKey)
	if err != nil {
		panic("Failed to load embedded client key pair: " + err.Error())
	}
	return &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs:      caCertPool,
				ServerName:   "localhost", // Must match CN or SAN
				Certificates: []tls.Certificate{cert},
			},
			// the default is no limit
			IdleConnTimeout: 90 * time.Second, // same as http.DefaultTransport
		},
	}
})

func httpRequest(th *Thread, client *http.Client, args []Value) Value {
	method := ToStr(args[0])
	url := ToStr(args[1])
	to := time.Duration(ToInt(args[4])) * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), to)
	defer cancel()

	var rdr io.Reader
	var fnrdr *reader
	if isFunction(args[2]) {
		fnrdr = newReader(ctx, th, args[2])
		rdr = fnrdr
	} else if content := ToStr(args[2]); content != "" {
		rdr = strings.NewReader(content)
	}

	req, err := http.NewRequestWithContext(ctx, method, url, rdr)
	hck(err)
	req.Header.Set("User-Agent", "Suneido")
	cl := addHeader(req.Header, args[3])
	if cl != -1 {
		req.ContentLength = cl
	}

	var resp *http.Response
	fnrdr.wait(th, func() { resp, err = client.Do(req) })
	hck(err)
	defer resp.Body.Close()
	if fnrdr != nil {
		defer cancel() // before Body.Close, which may wait for fnrdr.Read
	}
	if block := args[5]; block != False {
		th.Call(block, &suHttpResponse{resp: resp, fnrdr: fnrdr})
		return nil
	} else {
		var body []byte
		fnrdr.wait(th, func() { body, err = io.ReadAll(resp.Body) })
		hck(err)
		return &suHttpResponse{resp: resp, body: hacks.BStoS(body)}
	}
}

func addHeader(header http.Header, h Value) (contentLength int64) {
	contentLength = -1
	if hdr, ok := h.ToContainer(); ok {
		it := hdr.Iter2(false, true)
		for k, v := it(); k != nil; k, v = it() {
			key := strings.ReplaceAll(ToStr(k), "_", "-")
			if str.EqualIgnoreCase(key, "Content-Length") {
				contentLength = int64(ToInt(v))
			}
			if vals, ok := v.ToContainer(); ok {
				list := make([]string, vals.ListSize())
				for i := 0; i < vals.ListSize(); i++ {
					list[i] = AsStr(vals.ListGet(i))
				}
				header[key] = list
			} else {
				header[key] = []string{AsStr(v)}
			}
		}
	}
	return
}

func hck(err error) {
	if err != nil {
		panic("HttpClient: " + err.Error())
	}
}

// reader adapts a Suneido callable to io.Reader.
//
// net/http calls Read from another goroutine, possibly even after Do returns
// e.g. if the server responds without reading the whole request.
// But a Thread can only be used by one goroutine at a time.
// So Read passes the request to the thread's own goroutine,
// which handles it while it is waiting for net/http (see wait).
//
// NOTE: The request timeout does not interrupt the callable.
// If it is running when the timeout expires, the request does not return
// until the callable does. So if it blocks forever, so does the request
// e.g. reading from a Pipe (no timeout) where the writer has stalled.
// A future improvement could be for the timeout to cancel blocking reads.
type reader struct {
	ctx  context.Context
	th   *Thread
	fn   Value
	reqs chan readReq
}

type readReq struct {
	n     int
	reply chan<- readReply
}

type readReply struct {
	s   string
	err error
}

func newReader(ctx context.Context, th *Thread, fn Value) *reader {
	return &reader{ctx: ctx, th: th, fn: fn, reqs: make(chan readReq)}
}

// Read is called by net/http
func (r *reader) Read(buf []byte) (int, error) {
	reply := make(chan readReply, 1) // buffered so call doesn't have to wait
	select {
	case r.reqs <- readReq{n: len(buf), reply: reply}:
	case <-r.ctx.Done():
		return 0, r.ctx.Err()
	}
	select {
	case rep := <-reply:
		n := copy(buf, rep.s)
		if n == 0 && rep.err == nil {
			return 0, io.EOF
		}
		return n, rep.err
	case <-r.ctx.Done():
		return 0, r.ctx.Err()
	}
}

// wait runs f, which should be a blocking net/http operation.
// Meanwhile, it handles Read's because f may depend on sending more content.
// If there is no reader, or th is not its thread, it just runs f.
func (r *reader) wait(th *Thread, f func()) {
	if r == nil || th != r.th {
		f()
		return
	}
	var panicked any
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		defer func() { panicked = recover() }()
		f()
	}()
	for {
		select {
		case <-finished:
			if panicked != nil {
				panic(panicked) // so the caller can catch it
			}
			return
		case req := <-r.reqs:
			s, err := r.call(req.n)
			req.reply <- readReply{s: s, err: err}
		}
	}
}

// call runs the Suneido callable. It must be on the thread's goroutine.
func (r *reader) call(n int) (s string, err error) {
	// Read's select may send a request even if the context is done
	if err := r.ctx.Err(); err != nil {
		return "", err
	}
	defer r.th.RestoreState(r.th.GetState()) // like a Suneido catch
	defer func() {
		if e := recover(); e != nil {
			err = fmt.Errorf("HttpClient: %v", e)
		}
	}()
	return ToStr(r.th.Call(r.fn, IntVal(n))), nil
}

//-------------------------------------------------------------------

// suHttpResponse wraps an http.Response for Suneido to access
// @immutable
type suHttpResponse struct {
	ValueBase[suHttpResponse]
	resp  *http.Response
	body  string
	fnrdr *reader // nil if the content is not a function
}

// respBody reads the response body,
// handling requests for content while it is waiting
type respBody struct {
	th *Thread
	hr *suHttpResponse
}

func (rb respBody) Read(buf []byte) (n int, err error) {
	rb.hr.fnrdr.wait(rb.th, func() {
		n, err = rb.hr.resp.Body.Read(buf)
	})
	return
}

var _ Value = (*suHttpResponse)(nil)

func (hr *suHttpResponse) Equal(other any) bool {
	return hr == other
}

func (hr *suHttpResponse) Lookup(_ *Thread, method string) Value {
	return suHttpResponseMethods[method]
}

func (hr *suHttpResponse) SetConcurrent() {
	// safe
}

func (hr *suHttpResponse) Get(_ *Thread, k Value) Value {
	key := ToStr(k)
	switch key {
	case "status":
		return IntVal(hr.resp.StatusCode)
	case "proto":
		return StrVal(hr.resp.Proto)
	case "header": // DEPRECATED
		var sb strings.Builder
		fmt.Fprintln(&sb, hr.resp.Proto, hr.resp.Status)
		hr.resp.Header.Write(&sb)
		return StrVal(sb.String())
	case "content", "body":
		return StrVal(hr.body)
	default:
		key = strings.ReplaceAll(key, "_", "-")
		v := hr.resp.Header[key]
		if len(v) == 1 {
			return StrVal(v[0])
		} else if len(v) > 1 {
			return SuObjectOfStrs(v)
		}
	}
	return EmptyStr
}

var suHttpResponseMethods = methods("resp")

var _ = method(resp_Read, "(n) :false|string")

func resp_Read(th *Thread, this Value, args []Value) Value {
	rdr := respBody{th: th, hr: this.(*suHttpResponse)}
	n := ToInt(args[0])
	if n > readMax {
		panic("HttpClient: Read too large")
	}
	buf := make([]byte, n)
	nr, err := rdr.Read(buf)
	if nr > 0 {
		return StrVal(hacks.BStoS(buf[:nr]))
	}
	if err != nil {
		if err == io.EOF {
			return False
		}
		panic(fmt.Sprint("HttpClient: ", err))
	}
	return EmptyStr
}

var _ = method(resp_CopyTo, "(dest, nbytes = false) :number")

func resp_CopyTo(th *Thread, this Value, args []Value) Value {
	rd := respBody{th: th, hr: this.(*suHttpResponse)}
	return CopyTo(th, rd, args[0], args[1])
}
