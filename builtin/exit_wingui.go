// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

//go:build windows && gui

package builtin

import (
	"log"
	"time"

	. "github.com/apmckinlay/gsuneido/core"
)

var _ = builtin(exit, "(code = 0) :void")

func exit(th *Thread, args []Value) Value {
	guardSandbox(th, "Exit")
	if args[0] == True {
		Exit(0) // immediate exit
	}
	go func() {
		time.Sleep(15 * time.Second) // longer than exit.Exit timeout
		log.Fatalln("FATAL: wingui Exit() timeout")
	}()
	postQuit(uintptr(IfInt(args[0])))
	return nil
}
