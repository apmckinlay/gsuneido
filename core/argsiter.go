// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package core

type ArgsIter func() (Value, Value)

// NewArgsIter returns an iterator function
// that can be called to return successive name,value pairs
// with name = nil for unnamed values
// It returns nil,nil when there are no more values
//
// It is small so it will be inlined,
// which avoids allocating the iterator when the caller doesn't retain it.
func NewArgsIter(as *ArgSpec, args []Value) ArgsIter {
	if as.Each != 0 {
		return eachArgsIter(as, args)
	}
	return (&argsIter{as: as, args: args}).next
}

type argsIter struct {
	as   *ArgSpec
	args []Value
	i    int
}

func eachArgsIter(as *ArgSpec, args []Value) ArgsIter {
	iter := ToContainer(args[0]).ArgsIter()
	for n := as.Each; n > 1; n-- {
		iter() // skip
	}
	return iter
}

func (it *argsIter) next() (Value, Value) {
	i := it.i
	if i >= len(it.args) {
		return nil, nil
	}
	it.i++
	unnamed := it.as.Unnamed()
	if i < unnamed {
		return nil, it.args[i]
	}
	return it.as.Names[it.as.Spec[i-unnamed]], it.args[i]
}
