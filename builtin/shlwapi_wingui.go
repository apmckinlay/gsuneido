// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

//go:build windows && gui

package builtin

import (
	"syscall"
	"unsafe"

	. "github.com/apmckinlay/gsuneido/core"
)

var shlwapi = MustLoadDLL("shlwapi.dll")

// dll long SHCreateStreamOnFileA(string pszFile, int32 grfMode, POINTER* ppstm)
var shCreateStreamOnFile = shlwapi.MustFindProc("SHCreateStreamOnFileA").Addr()
var _ = builtin(SHCreateStreamOnFile, "(pszFile, grfMode, ppstm) :number")

func SHCreateStreamOnFile(th *Thread, args []Value) Value {
	guardSandbox(th, "SHCreateStreamOnFile")
	var p uintptr
	rtn, _, _ := syscall.SyscallN(shCreateStreamOnFile,
		uintptr(unsafe.Pointer(zstrArg(args[0]))),
		intArg(args[1]),
		uintptr(unsafe.Pointer(&p)))
	args[2].Put(nil, StrVal("x"), IntVal(p))
	return intRet(rtn)
}
