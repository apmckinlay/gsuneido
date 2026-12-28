// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	. "github.com/apmckinlay/gsuneido/core"
)

var _ = builtin(fatal, "(msg) :void")

func fatal(th *Thread, args []Value) Value {
	guardSandbox(th, "Fatal")
	Fatal(ToStrOrString(args[0]))
	return nil
}
