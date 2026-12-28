// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"os"

	. "github.com/apmckinlay/gsuneido/core"
)

var _ = builtin(Getenv, "(string :string) :string")

func Getenv(th *Thread, args []Value) Value {
	guardSandbox(th, "Getenv")
	return StrVal(os.Getenv(ToStr(args[0])))
}
