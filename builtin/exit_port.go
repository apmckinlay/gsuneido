// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

//go:build !windows || !gui

package builtin

import (
	. "github.com/apmckinlay/gsuneido/core"
)

var _ = builtin(exit, "(code = 0) :void")

func exit(th *Thread, args []Value) Value {
	guardSandbox(th, "Exit")
	code := 0
	if args[0] != True {
		code = IfInt(args[0])
	}
	Exit(code)
	return nil
}
