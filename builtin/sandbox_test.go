// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apmckinlay/gsuneido/compile"
	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func sandboxThread(root string) *Thread {
	return ThreadContext{Sandbox: root}.NewThread()
}

func TestSandboxFilePath(t *testing.T) {
	path, err := sandboxPath(&Thread{}, "test", "file.txt")
	assert.T(t).That(err == nil)
	assert.T(t).This(path).Is("file.txt")

	root := t.TempDir()
	th := sandboxThread(root)

	path, err = sandboxPath(th, "test", "sub/dir/file.txt")
	assert.T(t).That(err == nil)
	assert.T(t).This(path).Is(filepath.Join(root, "sub/dir/file.txt"))

	_, err = sandboxPath(th, "test", string(filepath.Separator)+"abs")
	assert.T(t).That(err != nil)
	assert.T(t).That(strings.Contains(err.Error(), "paths disabled in sandbox"))

	_, err = sandboxPath(th, "test", "../up")
	assert.T(t).This(err.Error()).Is("test: parent paths disabled in sandbox")

	_, err = sandboxPath(th, "test", "sub/../file.txt")
	assert.T(t).This(err.Error()).Is("test: parent paths disabled in sandbox")
}

func TestGuardSandbox(t *testing.T) {
	guardSandbox(&Thread{}, "System")

	root := t.TempDir()
	th := sandboxThread(root)

	assert.T(t).This(func() { guardSandbox(th, "System") }).Panics("sandbox: System disabled")
}

func TestSandboxPath(t *testing.T) {
	root := t.TempDir()
	th := sandboxThread(root)

	_, err := sandboxPath(th, "CreateDir", string(filepath.Separator)+"abs")
	assert.T(t).That(err != nil)
	assert.T(t).That(strings.Contains(err.Error(), "paths disabled in sandbox"))
}

func TestSandboxSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	assert.T(t).This(os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("x"), 0600)).Is(nil)
	assert.T(t).This(os.Mkdir(filepath.Join(root, "inside"), 0700)).Is(nil)
	if os.Symlink(outside, filepath.Join(root, "dirlink")) != nil {
		t.Skip("symlinks not supported")
	}
	assert.T(t).This(os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "filelink"))).Is(nil)
	assert.T(t).This(os.Symlink(filepath.Join(outside, "missing"), filepath.Join(root, "dangling"))).Is(nil)
	assert.T(t).This(os.Symlink("inside", filepath.Join(root, "okdir"))).Is(nil)
	th := sandboxThread(root)

	for _, name := range []string{"dirlink/secret.txt", "dirlink/new.txt", "filelink", "dangling"} {
		_, err := sandboxPath(th, "test", name)
		assert.T(t).That(err != nil)
		assert.T(t).This(err.Error()).Is("test: path outside sandbox")
	}
	// missing paths and links that stay inside the root are allowed
	for _, name := range []string{"missing/new.txt", "inside/new.txt", "okdir/new.txt"} {
		_, err := sandboxPath(th, "test", name)
		assert.T(t).That(err == nil)
	}
}

func TestSandboxBuiltins(t *testing.T) {
	assert := assert.T(t)
	parent := t.TempDir()
	root := filepath.Join(parent, "root")
	assert.This(os.Mkdir(root, 0700)).Is(nil)
	assert.This(os.WriteFile(filepath.Join(root, "in.txt"), []byte("x"), 0600)).Is(nil)
	assert.This(os.WriteFile(filepath.Join(parent, "out.txt"), []byte("x"), 0600)).Is(nil)
	// the root is part of the thread, it does not follow the current directory
	t.Chdir(parent)
	th := sandboxThread(root)
	outside := filepath.ToSlash(parent)
	eval := func(th *Thread, src string) Value {
		return compile.EvalString(th, strings.ReplaceAll(src, "OUTSIDE", outside))
	}

	assert.This(eval(th, "FileExists?('in.txt')")).Is(True)
	assert.This(eval(th, "FileExists?('OUTSIDE/out.txt')")).Is(False)
	assert.This(eval(th, "DirExists?('.')")).Is(True)
	assert.This(eval(th, "DirExists?('OUTSIDE')")).Is(False)
	assert.This(eval(th, "Dir('*')").String()).Is(`#("in.txt")`)
	assert.This(eval(th, "Dir()").String()).Is(`#("in.txt")`)
	tmp := ToStr(eval(th, "GetTempFileName('.', 'tmp')"))
	assert.This(filepath.Dir(filepath.FromSlash(tmp))).Is(root)
	assert.This(func() { eval(th, "GetTempFileName('OUTSIDE', 'tmp')") }).
		Panics("absolute paths disabled in sandbox")
	assert.This(eval(th, "DeleteDir('.')")).
		Is(SuStr("DeleteDir: sandbox root not allowed"))

	eval(th, "OpenPGP.SymmetricEncrypt('pass', 'in.txt', 'in.gpg')")
	eval(th, "OpenPGP.SymmetricDecrypt('pass', 'in.gpg', 'in2.txt')")
	data, err := os.ReadFile(filepath.Join(root, "in2.txt"))
	assert.This(err).Is(nil)
	assert.This(string(data)).Is("x")
	for _, call := range []string{
		"SymmetricEncrypt('pass', 'in.txt', 'OUTSIDE/x')",
		"SymmetricDecrypt('pass', 'in.gpg', 'OUTSIDE/x')",
		"PublicEncrypt('key', 'in.txt', 'OUTSIDE/x')",
		"PrivateDecrypt('key', 'pass', 'in.gpg', 'OUTSIDE/x')"} {
		assert.This(func() { eval(th, "OpenPGP."+call) }).
			Panics("absolute paths disabled in sandbox")
	}

	// other threads are not affected
	th = &Thread{}
	assert.This(eval(th, "FileExists?('OUTSIDE/out.txt')")).Is(True)
	assert.This(eval(th, "DirExists?('OUTSIDE')")).Is(True)
	eval(th, "GetTempFileName('OUTSIDE', 'tmp')")
}

func TestSandboxDir(t *testing.T) {
	assert := assert.T(t)
	parent := t.TempDir()
	root := filepath.Join(parent, "root")
	assert.This(os.MkdirAll(filepath.Join(root, "sub"), 0700)).Is(nil)
	assert.This(os.WriteFile(filepath.Join(root, "sub", "in.txt"), []byte("x"), 0600)).Is(nil)
	t.Chdir(root)
	th := sandboxThread(root)
	list := func(th *Thread, path string) string {
		return compile.EvalString(th, "Dir('"+path+"')").String()
	}
	test := func(path, expected string) {
		t.Helper()
		assert.Msg(path).This(list(th, path)).Is(expected)
		assert.Msg(path + " not sandboxed").This(list(&Thread{}, path)).Is(expected)
	}
	test("*", `#("sub/")`)
	test("./*", `#("sub/")`)
	test("sub", `#("sub/")`)
	test("sub/*", `#("in.txt")`)
	test("sub/in.*", `#("in.txt")`)
	test("nonexist/*", "#()")
	// these must not match root in parent, or sub in root
	test("", "#()")
	test(".", "#()")
	test("./", "#()")
	test("./.", "#()")
	test("sub/", "#()")
	test("sub/.", "#()")

	for _, path := range []string{"..", "./..", "sub/..", "../", "../*", "sub/../*"} {
		assert.Msg(path).This(func() { list(th, path) }).
			Panics("parent paths disabled in sandbox")
	}
}

// execDbms records whether Exec was called
type execDbms struct {
	IDbms
	called bool
}

func (d *execDbms) New() IDbms {
	return d
}

func (d *execDbms) Exec(*Thread, Value) Value {
	d.called = true
	return True
}

func TestSandboxDumpLoad(t *testing.T) {
	test := func(sandbox, src, blocked string) {
		t.Helper()
		assert := assert.T(t)
		d := &execDbms{}
		th := ThreadContext{Dbms: d, Sandbox: sandbox}.NewThread()
		fn := func() { compile.EvalString(th, src) }
		if blocked != "" {
			assert.This(fn).Panics("sandbox: " + blocked + " disabled")
		} else {
			fn()
		}
		assert.This(d.called).Is(blocked == "")
	}
	root := t.TempDir()
	test(root, "Database.Dump('tbl')", "Database.Dump")
	test(root, "Database.Load('tbl')", "Database.Load")
	test("", "Database.Dump('tbl')", "")
	test("", "Database.Load('tbl')", "")
}

func TestSandboxBlocked(t *testing.T) {
	th := sandboxThread(t.TempDir())
	test := func(src, op string) {
		t.Helper()
		assert.T(t).This(func() { compile.EvalString(th, src) }).
			Panics("sandbox: " + op + " disabled")
	}
	test("AiAgent('', '', '', function (@unused) { })", "AiAgent")
	test("Exit()", "Exit")
	test("Exit(true)", "Exit")
	test("Fatal('test')", "Fatal")
	test("Getenv('PATH')", "Getenv")
	assert.T(t).This(func() {
		agent_LoadConversation(th, &suAgent{}, []Value{SuStr("file")})
	}).Panics("sandbox: AiAgent.LoadConversation disabled")
	assert.T(t).This(func() { suneido_CrashX(th, nil) }).
		Panics("sandbox: Suneido.CrashX disabled")

	assert.T(t).This(compile.EvalString(&Thread{}, "Getenv('PATH')")).
		Is(SuStr(os.Getenv("PATH")))
}
