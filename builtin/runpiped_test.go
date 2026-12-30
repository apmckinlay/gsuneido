// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/apmckinlay/gsuneido/compile"
	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestSplitCommand(t *testing.T) {
	test := func(input string, expected []string) {
		t.Helper()
		result := SplitCommand(input)
		assert.T(t).This(result).Is(expected)
	}
	test("", []string{})
	test("cmd", []string{"cmd"})
	test("cmd arg1", []string{"cmd", "arg1"})
	test("cmd arg1 arg2 arg3", []string{"cmd", "arg1", "arg2", "arg3"})

	// Whitespace
	test("   \t  ", []string{})
	test("   cmd arg", []string{"cmd", "arg"})
	test("cmd arg   ", []string{"cmd", "arg"})
	test("cmd    arg1   arg2", []string{"cmd", "arg1", "arg2"})
	test("\tcmd\t arg1  \targ2\t", []string{"cmd", "arg1", "arg2"})

	// Quoted
	test(`cmd "arg with spaces"`, []string{"cmd", "arg with spaces"})
	test(`cmd "first arg" "second arg"`, []string{"cmd", "first arg", "second arg"})
	test(`cmd arg1 "arg with spaces" arg2`, []string{"cmd", "arg1", "arg with spaces", "arg2"})
	test(`cmd "" arg`, []string{"cmd", "", "arg"})
	test(`"quoted cmd" arg`, []string{"quoted cmd", "arg"})
	test(`cmd "last arg"`, []string{"cmd", "last arg"})
	test(`"only quoted"`, []string{"only quoted"})
}

// waitForGo is shell code that waits for letGo.
// It is escaped to go inside a double quoted Suneido string.
// The file name must be passed as the argument following the shell code.
// It gives up after about 5 seconds so if the test wrongly waits for it,
// the test fails instead of hanging.
const waitForGo = `n=0; while [ ! -e \"$0.go\" -a $n -lt 500 ]; do sleep .01; n=$((n+1)); done`

func letGo(t *testing.T, file string) {
	t.Helper()
	assert.T(t).This(os.WriteFile(file+".go", nil, 0600)).Is(nil)
}

// TestRunPipedClose checks that closing without ExitValue
// does not leave a zombie process, and does not wait for or kill the process
func TestRunPipedClose(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires sh, and Windows does not have zombie processes")
	}
	assert := assert.T(t)
	file := filepath.Join(t.TempDir(), "test.txt")
	n := nRunPiped.Load()
	// call runs src, which must return the process id
	call := func(src string) int {
		t.Helper()
		result := (&Thread{}).Call(compile.Constant("function (file) {"+src+"}"),
			StrVal(file))
		assert.This(nRunPiped.Load()).Is(n)
		pid, err := strconv.Atoi(AsStr(result))
		assert.This(err).Is(nil)
		return pid
	}
	reaped := func(pid int) {
		t.Helper()
		checkReaped(t, pid)
	}

	reaped(call(`p = RunPiped("sh", "-c", "echo $$")
		pid = p.Readline()
		p.Close()
		return pid`))
	reaped(call(`RunPiped("sh", "-c", "echo $$", block: {|p| pid = p.Readline() })
		return pid`))
	reaped(call(`try
			RunPiped("sh", "-c", "echo $$",
				block: {|p| pid = p.Readline(); throw "oops" })
		catch (e)
			if e is "oops"
				return pid`))
	reaped(call(`RunPiped("sh", "-c", "echo $$; exit 3",
			block: {|p| pid = p.Readline(); x = p.ExitValue() })
		return x is 3 ? pid : false`))

	// Close while the process is still running
	pid := call(`p = RunPiped("sh", "-c",
			"echo $$; read x; ` + waitForGo + `; echo $x >'" $ file $ "'", file)
		pid = p.Readline()
		p.Writeline("hello")
		p.Close()
		return pid`)
	_, err := os.Stat(file)
	assert.Msg("Close should not wait").That(os.IsNotExist(err))
	letGo(t, file)
	reaped(pid)
	s, err := os.ReadFile(file)
	assert.This(err).Is(nil)
	assert.This(string(s)).Is("hello\n")
}

// checkReaped waits for the process to be completely gone.
// Signal succeeds for a zombie.
func checkReaped(t *testing.T, pid int) {
	t.Helper()
	for range 500 {
		p, err := os.FindProcess(pid)
		if err != nil || p.Signal(syscall.Signal(0)) != nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("process was not reaped")
}
