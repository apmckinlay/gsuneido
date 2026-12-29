// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"errors"
	"io"
	"os/exec"
	"runtime"
	"strings"
	"sync/atomic"

	. "github.com/apmckinlay/gsuneido/core"
)

type suRunPiped struct {
	ValueBase[*suRunPiped]
	w       io.WriteCloser
	r       io.ReadCloser
	cmd     *exec.Cmd
	cmdargs []string
}

var nRunPiped atomic.Int32
var _ = AddInfo("builtin.nRunPiped", &nRunPiped)

var _ = builtin(RunPiped, "(@args) :unknown")

func RunPiped(th *Thread, as *ArgSpec, args []Value) Value {
	guardSandbox(th, "RunPiped")
	iter := NewArgsIter(as, args)
	var cmdargs []string
	var block Value
	for k, v := iter(); v != nil; k, v = iter() {
		if k == nil {
			cmdargs = append(cmdargs, ToStr(v))
		} else if ToStr(k) == "block" {
			block = v
		}
	}
	cmdline := ""
	if len(cmdargs) == 1 {
		cmdline = cmdargs[0]
		cmdargs = SplitCommand(cmdargs[0])
	}
	if len(cmdargs) == 0 {
		panic("usage: RunPiped(@args)")
	}
	cmd := exec.Command(cmdargs[0], cmdargs[1:]...)
	if errors.Is(cmd.Err, exec.ErrDot) {
		cmd.Err = nil
	}
	if runtime.GOOS == "windows" {
		cmdSetup(cmd, cmdline, true)
	}
	w, err := cmd.StdinPipe()
	if err != nil {
		panic("RunPiped: create pipe failed: " + err.Error())
	}
	r, err := cmd.StdoutPipe()
	if err != nil {
		panic("RunPiped: create pipe failed: " + err.Error())
	}
	cmd.Stderr = cmd.Stdout

	err = cmd.Start()
	if err != nil {
		panic("Runpiped: failed to start: " + err.Error())
	}
	rp := &suRunPiped{cmdargs: cmdargs, cmd: cmd, w: w, r: r}
	nRunPiped.Add(1)
	if block == False || block == nil {
		return rp
	}
	// block form
	defer rp.close()
	return th.Call(block, rp)
}

func SplitCommand(s string) []string {
	args := []string{}
	for {
		s = strings.TrimLeft(s, " \t")
		if s == "" {
			return args
		}
		var i int
		if s[0] == '"' {
			s = s[1:]
			i = strings.IndexByte(s, '"')
		} else {
			i = strings.IndexAny(s, " \t")
		}
		if i == -1 {
			return append(args, s)
		}
		args = append(args, s[:i])
		s = s[i+1:]
	}
}

// close does not wait for the process (it may run indefinitely) 
// or kill it (it may still be handling its input).
func (rp *suRunPiped) close() {
	if rp.r == nil {
		return
	}
	nRunPiped.Add(-1)
	rp.r.Close()
	rp.r = nil
	if rp.w != nil {
		rp.w.Close()
		rp.w = nil
	}
	if rp.cmd.ProcessState == nil { // ExitValue not called
		go rp.cmd.Wait() // when it exits, else it stays a zombie on Unix
	}
}

// Value ------------------------------------------------------------

var _ Value = (*suRunPiped)(nil)

func (rp *suRunPiped) String() string {
	return "RunPiped(" + rp.cmdargs[0] + ")"
}

func (rp *suRunPiped) Equal(other any) bool {
	return rp == other
}

func (*suRunPiped) SetConcurrent() {
	//FIXME concurrency
	// panic("RunPiped cannot be set to concurrent")
}

func (*suRunPiped) Lookup(_ *Thread, method string) Value {
	return suRunPipedMethods[method]
}

var suRunPipedMethods = methods("runpiped")

var _ = method(runpiped_Close, "() :unknown")

func runpiped_Close(this Value) Value {
	rpOpen(this).close()
	return this
}

var _ = method(runpiped_CloseWrite, "() :unknown")

func runpiped_CloseWrite(this Value) Value {
	rp := rpOpen(this)
	rp.w.Close()
	rp.w = nil
	return this
}

var _ = method(runpiped_ExitValue, "() :number")

func runpiped_ExitValue(this Value) Value {
	rp := rpOpen(this)
	defer rp.close()
	cmd := rp.cmd
	err := cmd.Wait()
	if err != nil {
		if _, ok := err.(*exec.ExitError); !ok {
			panic("RunPiped: ExitValue failed: " + err.Error())
		}
	}
	return IntVal(cmd.ProcessState.ExitCode())
}

var _ = method(runpiped_Flush, "() :void")

func runpiped_Flush(this Value) Value {
	return nil
}

var _ = method(runpiped_Read, "(nbytes=false) :false|string")

func runpiped_Read(this, arg Value) Value {
	return limitedRead("runpiped.Read", rpOpen(this).r, arg)
}

func limitedRead(which string, r io.Reader, arg Value) Value {
	n := StringLimit
	if arg != False {
		n = IfInt(arg)
		CheckStringSize(which, n)
	}
	r = io.LimitReader(r, int64(n))
	sb := &strings.Builder{}
	m, err := io.Copy(sb, r)
	if err != nil {
		panic(which + ": " + err.Error())
	}
	if m == 0 {
		return False
	}
	if m == StringLimit {
		panic(which + ": string limit exceeded")
	}
	return StrVal(sb.String())
}

var _ = method(runpiped_Readline, "() :false|string")

func runpiped_Readline(this Value) Value {
	return Readline(rpOpen(this).r, "runPiped.Readline: ")
}

var _ = method(runpiped_Write, "(string) :unknown")

func runpiped_Write(this, arg Value) Value {
	_, err := io.WriteString(rpWrite(this).w, AsStr(arg))
	if err != nil {
		panic("RunPiped: Write failed " + err.Error())
	}
	return arg
}

var _ = method(runpiped_Writeline, "(string) :unknown")

func runpiped_Writeline(this, arg Value) Value {
	w := rpWrite(this).w
	_, err := io.WriteString(w, AsStr(arg)+newline)
	if err != nil {
		panic("RunPiped: Writeline failed " + err.Error())
	}
	return arg
}

var _ = method(runpiped_CopyTo, "(dest, nbytes = false) :number")

func runpiped_CopyTo(th *Thread, this Value, args []Value) Value {
	return CopyTo(th, rpOpen(this).r, args[0], args[1])
}

func (rp *suRunPiped) writer() io.Writer {
	return rpWrite(rp).w
}

var newline = func() string {
	if runtime.GOOS == "windows" {
		return "\r\n"
	}
	return "\n"
}()

func rpOpen(this Value) *suRunPiped {
	rp := this.(*suRunPiped)
	if rp.r == nil {
		panic("RunPiped: can't use after Close")
	}
	return rp
}

func rpWrite(this Value) *suRunPiped {
	rp := this.(*suRunPiped)
	if rp.w == nil {
		panic("RunPiped: can't use after Close")
	}
	return rp
}
