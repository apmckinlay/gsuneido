// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

//go:build windows && gui

package builtin

import (
	"syscall"
	"unsafe"

	. "github.com/apmckinlay/gsuneido/core"
)

var advapi32 = MustLoadDLL("advapi32.dll")

// RegOpenKeyEx
var regOpenKeyEx = advapi32.MustFindProc("RegOpenKeyExA").Addr()
var _ = builtin(RegOpenKeyEx, "(hKey, lpSubKey, ulOptions, samDesired, phkResult) :number")

func RegOpenKeyEx(th *Thread, args []Value) Value {
	guardSandbox(th, "RegOpenKeyEx")
	var result uintptr
	rtn, _, _ := syscall.SyscallN(regOpenKeyEx,
		intArg(args[0]),
		uintptr(unsafe.Pointer(zstrArg(args[1]))),
		intArg(args[2]),
		intArg(args[3]),
		uintptr(unsafe.Pointer(&result)))
	args[4].Put(nil, StrVal("x"), IntVal(result))
	return intRet(rtn)
}

// RegCloseKey
var regCloseKey = advapi32.MustFindProc("RegCloseKey").Addr()
var _ = builtin(RegCloseKey, "(hKey) :number")

func RegCloseKey(a Value) Value {
	rtn, _, _ := syscall.SyscallN(regCloseKey,
		intArg(a))
	return intRet(rtn)
}

// RegCreateKeyEx
var regCreateKeyEx = advapi32.MustFindProc("RegCreateKeyExA").Addr()
var _ = builtin(RegCreateKeyEx, "(hKey, lpSubKey, reserved/*unused*/, lpClass, "+
	"dwOptions, samDesired, lpSecurityAttributes, phkResult, lpdwDisposition) :number")

func RegCreateKeyEx(th *Thread, a []Value) Value {
	guardSandbox(th, "RegCreateKeyEx")
	var result uintptr
	rtn, _, _ := syscall.SyscallN(regCreateKeyEx,
		intArg(a[0]),
		uintptr(unsafe.Pointer(zstrArg(a[1]))),
		0, // Reserved - must be 0
		uintptr(unsafe.Pointer(zstrArg(a[3]))),
		intArg(a[4]),
		intArg(a[5]),
		0, // lpSecurityAttributes - always null
		uintptr(unsafe.Pointer(&result)),
		0) // lpdwDisposition - always null
	a[7].Put(nil, StrVal("x"), IntVal(result))
	return intRet(rtn)
}

// RegQueryValueEx - hard coded for 4 byte data
var regQueryValueEx = advapi32.MustFindProc("RegQueryValueExA").Addr()
var _ = builtin(RegQueryValueEx, "(hKey, lpValueName, lpReserved/*unused*/, "+
	"lpType/*unused*/, lpData, lpcbData/*unused*/) :number")

func RegQueryValueEx(a, b, c, d, e, f Value) Value {
	var data int32
	cbData := int32(int32Size)
	rtn, _, _ := syscall.SyscallN(regQueryValueEx,
		intArg(a),
		uintptr(unsafe.Pointer(zstrArg(b))),
		0, // lpReserved - must be 0
		0, // lpType - NULL
		uintptr(unsafe.Pointer(&data)),
		uintptr(unsafe.Pointer(&cbData)))
	e.Put(nil, StrVal("x"), IntVal(data))
	return intRet(rtn)
}

const REG_DWORD = 4

// RegSetValueEx - hard coded for 4 byte data
var regSetValueEx = advapi32.MustFindProc("RegSetValueExA").Addr()
var _ = builtin(RegSetValueEx, "(hKey, lpValueName, reserved/*unused*/, "+
	"dwType/*unused*/, lpData, cbData/*unused*/) :number")

func RegSetValueEx(th *Thread, args []Value) Value {
	guardSandbox(th, "RegSetValueEx")
	data := getInt32(args[4], "x")
	rtn, _, _ := syscall.SyscallN(regSetValueEx,
		intArg(args[0]),
		uintptr(unsafe.Pointer(zstrArg(args[1]))),
		0,         // reserved - must be 0
		REG_DWORD, // dwType
		uintptr(unsafe.Pointer(&data)),
		int32Size) // cbData
	return intRet(rtn)
}
