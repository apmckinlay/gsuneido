// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package core

import (
	"cmp"
	"strings"

	"github.com/apmckinlay/gsuneido/core/types"
	"github.com/apmckinlay/gsuneido/util/dnum"
	"github.com/apmckinlay/gsuneido/util/pack"
)

// SuDnum wraps a Dnum and implements Value and Packable
type SuDnum struct {
	ValueBase[SuDnum]
	dnum.Dnum
}

// Value interface --------------------------------------------------

var _ Value = (*SuDnum)(nil)

func (dn SuDnum) ToInt() (int, bool) {
	return dn.Dnum.ToInt()
}

func (dn SuDnum) IfInt() (int, bool) {
	return dn.Dnum.ToInt()
}

func (dn SuDnum) ToDnum() (dnum.Dnum, bool) {
	return dn.Dnum, true
}

func (dn SuDnum) AsStr() (string, bool) {
	return dn.Dnum.String(), true
}

func (dn SuDnum) String() string {
	return dn.Dnum.String()
}

// Hash must give consistent results for equal SuInt16, SuInt64, and SuDnum
func (dn SuDnum) Hash() uint64 {
	if n, ok := dn.IfInt(); ok {
		return hashInt(n)
	}
	return dn.Dnum.Hash()
}

func (dn SuDnum) Hash2() uint64 {
	return dn.Hash()
}

func (dn SuDnum) Equal(other any) bool {
	if d2, ok := other.(SuDnum); ok {
		return dnum.Equal(dn.Dnum, d2.Dnum)
	} else if i, ok := SuIntToInt(other); ok {
		if n, ok := dn.IfInt(); ok {
			return n == i
		}
	}
	return false
}

func (SuDnum) Type() types.Type {
	return types.Number
}

func (dn SuDnum) Compare(other Value) int {
	if cmp := cmp.Compare(ordNum, Order(other)); cmp != 0 {
		return cmp * 2
	}
	// now know other is a number and ToDnum won't panic
	return dnum.Compare(dn.Dnum, ToDnum(other))
}

func (SuDnum) SetConcurrent() {
	// immutable so ok
}

// NumMethods is initialized by the builtin package
var NumMethods Methods

var gnNumbers = Global.Num("Numbers")

func (SuDnum) Lookup(th *Thread, method string) Value {
	return Lookup(th, NumMethods, gnNumbers, method)
}

// Packable interface ===============================================

var _ Packable = SuDnum{}

// new format -------------------------------------------------------
// first byte is tag - plus or minus (see putNumTag)
// zero is just tag
// second byte is exponent
// following bytes encode two decimal digits (i.e. 0 to 99) per byte
// (xor'ed for minus, see newNegDigits)
// plus/minus infinite is tag, (0xff), 0xff (xor'ed for minus)
//
// Encode decimal so that numbers with less digits are smaller.
// With coeficient maximized, binary encoding is longer.

const E14 = uint64(1e14)
const E12 = uint64(1e12)
const E10 = uint64(1e10)
const E8 = uint64(1e8)
const E6 = uint64(1e6)
const E4 = uint64(1e4)
const E2 = uint64(1e2)

func (dn SuDnum) PackSize(*uint64) int {
	if dn.Sign() == 0 {
		return 1 // just tag
	}
	if dn.IsInf() {
		return 3
	}
	coef := dn.Coef()
	// unrolled, partly because mod by constant can be faster
	coef %= E14
	if coef == 0 {
		return 3
	}
	coef %= E12
	if coef == 0 {
		return 4
	}
	coef %= E10
	if coef == 0 {
		return 5
	}
	coef %= E8
	if coef == 0 {
		return 6
	}
	coef %= E6
	if coef == 0 {
		return 7
	}
	coef %= E4
	if coef == 0 {
		return 8
	}
	coef %= E2
	if coef == 0 {
		return 9
	}
	return 10
}

func (dn SuDnum) PackSize2(*uint64, PackStack) int {
	return dn.PackSize(nil)
}

func (dn SuDnum) Pack(_ *uint64, buf *pack.Encoder) {
	xor := byte(0)
	if dn.Sign() < 0 {
		xor = 0xff
	}
	putNumTag(buf, dn.Sign() < 0)
	if dn.Sign() == 0 {
		return
	}
	if dn.IsInf() {
		buf.Put2(^xor, ^xor)
		return
	}

	// exponent
	buf.Put1(byte(dn.Exp()) ^ 0x80 ^ xor)

	// coefficient
	start := len(buf.Buffer())
	packCoef(buf, dn.Coef(), xor)
	if xor != 0 && encNewFormat(buf) {
		newNegDigits(buf.Buffer()[start:])
	}
}

func packCoef(buf *pack.Encoder, coef uint64, xor byte) {
	// unrolled, partly because div/mod by constant can be faster
	buf.Put1(byte(coef/E14) ^ xor)
	coef %= E14
	if coef == 0 {
		return
	}
	buf.Put1(byte(coef/E12) ^ xor)
	coef %= E12
	if coef == 0 {
		return
	}
	buf.Put1(byte(coef/E10) ^ xor)
	coef %= E10
	if coef == 0 {
		return
	}
	buf.Put1(byte(coef/E8) ^ xor)
	coef %= E8
	if coef == 0 {
		return
	}
	buf.Put1(byte(coef/E6) ^ xor)
	coef %= E6
	if coef == 0 {
		return
	}
	buf.Put1(byte(coef/E4) ^ xor)
	coef %= E4
	if coef == 0 {
		return
	}
	buf.Put1(byte(coef/E2) ^ xor)
	coef %= E2
	if coef == 0 {
		return
	}
	buf.Put1(byte(coef) ^ xor)
}

// The digits of a packed number are two decimal digits (0 to 99) per byte,
// without trailing zeros. In negative numbers they are inverted so larger
// numbers sort first. e.g. -10 is 10, -1010 is 10 10
//
// In the old format a byte is just ^digits. That sorts incorrectly
// when one negative number's digits are a prefix of another's
// (and they have the same exponent) e.g. -1000 (10) and -1010 (10 10).
// The shorter one sorts first, but -1010 is smaller.
//
// In the new format, a byte is ^(digits*2+1), or ^(digits*2) for the last one.
// The last byte of the shorter number is then larger than
// the corresponding byte of the longer one, so it sorts after it.
// The size is the same as the old format.

// newNegDigits converts the digits of a packed negative number
// from the old format to the new format, in place
func newNegDigits(digits []byte) {
	for i := range digits {
		digits[i] <<= 1 // ^(n*2+1) == ^n << 1
	}
	digits[len(digits)-1] |= 1
}

// oldNegDigits converts the digits of a packed negative number
// from the new format to the old format, in place
func oldNegDigits(digits []byte) {
	for i := range digits {
		digits[i] = digits[i]>>1 | 0x80
	}
}

// numDigits returns the two decimal digits from a byte of a packed number.
// xor is 0xff for negative numbers, otherwise 0.
// shift is 1 for negative numbers in the new format, otherwise 0.
func numDigits(b, xor, shift byte) uint64 {
	return uint64((b ^ xor) >> (shift & 7)) // & 7 avoids a check for large shifts
}

func UnpackNumber(s string) Value {
	if len(s) <= 1 {
		return Zero
	}
	sign := int8(+1)
	xor := byte(0)
	shift := byte(0)
	if packedNumNeg(s) {
		sign = -1
		xor = 0xff
		if packedNewNeg(s) {
			shift = 1 // see numDigits
		}
	}
	if s[2] == ^xor {
		return SuDnum{Dnum: dnum.Inf(sign)}
	}
	exp := int8(s[1] ^ 0x80 ^ xor)

	if intable(s, exp, xor, shift) {
		return unpackInt(s, sign, exp, xor, shift)
	}
	return SuDnum{Dnum: unpackDnum(s, sign, exp, xor, shift)}
}

func intable(s string, exp int8, xor, shift byte) bool {
	if exp < 0 || 19 < exp {
		return false
	}
	e := int8(2*(len(s)-2) - 1)
	if exp < e || (exp == e && numDigits(s[len(s)-1], xor, shift)%10 != 0) {
		return false // has a fractional part
	}
	// compare without the tag
	if xor != 0 {
		if shift != 0 {
			return s[1:] >= packedMinInt64New[1:]
		}
		return s[1:] >= packedMinInt64[1:] ||
			strings.HasPrefix(packedMinInt64[1:], s[1:]) // see newNegDigits
	}
	return s[1:] <= packedMaxInt64[1:]
}

func unpackDnum(s string, sign, exp int8, xor, shift byte) dnum.Dnum {
	coef := uint64(0)
	switch len(s) {
	case 10:
		coef += numDigits(s[9], xor, shift)
		fallthrough
	case 9:
		coef += numDigits(s[8], xor, shift) * E2
		fallthrough
	case 8:
		coef += numDigits(s[7], xor, shift) * E4
		fallthrough
	case 7:
		coef += numDigits(s[6], xor, shift) * E6
		fallthrough
	case 6:
		coef += numDigits(s[5], xor, shift) * E8
		fallthrough
	case 5:
		coef += numDigits(s[4], xor, shift) * E10
		fallthrough
	case 4:
		coef += numDigits(s[3], xor, shift) * E12
		fallthrough
	case 3:
		coef += numDigits(s[2], xor, shift) * E14
	default:
		panic("invalid packed number length")
	}
	return dnum.Raw(sign, coef, int(exp))
}
