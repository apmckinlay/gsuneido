// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	. "github.com/apmckinlay/gsuneido/core"
)

// The Pack and PackSize builtins always use the old pack format
// because the result may be sent to or read by an older version
// that does not handle the new format. Unpack accepts either.
// TODO change to new version after everyone is running the new version

var _ = builtin(packSize, "(value) :number")

func packSize(arg Value) Value {
	return IntVal(PackSizeOld(arg))
}

var _ = builtin(pack, "(value) :string")

func pack(arg Value) Value {
	return StrVal(PackOld(arg))
}

var _ = builtin(unpack, "(string :string) :unknown")

func unpack(arg Value) Value {
	defer func() {
		if e := recover(); e != nil {
			panic("Unpack: not a valid packed value")
		}
	}()
	return Unpack(ToStr(arg))
}
