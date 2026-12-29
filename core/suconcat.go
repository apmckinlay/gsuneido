// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package core

import (
	"cmp"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/apmckinlay/gsuneido/core/types"
	"github.com/apmckinlay/gsuneido/util/dnum"
	"github.com/apmckinlay/gsuneido/util/hacks"
	"github.com/apmckinlay/gsuneido/util/hash"
	"github.com/apmckinlay/gsuneido/util/pack"
)

// SuConcat is a Value used to optimize string concatenation
// WARNING: zero value is not valid, use NewSuConcat
type SuConcat struct {
	ValueBase[SuConcat]
	buf *scbuf
	n   int
}

// scbuf is a potentially shared append-only buffer
// i.e. multiple SuConcat's may point to the same scbuf.
// bs never changes (its length is the capacity),
// and bytes below used are never modified,
// so it is safe to share between threads.
type scbuf struct {
	bs []byte
	// used is how much of bs has been claimed
	used atomic.Int64
}

const scbufMin = 64

// NewSuConcat returns an empty SuConcat
func NewSuConcat() SuConcat {
	return SuConcat{buf: &scbuf{}}
}

func (SuConcat) SetConcurrent() {
	// always safe for multiple threads, see scbuf
}

// Len returns the length of an SuConcat
func (c SuConcat) Len() int {
	return c.n
}

const StringLimit = 32_000_000 // ???

func CheckStringSize(op string, n int) {
	if n < 0 {
		panic(fmt.Sprint(op, ": invalid negative size ", n))
	}
	if n > StringLimit {
		panic(fmt.Sprint(op, ": string > ", StringLimit))
	}
}

// Add appends a string to an SuConcat
func (c SuConcat) Add(s string) SuConcat {
	CheckStringSize("concatenate", c.n+len(s))
	n := c.n + len(s)
	buf := c.buf
	if n > len(buf.bs) || // not enough room
		// claim the space, fails if another SuConcat already appended
		!buf.used.CompareAndSwap(int64(c.n), int64(n)) {
		// copy to our own new buffer
		size := n
		if c.n > 0 {
			size = max(scbufMin, n+n/2)
		}
		buf = &scbuf{bs: make([]byte, size)}
		copy(buf.bs, c.buf.bs[:c.n])
		buf.used.Store(int64(n))
	}
	copy(buf.bs[c.n:], s)
	return SuConcat{buf: buf, n: n}
}

// Value interface --------------------------------------------------

var _ Value = SuConcat{}

func (c SuConcat) ToInt() (int, bool) {
	return 0, c.n == 0
}

func (c SuConcat) ToDnum() (dnum.Dnum, bool) {
	return dnum.Zero, c.n == 0
}

func (c SuConcat) AsStr() (string, bool) {
	return c.toStr(), true
}

func (c SuConcat) ToStr() (string, bool) {
	return c.toStr(), true
}

func (c SuConcat) toStr() string {
	// use the same trick as strings.Builder to avoid allocation
	return hacks.BStoS(c.buf.bs[:c.n])
}

// String returns a quoted string
func (c SuConcat) String() string {
	return escapeStr(c.toStr(), 0)
}

func (c SuConcat) Display(th *Thread) string {
	q := 0
	if th != nil {
		q = th.Quote
	}
	return escapeStr(c.toStr(), q)
}

// Get returns the character at a given index
func (c SuConcat) Get(_ *Thread, key Value) Value {
	return strGet(c.toStr(), key)
}

func (c SuConcat) RangeTo(from int, to int) Value {
	return strRangeTo(c, c.toStr(), from, to)
}

func (c SuConcat) RangeLen(from int, n int) Value {
	return strRangeLen(c, c.toStr(), from, n)
}

func (c SuConcat) Hash() uint64 {
	return hash.Bytes(c.buf.bs[:c.n])
}

func (c SuConcat) Hash2() uint64 {
	return c.Hash()
}

func (c SuConcat) Equal(other any) bool {
	if v, ok := other.(Value); ok {
		if s, ok := v.ToStr(); ok {
			return c.toStr() == s
		}
	}
	return false
}

func (SuConcat) Type() types.Type {
	return types.String
}

func (c SuConcat) Compare(other Value) int {
	if cmp := cmp.Compare(ordStr, Order(other)); cmp != 0 {
		return cmp * 2
	}
	// now know other is a string so AsStr won't panic
	return strings.Compare(c.toStr(), AsStr(other))
}

func (c SuConcat) Call(th *Thread, this Value, as *ArgSpec) Value {
	return stringCall(th, as, c.toStr())
}

func (SuConcat) Lookup(th *Thread, method string) Value {
	return Lookup(th, StringMethods, gnStrings, method)
}

// Packable interface -----------------------------------------------

var _ Packable = SuConcat{}

func (c SuConcat) PackSize(*uint64) int {
	return PackStrSize(c.buf.bs[:c.n])
}

func (c SuConcat) PackSize2(_ *uint64, stack PackStack) int {
	return packStrSize2(c.buf.bs[:c.n], stack)
}

func (c SuConcat) Pack(_ *uint64, buf *pack.Encoder) {
	PutPackedBytes(buf, c.buf.bs[:c.n])
}

// iterator

func (c SuConcat) Iter() Iter {
	return &stringIter{s: c.toStr()}
}
