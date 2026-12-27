// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

// Package multi implements an immutable fixed size slice
// that is optimized for the case of a single element.
// It is like a "small string optimization" for slices.
package multi

import (
	"unsafe"
)

// Ptrs holds either a single pointer (n=1) or multiple pointers.
// @immutable
type Ptrs[T any] struct {
	p unsafe.Pointer
	n int
}

// New returns a Ptrs with a single element.
// No allocation.
func New[T any](p *T) Ptrs[T] {
	return Ptrs[T]{p: unsafe.Pointer(p), n: 1}
}

// Len returns the number of elements in the Ptrs.
func (ps Ptrs[T]) Len() int {
	return ps.n
}

// Get returns the i'th element in the Ptrs.
// It panics if i is out of range.
func (ps Ptrs[T]) Get(i int) *T {
	if uint(i) >= uint(ps.n) {
		panic("Ptrs.Get: index out of range")
	}
	if ps.n == 1 {
		return (*T)(ps.p)
	}
	return *(**T)(unsafe.Add(ps.p, uintptr(i)*unsafe.Sizeof((*T)(nil))))
}

// With returns a new Ptrs with the elements of ps followed by p.
// It allocates a new slice unless ps is empty.
func With[T any](ps Ptrs[T], p *T) Ptrs[T] {
	if ps.n == 0 {
		return New(p)
	}
	z := make([]*T, ps.n+1)
	ps.copyTo(z)
	z[ps.n] = p
	return Ptrs[T]{p: unsafe.Pointer(unsafe.SliceData(z)), n: len(z)}
}

// Join returns a new Ptrs with the elements of x followed by the elements of y.
// It allocates a new slice unless one of the inputs is empty.
func Join[T any](x, y Ptrs[T]) Ptrs[T] {
	if x.n == 0 {
		return y
	}
	if y.n == 0 {
		return x
	}
	z := make([]*T, x.n+y.n)
	x.copyTo(z)
	y.copyTo(z[x.n:])
	return Ptrs[T]{p: unsafe.Pointer(unsafe.SliceData(z)), n: len(z)}
}

// Unsized is a Ptrs without its length.
// It is half the size, for storing many Ptrs that all have the same length.
// It is created and accessed with a Sizer.
// The zero value is the same as the Unsized of an empty Ptrs,
// or of a single nil pointer.
type Unsized[T any] struct {
	p unsafe.Pointer
}

// Sizer converts Ptrs of one fixed length to and from Unsized.
// WARNING: An Unsized must only be used with the Sizer that created it,
// or one with the same length. This cannot be checked.
type Sizer[T any] struct {
	n int
}

// NewSizer returns a Sizer for Ptrs of length n.
func NewSizer[T any](n int) Sizer[T] {
	return Sizer[T]{n: n}
}

// Unsize returns ps without its length.
// It panics if ps is not the length of the Sizer.
func (sz Sizer[T]) Unsize(ps Ptrs[T]) Unsized[T] {
	if ps.n != sz.n {
		panic("multi.Sizer.Unsize: wrong length")
	}
	return Unsized[T]{p: ps.p}
}

// Sized returns the original Ptrs.
// It panics if u is the zero value and the length is more than one.
func (sz Sizer[T]) Sized(u Unsized[T]) Ptrs[T] {
	if u.p == nil && sz.n > 1 {
		panic("multi.Sizer.Sized: zero value")
	}
	return Ptrs[T]{p: u.p, n: sz.n}
}

func (ps Ptrs[T]) copyTo(dst []*T) {
	if ps.n == 1 {
		dst[0] = (*T)(ps.p)
	} else {
		copy(dst, unsafe.Slice((**T)(ps.p), ps.n))
	}
}

func Nils[T any](n int) Ptrs[T] {
	if n == 1 {
		return New[T](nil)
	}
	ptrs := make([]*T, n)
	return Ptrs[T]{p: unsafe.Pointer(unsafe.SliceData(ptrs)), n: len(ptrs)}
}
