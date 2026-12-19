// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package dbms

import (
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/apmckinlay/gsuneido/options"
	"github.com/apmckinlay/gsuneido/util/str"
)

const helloSize = 50

// helloFlags is the position of the flags byte at the end of the hello.
// The text is truncated to leave room for it.
// Only the server sets flags, the client sends zero.
// Older builds ignore it since they only compare the start of the text.
const helloFlags = helloSize - 1

// helloNewPackFormat is the flag set by the server if its database uses
// the new pack format. The client must then pack values the same way
// since the records it builds (e.g. for output) are stored as is.
const helloNewPackFormat = 1

// isNewPackFormat returns whether the flags byte from the server's hello
// specifies the new pack format.
// It must be an exact comparison, not a bit test, because older builds
// may have text in this position e.g. ')' is 0x29 which has the low bit set.
func isNewPackFormat(flags byte) bool {
	return flags == helloNewPackFormat
}

// hello returns the initial connection message.
// Both the client and the server send and receive/check this message.
func hello() []byte {
	return buildHello(options.BuiltStr(), 0)
}

// serverHello returns the hello with the server's flags set
func serverHello(newPackFormat bool) []byte {
	var flags byte
	if newPackFormat {
		flags |= helloNewPackFormat
	}
	return buildHello(options.BuiltStr(), flags)
}

func buildHello(builtStr string, flags byte) []byte {
	buf := make([]byte, helloSize)
	copy(buf[:helloFlags], "Suneido "+builtStr+"\r\n")
	buf[helloFlags] = flags
	return buf
}

const helloTimeout = 500 * time.Millisecond

// checkHello is used by both the client and the server
func checkHello(conn net.Conn) string {
	errmsg, _ := readHello(conn)
	return errmsg
}

// readHello reads and checks the hello,
// returning an error message (or "") and the flags byte
func readHello(conn net.Conn) (string, byte) {
	var buf [helloSize]byte
	conn.SetReadDeadline(time.Now().Add(helloTimeout))
	n, err := io.ReadFull(conn, buf[:])
	var never time.Time
	conn.SetReadDeadline(never)
	if n == 0 {
		return "hello: timeout", 0
	}
	if n != helloSize || err != nil {
		return "hello: invalid response", 0
	}
	return parseHello(buf[:], options.BuiltDate, options.IgnoreVersion)
}

// parseHello checks a complete hello message against our built date,
// returning an error message (or "") and the flags byte
func parseHello(buf []byte, builtDate string, ignoreVersion bool) (string, byte) {
	s := string(buf[:helloFlags])
	if !strings.HasPrefix(s, "Suneido ") {
		return "hello: invalid response", 0
	}
	s = strings.TrimPrefix(s, "Suneido ")
	if noTime(s) != noTime(builtDate) && !ignoreVersion {
		return fmt.Sprintf("version mismatch (got %s, want %s)",
			noTime(s), noTime(builtDate)), 0
	}
	return "", buf[helloFlags]
}

func noTime(s string) string {
	s = str.BeforeFirst(s, ":")
	return str.BeforeLast(s, " ")
}
