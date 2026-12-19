// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package dbms

import (
	"testing"

	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestHelloFlags(t *testing.T) {
	const builtDate = "Dec 29 2020 12:34"
	const builtStr = builtDate + " (go1.99.9 linux/amd64 with a long suffix)"
	test := func(flags byte) {
		t.Helper()
		msg := buildHello(builtStr, flags)
		assert.T(t).This(len(msg)).Is(helloSize)
		errmsg, f := parseHello(msg, builtDate, false)
		assert.T(t).This(errmsg).Is("")
		assert.T(t).This(f).Is(flags)
	}
	test(0)
	test(helloNewPackFormat)

	assert.T(t).This(hello()[helloFlags]).Is(byte(0))
	assert.T(t).This(serverHello(false)[helloFlags]).Is(byte(0))
	assert.T(t).This(serverHello(true)[helloFlags]).Is(byte(helloNewPackFormat))
}

// TestHelloLegacy checks that text from an older build
// in the flags position is not taken as the new pack format
func TestHelloLegacy(t *testing.T) {
	const builtDate = "Dec 29 2020 12:34"
	test := func(msg []byte, expected bool) {
		t.Helper()
		errmsg, flags := parseHello(msg, builtDate, false)
		assert.T(t).This(errmsg).Is("")
		assert.T(t).This(isNewPackFormat(flags)).Is(expected)
	}
	test(buildHello(builtDate, 0), false)
	test(buildHello(builtDate, helloNewPackFormat), true)

	// older builds filled the entire message with text
	text := "Suneido " + builtDate + " (go1.99.9 linux/amd64 with a long suffix)"
	legacy := []byte(text[:helloSize])
	for c := byte(' '); c <= '~'; c++ {
		legacy[helloFlags] = c
		test(legacy, false)
	}
	for _, c := range []byte("\r\n\x00") {
		legacy[helloFlags] = c
		test(legacy, false)
	}
}

func TestHelloVersion(t *testing.T) {
	msg := buildHello("Dec 29 2020 12:34 (go1.99.9)", helloNewPackFormat)
	test := func(builtDate string, ignoreVersion bool, expected string) {
		t.Helper()
		errmsg, _ := parseHello(msg, builtDate, ignoreVersion)
		assert.T(t).This(errmsg).Is(expected)
	}
	test("Dec 29 2020 23:59", false, "") // time is ignored
	test("Dec 30 2020 12:34", false,
		"version mismatch (got Dec 29 2020, want Dec 30 2020)")
	test("Dec 30 2020 12:34", true, "")
}
