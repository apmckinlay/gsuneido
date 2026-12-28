// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/apmckinlay/gsuneido/compile"
	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
)

// callHttp runs Suneido code that uses http (one of the clients) and url
// and returns the result as a string
func callHttp(client func(*Thread, []Value) Value, url, src string) string {
	http := builtinVal("http", client, `(method, url,
		content = '', header = #(), timeout = 10, block = false)`)
	fn := compile.Constant("function (http, url) {" + src + "}")
	return AsStr((&Thread{}).Call(fn, http, StrVal(url)))
}

func TestHttpContentFunction(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/echo", func(w http.ResponseWriter, r *http.Request) {
		s, _ := io.ReadAll(r.Body)
		fmt.Fprint(w, r.Method, " ", r.ContentLength, " ", string(s))
	})
	for _, code := range []int{302, 307} {
		mux.HandleFunc(fmt.Sprint("/", code),
			func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				http.Redirect(w, r, "/echo", code)
			})
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()
	test := func(src, expected string) {
		t.Helper()
		assert.T(t).This(callHttp(HttpClient2, srv.URL, src)).Is(expected)
	}
	const abc = `s = "abc"; content = {|n/*unused*/| c = s[.. 1]; s = s[1 ..]; c };`

	test(`return http("POST", url $ "/echo", "abc").content`, "POST 3 abc")
	test(abc+`return http("POST", url $ "/echo", content).content`, "POST -1 abc")
	test(abc+`return http("POST", url $ "/echo", content,
		header: [Content_Length: 3]).content`, "POST 3 abc")
	test(abc+`http("POST", url $ "/echo", content)
		{|r| result = r.Read(100) }
		return result`, "POST -1 abc")
	test(abc+`try http("POST", url $ "/echo", content)
			{|r/*unused*/| throw "oops" }
		catch (e) return e`, "oops")

	// a function can't be called again for a redirect
	test(abc+`return http("POST", url $ "/302", content).content`, "GET 0 ")
	test(abc+`return http("POST", url $ "/307", content).status`, "307")

	test(`try http("POST", url $ "/echo", {|n/*unused*/| throw "oops" })
		catch (e) return e`,
		`HttpClient: Post "`+srv.URL+`/echo": HttpClient: "oops"`)
}

func TestHttpReaderException(t *testing.T) {
	th := &Thread{}
	st := th.GetState()
	fn := compile.Constant(`function (n/*unused*/) { throw "oops" }`)
	_, err := newReader(context.Background(), th, fn).call(10)
	assert.T(t).This(err.Error()).Is(`HttpClient: "oops"`)
	assert.T(t).That(th.GetState() == st)
}

// TestHttpReaderExpired checks that the content function
// is not called once the request has expired
func TestHttpReaderExpired(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	fn := compile.Constant(`function (n/*unused*/) { throw "called" }`)
	_, err := newReader(ctx, &Thread{}, fn).call(10)
	assert.T(t).This(err).Is(context.Canceled)
}

type panicBody struct{ io.ReadCloser }

func (panicBody) Read([]byte) (int, error) { panic("body panic") }

type panicBodyTransport struct{}

func (panicBodyTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err == nil {
		resp.Body = panicBody{resp.Body}
	}
	return resp, err
}

// TestHttpTransportPanic checks that panics from net/http
// can be caught by the caller, with and without a content function
func TestHttpTransportPanic(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			if r.URL.Path == "/redirect" {
				http.Redirect(w, r, "/", 302)
			}
		}))
	defer srv.Close()
	test := func(client *http.Client, path, block, expected string) {
		t.Helper()
		fn := func(th *Thread, args []Value) Value {
			return httpRequest(th, client, args)
		}
		for _, content := range []string{`"abc"`, `{|n/*unused*/| "" }`} {
			result := callHttp(fn, srv.URL+path, `
				try http("POST", url, `+content+`)`+block+`
				catch (e) return e
				return "no exception"`)
			assert.T(t).Msg(content, block).This(result).Is(expected)
		}
	}
	redirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		panic("redirect panic")
	}}
	test(redirect, "/redirect", "", "redirect panic")
	body := &http.Client{Transport: panicBodyTransport{}}
	test(body, "/", "", "body panic")
	test(body, "/", " {|r| r.Read(10) }", "body panic")
}

// earlyHandler handles requests where the server
// starts to respond before it reads the request body
type earlyHandler struct {
	done chan struct{}
}

func (h earlyHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	rc.EnableFullDuplex() // so HTTP/1 doesn't read the body before responding
	if r.URL.Path == "/never" {
		<-h.done
		return
	}
	io.WriteString(w, "foo")
	rc.Flush()
	switch r.URL.Path {
	case "/slow":
		time.Sleep(50 * time.Millisecond)
	case "/duplex":
		io.Copy(io.Discard, r.Body)
	case "/hang":
		<-h.done
	}
	io.WriteString(w, "bar")
}

// TestHttpContentFunctionThread checks that the content function does not run
// at the same time as anything else on the thread. It is best run with -race.
func TestHttpContentFunctionThread(t *testing.T) {
	file := filepath.ToSlash(filepath.Join(t.TempDir(), "copyto"))
	start := `
		file = {|mode, block| File("` + file + `", mode, block) }
		add = function (x, y) { x + y }
		work = {|n| x = 0; for ..n { x = add(x, 1) }; x }
		calls = 0
		content = {|n/*unused*/| ++calls; work(20); "x".Repeat(1000) }
		`
	const finish = `
		n = calls
		if work(10000) isnt 10000
			return "bad result"
		if calls isnt n
			return "content function was called after request finished"
		return result`
	test := func(client func(*Thread, []Value) Value, url string) {
		t.Helper()
		run := func(src, expected string) {
			t.Helper()
			result := callHttp(client, url, start+src+finish)
			assert.T(t).Msg(url, src).This(result).Is(expected)
		}
		for _, path := range []string{"/early", "/slow"} {
			post := `http("POST", url $ "` + path + `", content`
			run(`result = `+post+`).content`, "foobar")
			run(post+`)
				{|r|
				result = ""
				do
					{
					// only allowed to run during Read
					n = calls
					if work(1000) isnt 1000
						return "bad result in block"
					if calls isnt n
						return "content function was called during block"
					if false isnt s = r.Read(100)
						result $= s
					} while s isnt false
				}`, "foobar")
			run(`try `+post+`) {|r/*unused*/| throw "oops" }
				catch (e) result = e`, "oops")
		}
		// the function throws, before or after the response
		run(`try http("POST", url $ "/early",
				{|n/*unused*/| add(1, add(2, throw "oops")) })
			catch { }
			result = "done"`, "done")
		// the server needs the rest of the request to finish responding
		run(`result = http("POST", url $ "/duplex",
			{|n/*unused*/| ++calls < 100 ? "x".Repeat(1000) : "" }).content`,
			"foobar")
		run(`http("POST", url $ "/duplex",
			{|n/*unused*/| ++calls < 100 ? "x".Repeat(1000) : "" })
			{|r|
			result = ""
			while false isnt s = r.Read(100)
				result $= s
			}`, "foobar")
		run(`file("w") {|f|
				http("POST", url $ "/duplex",
					{|n/*unused*/| ++calls < 100 ? "x".Repeat(1000) : "" })
					{|r| r.CopyTo(f) }
				}
			file("r") {|f| result = f.Read() }`, "foobar")
		// using the response after the block
		run(`http("POST", url $ "/early", content) {|r| resp = r }
			try resp.Read(100)
			catch { }
			result = "done"`, "done")
		// the block does not read the whole response
		run(`http("POST", url $ "/hang", content) {|r| result = r.Read(3) }`,
			"foo")
		run(`try http("POST", url $ "/never", content, timeout: 1)
			catch (e) result = e.Has?("deadline exceeded")`, "true")
		// the timeout expires while the content function is running
		run(`try http("POST", url $ "/never",
				{|n/*unused*/| ++calls; Thread.Sleep(1200); "x" }, timeout: 1)
			catch (e) result = e.Has?("deadline exceeded") $ calls`, "true1")
	}

	h := earlyHandler{done: make(chan struct{})}
	srv := httptest.NewServer(h)
	defer srv.Close()
	test(HttpClient2, srv.URL)

	srv2 := httptest.NewUnstartedServer(h)
	srv2.EnableHTTP2 = true
	srv2.StartTLS()
	defer srv2.Close()
	defer close(h.done)
	test(func(th *Thread, args []Value) Value {
		return httpRequest(th, srv2.Client(), args)
	}, srv2.URL)
}
