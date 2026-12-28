// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/apmckinlay/gsuneido/compile"
	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestFileClose(t *testing.T) {
	assert := assert.T(t)
	name := filepath.Join(t.TempDir(), "test.txt")
	n := nFile.Load()
	call := func(src string) Value {
		t.Helper()
		defer func() { assert.This(nFile.Load()).Is(n) }()
		return (&Thread{}).Call(compile.Constant("function (name) {"+src+"}"),
			StrVal(name))
	}
	content := func(expected string) {
		t.Helper()
		s, err := os.ReadFile(name)
		assert.This(err).Is(nil)
		assert.This(string(s)).Is(expected)
	}

	// block form closes automatically
	assert.This(call(`File(name, "w") {|f| f.Write("one"); 123 }`)).Is(IntVal(123))
	content("one")

	// Close inside the block
	assert.This(call(`File(name, "w") {|f| f.Write("two"); f.Close(); 123 }`)).
		Is(IntVal(123))
	content("two")
	assert.This(call(`File(name) {|f| s = f.Read(); f.Close(); s }`)).
		Is(StrVal("two"))
	call(`File(name, "a") {|f| f.Write("3"); f.Close() }`)
	content("two3")

	catch := func(src, expected string) {
		t.Helper()
		e := AsStr(call("try { " + src + " } catch (e) { return e }"))
		assert.This(e).Is(expected)
	}
	// an exception after Close is not replaced
	catch(`File(name) {|f| f.Close(); throw "oops" }`, "oops")

	// using a file after Close is still an error
	closed := "can't use a closed file: " + name
	catch(`File(name) {|f| f.Close(); f.Read() }`, closed)
	catch(`File(name) {|f| f.Close(); f.Close() }`, closed)
	catch(`f = File(name); f.Close(); f.Close()`, closed)
}
