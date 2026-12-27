// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package core

// see also: ArgSpec

import (
	"strconv"

	"github.com/apmckinlay/gsuneido/util/assert"
)

func (th *Thread) Args(ps *ParamSpec, as *ArgSpec) []Value {
	if ps.Signature^as.Signature == 0xff {
		// fast path if signatures match, hopefully inlined
		return th.stack[th.sp-int(as.Nargs):]
	}
	return th.args(ps, as)
}

// args adjusts sp to shrink or grow the stack
// so the correct amount is reserved for the function
// and then calls massage
// It returns a slice of the stack containing the locals
func (th *Thread) args(ps *ParamSpec, as *ArgSpec) []Value {
	nargs := int(as.Nargs)
	base := th.sp - nargs

	// reserve stack space for params
	for expand := int(ps.Nparams) - nargs; expand > 0; expand-- {
		th.Push(nil)
	}
	locals := th.stack[base:]
	for i := range nargs {
		if locals[i] == nil {
			panic("missing argument " + strconv.Itoa(i) + " in " + as.String())
		}
	}
	th.massage(ps, as, locals)

	// shrink stack if excess args
	th.sp = base + int(ps.Nparams)

	return locals
}

// MaxArgs is the maximum number of arguments allowed
const MaxArgs = 200

// massage adjust the arguments on the stack (described by ArgSpec)
// to match what is expected by the function (described by ParamSpec)
// The stack must already have been expanded (e.g. by args)
func (th *Thread) massage(ps *ParamSpec, as *ArgSpec, args []Value) {
	unnamed := int(as.Nargs) - len(as.Spec) // only valid if !atArg
	atParam := ps.Nparams == 1 && ps.Flags[0] == AtParam
	atArg := as.Each >= EACH0
	if unnamed == int(ps.Nparams) && len(as.Spec) == 0 && !atParam && !atArg {
		return // simple fast path
	}
	if !atArg && !atParam && unnamed > int(ps.Nparams) {
		panic("too many arguments")
	}
	// as.Unnamed < fn.Nparams

	each := int(as.Each) - 1

	// remove after debugged
	assert.That(!atParam || ps.Nparams == 1)
	assert.That(!atArg || len(as.Spec) == 0)

	if atParam {
		if atArg {
			// @arg => @param
			ob := ToContainer(args[0]).ToObject()
			args[0] = ob.Slice(each) // makes a copy
			return
		}
		// args => @param
		args[0] = SuObjectOfArgs(args, as)
		return
	}
	if atArg {
		// @args => params
		ob := ToContainer(args[0])
		args[0] = nil
		if ob.ListSize()-each > int(ps.Nparams) {
			panic("too many arguments")
		}
		for i := range min(int(ps.Nparams), ob.ListSize()-each) {
			args[i] = ob.ListGet(i + each)
		}
		// named members may overwrite unnamed (same as when passed individually)
		// skip this if there are none, to avoid allocating the names
		if so, ok := ob.(*SuObject); !ok || so.NamedSize() > 0 {
			for i := range int(ps.Nparams) {
				if x := ob.GetIfPresent(th, StrVal(ps.ParamName(i))); x != nil {
					args[i] = x
				}
			}
		}
	} else if len(as.Spec) > 0 {
		assert.That(len(as.Spec) < MaxArgs)
		if len(as.Spec) <= smallArgs {
			var tmp [smallArgs]Value
			shuffle(ps, as, args, tmp[:])
		} else {
			shuffleMany(ps, as, args)
		}
	}

	// fill in dynamic
	for i := range int(ps.Nparams) {
		if args[i] == nil && ps.Flags[i]&DynParam != 0 {
			if x := th.dyn("_" + ps.ParamName(i)); x != nil {
				args[i] = x
			}
		}
	}

	// fill in defaults
	noDefs := int(ps.Nparams - ps.Ndefaults)
	for i := noDefs; i < int(ps.Nparams); i++ {
		if args[i] == nil {
			args[i] = ps.Values[i-noDefs]
		}
	}

	// check that all parameters now have values
	for i := range noDefs {
		if args[i] == nil {
			panic("missing argument")
		}
	}
}

// smallArgs is enough named arguments for most calls.
// Clearing a small temporary is much faster than one of MaxArgs.
const smallArgs = 16

// shuffleMany is separate so other calls don't pay for the large temporary
//
//go:noinline
func shuffleMany(ps *ParamSpec, as *ArgSpec, args []Value) {
	var tmp [MaxArgs]Value
	shuffle(ps, as, args, tmp[:])
}

// shuffle moves named args to match params
func shuffle(ps *ParamSpec, as *ArgSpec, args []Value, tmp []Value) {
	nargs := int(as.Nargs)
	unnamed := nargs - len(as.Spec)
	// move named arguments aside, off the stack
	copy(tmp, args[unnamed:nargs])
	// initialize space for named args
	for i := unnamed; i < nargs; i++ {
		args[i] = nil
	}
	// move applicable named args back to correct position
	for si, ni := range as.Spec {
		for i := range int(ps.Nparams) {
			if s, ok := as.Names[ni].ToStr(); ok && s == ps.ParamName(i) {
				args[i] = tmp[si]
			}
		}
	}
}

func (th *Thread) dyn(name string) Value {
	for i := th.fp - 1; i >= 0; i-- {
		if x, ok := th.frames[i].lookupName(name); ok {
			return x
		}
	}
	return nil
}
