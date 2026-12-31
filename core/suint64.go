// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found ax the LICENSE file.

package core

import (
	"cmp"
	"math"
	"strconv"

	"github.com/apmckinlay/gsuneido/core/types"
	"github.com/apmckinlay/gsuneido/util/dnum"
	"github.com/apmckinlay/gsuneido/util/pack"
)

// SuInt64 is a 64-bit signed integer Value
type SuInt64 struct {
	ValueBase[SuInt64]
	n int
}

// Value interface

var _ Value = (*SuInt64)(nil)

func (si SuInt64) AsStr() (string, bool) {
	return si.String(), true
}

func (si SuInt64) Compare(other Value) int {
	if cmp := cmp.Compare(ordNum, Order(other)); cmp != 0 {
		return cmp * 2
	}
	if i2, ok := SuIntToInt(other); ok {
		return cmp.Compare(si.n, i2)
	}
	dn, _ := si.ToDnum()
	return dnum.Compare(dn, other.(SuDnum).Dnum)
}

func (si SuInt64) Equal(other any) bool {
	if i2, ok := SuIntToInt(other); ok {
		return si.n == i2
	}
	if dn, ok := other.(SuDnum); ok {
		if i2, ok := dn.IfInt(); ok {
			return si.n == i2
		}
	}
	return false
}

// Hash must give consistent results for equal SuInt16, SuInt64, and SuDnum
func (si SuInt64) Hash() uint64 {
	return hashInt(si.n)
}

func (si SuInt64) Hash2() uint64 {
	return si.Hash()
}

func (si SuInt64) IfInt() (int, bool) {
	return si.n, true
}

func (si SuInt64) Lookup(th *Thread, method string) Value {
	return intLookup(th, method)
}

func (si SuInt64) SetConcurrent() {
	// immutable so ok
}

func (si SuInt64) String() string {
	return strconv.FormatInt(int64(si.n), 10)
}

func (si SuInt64) ToDnum() (dnum.Dnum, bool) {
	return dnum.FromInt(si.n), true
}

func (si SuInt64) ToInt() (int, bool) {
	return si.n, true
}

func (si SuInt64) ToStr() (string, bool) {
	return "", false
}

func (si SuInt64) Type() types.Type {
	return types.Number
}

// Packable interface -----------------------------------------------

var _ Packable = SuInt16(0)

func (si SuInt64) PackSize(*uint64) int {
	return packSizeInt(si.n)
}

func (si SuInt64) PackSize2(*uint64, PackStack) int {
	return packSizeInt(si.n)
}

func (si SuInt64) Pack(_ *uint64, enc *pack.Encoder) {
	packInt(si.n, enc)
}

func packSizeInt(n int) int {
	u := uint64(n)
	if u == 0 {
		return 1
	}
	if n < 0 {
		u = -u
	}
	size := 2 // tag and exponent
	var buf [20]byte
	i := 20
	for u > 0 {
		i--
		buf[i] = byte(u % 10)
		u /= 10
	}
	lim := 19
	for ; lim > 0 && buf[lim] == 0; lim-- {
	}
	for ; i < lim; i += 2 {
		size++
	}
	if i <= lim {
		size++
	}
	return size
}

func packInt(n int, enc *pack.Encoder) {
	u := uint64(n)
	xor := byte(0)
	if n < 0 {
		u = -u
		xor = 0xff
	}
	putNumTag(enc, n < 0)
	if u == 0 {
		return
	}
	var buf [20]byte
	i := 20
	for u > 0 {
		i--
		buf[i] = byte(u % 10)
		u /= 10
	}
	exp := 20 - i
	enc.Put1(byte(exp) ^ 0x80 ^ xor)
	start := len(enc.Buffer())
	lim := 19
	for ; lim > 0 && buf[lim] == 0; lim-- {
	}
	for ; i < lim; i += 2 {
		enc.Put1((buf[i]*10 + buf[i+1]) ^ xor)
	}
	if i <= lim {
		enc.Put1((buf[i] * 10) ^ xor)
	}
	if xor != 0 && encNewFormat(enc) {
		newNegDigits(enc.Buffer()[start:])
	}
}

func unpackInt(s string, sign, exp int8, xor, shift byte) Value {
	last := int8(2*(len(s)-2) - 1)
	i := 2
	u := uint64(0)
	for ; i < len(s)-1; i++ {
		u = u*100 + numDigits(s[i], xor, shift)
	}

	d := numDigits(s[i], xor, shift)
	if exp == last {
		u = u*10 + d/10
	} else {
		u = u*100 + d
		for j := last + 1; j < exp; j++ {
			u *= 10
		}
	}
	n := int(u)
	if sign == -1 {
		n = -n
	}
	return IntVal(n)
}

var packedMinInt64 = Pack(SuInt64{n: math.MinInt64})

// packedMinInt64New is packedMinInt64 with the new format digits.
// The tag is not used.
var packedMinInt64New = func() string {
	b := []byte(packedMinInt64)
	newNegDigits(b[2:])
	return string(b)
}()
var packedMaxInt64 = Pack(SuInt64{n: math.MaxInt64})
