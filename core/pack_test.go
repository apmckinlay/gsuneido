// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package core

import (
	"cmp"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/dnum"
	"github.com/apmckinlay/gsuneido/util/str"
)

func TestPack(t *testing.T) {
	cv := NewSuConcat().Add("foo").Add("bar")
	values := []Value{False, True, EmptyStr, SuStr("foo"), cv,
		Zero, One, SuInt16(-1), dv("123.456"), dv(".1"), dv("-1e22"),
		dv("1234"), dv("12345678"), dv("123456789012"), dv("1234567890123456"),
		dv("1e-22")}
	for _, v := range values {
		assert.T(t).This(Unpack(Pack(v.(Packable)))).Is(v)
	}
}

func TestPackSuInt(t *testing.T) {
	oldPackFormat(t)
	test := func(n int, expected ...byte) {
		t.Helper()
		v := IntVal(n)
		s := Pack(v)
		assert.T(t).This([]byte(s)).Is(expected)
		num := UnpackNumber(s)
		x, ok := SuIntToInt(num)
		assert.T(t).That(ok)
		assert.T(t).This(x).Is(n)
	}
	test(0, packOldPlus)
	test(1, packOldPlus, 129, 10)
	test(100, packOldPlus, 0x83, 0x0a)
	test(10000, packOldPlus, 133, 10)
	test(10002, packOldPlus, 133, 10, 0, 20)
	test(-1, packOldMinus, 126, 10^0xff)
	test(-10002, packOldMinus, 122, 10^0xff, 0^0xff, 20^0xff)
}

func TestPackNum(t *testing.T) {
	oldPackFormat(t)
	test := func(s string, b ...byte) {
		t.Helper()
		p := Pack(dv(s))
		assert.T(t).This([]byte(p)).Is(b)
		assert.T(t).This(UnpackNumber(p).String()).Is(s)
	}
	test("0", packOldPlus)
	test("1", packOldPlus, 129, 10)
	test("-1", packOldMinus, 126, 10^0xff)
	test(".1", packOldPlus, 128, 10)
	test("20000", packOldPlus, 133, 20)
	test("123.456", packOldPlus, 131, 12, 34, 56)
	test("12345678.87654321", packOldPlus, 136, 12, 34, 56, 78, 87, 65, 43, 21)
	test("1e23", packOldPlus, 152, 10)
	test("-1e23", packOldMinus, 152^0xff, 10^0xff)
	test("1e-23", packOldPlus, 106, 10)
	test("inf", packOldPlus, 0xff, 0xff)
	test("-inf", packOldMinus, 0, 0)
}

func dv(s string) SuDnum {
	return SuDnum{Dnum: dnum.FromStr(s)}
}

func TestPackedToLower(t *testing.T) {
	prev := NewPackFormat()
	defer SetNewPackFormat(prev)
	same := func(v Value) {
		t.Helper()
		packed := Pack(v.(Packable))
		assert.T(t).Msg(v).This(PackedToLower(packed)).Is(packed)
	}
	lower := func(s string) {
		t.Helper()
		assert.T(t).Msg(s).This(PackedToLower(Pack(SuStr(s)))).
			Is(Pack(SuStr(str.ToLower(s))))
	}
	for _, newFormat := range []bool{false, true} {
		SetNewPackFormat(newFormat)
		same(EmptyStr)
		same(True)
		same(False)
		same(Zero)
		same(IntVal(12345678)) // packed contains 'N'

		lower("Hello World!")
		lower("hello world!")
		lower("A")
		lower("Z")
		// escaped in the new format
		lower("\x00Hello")
		lower("\rHello")
		lower("\xffHello")
	}
}

func TestPackedCmpLower(t *testing.T) {
	values := []Value{EmptyStr, False, True, IntVal(-123), Zero, IntVal(12345678),
		SuStr("ant"), SuStr("Bug"), SuStr("cow")}
	packed := make([]string, len(values))
	for i, v := range values {
		packed[i] = Pack(v.(Packable))
	}
	for i, p1 := range packed {
		for j := i + 1; j < len(packed); j++ {
			p2 := packed[j]
			assert.T(t).Msg(values[i], "<=>", values[j]).
				This(PackedCmpLower(p1, p2)).Is(-1)
			assert.T(t).Msg(values[j], "<=>", values[i]).
				This(PackedCmpLower(p2, p1)).Is(+1)
		}
	}
	p1 := Pack(SuStr("hello world"))
	p2 := Pack(SuStr("Hello World"))
	assert.T(t).This(PackedCmpLower(p1, p2)).Is(0)
}

func BenchmarkPack(b *testing.B) {
	for b.Loop() {
		bench = Pack(EmptyStr)
	}
}

var bench string

func TestPackedHelpers(t *testing.T) {
	assert := assert.T(t)
	strs := []string{"", "a", "foo", "\x00", "\x04x", "\xff\xff", "Hello World"}
	for _, s := range strs {
		p := Pack(SuStr(s))
		assert.This(PackStr(s)).Is(p)
		assert.This(PackStrSize(s)).Is(len(p))
		assert.This(PackStrSize([]byte(s))).Is(len(p))
		assert.This(Pack(NewSuStrP(s))).Is(p)
		assert.That(PackedIsStr(p))
		assert.This(PackedStr(p)).Is(s)
		if s != "" {
			cv := NewSuConcat().Add(s[:1]).Add(s[1:])
			assert.This(Pack(cv)).Is(p)
		}
	}
	values := []Value{EmptyStr, False, True, IntVal(-5), Zero, One, dv("1e22"),
		SuStr("a"), SuStr("zzz"), NewDate(2026, 12, 17, 13, 45, 0, 0),
		SuObjectOf(One), NewSuRecord()}
	for _, v := range values {
		p := Pack(v.(Packable))
		ord := PackedOrd(p)
		assert.This(PackedIsStr(p)).Is(ord == ordStr)
		assert.This(PackedIsNum(p)).Is(ord == ordNum)
		assert.This(PackedIsDate(p)).Is(ord == ordDate)
		assert.This(PackedIsObject(p)).Is(ord == ordObject)
		assert.That(!PackedIsForward(p))
		inRange := func(org, end string) bool { return org <= p && p < end }
		assert.This(inRange(PackedNumRange())).Is(ord == ordNum)
		assert.This(inRange(PackedDateRange())).Is(ord == ordDate)
		assert.This(inRange(PackedStrRange()) || p == "").Is(ord == ordStr)
		for _, s := range strs {
			assert.This(PackedCmpStr(p, s)).Is(strings.Compare(p, PackStr(s)))
		}
	}
	fwd := PackForwardTo("name")
	assert.That(PackedIsForward(fwd))
	name, ok := PackedForward(fwd)
	assert.That(ok)
	assert.This(name).Is("name")
	_, ok = PackedForward(PackStr("name"))
	assert.That(!ok)
}

// oldPackFormat makes a test use the old pack format,
// for tests that check the packed bytes
func oldPackFormat(t *testing.T) {
	prev := NewPackFormat()
	SetNewPackFormat(false)
	t.Cleanup(func() { SetNewPackFormat(prev) })
}

func TestPackNewFormat(t *testing.T) {
	prev := NewPackFormat()
	SetNewPackFormat(true)
	defer SetNewPackFormat(prev)
	test := func(v Value, b ...byte) {
		t.Helper()
		p := Pack(v.(Packable))
		assert.T(t).This([]byte(p)).Is(b)
		assert.T(t).This(Unpack(p)).Is(v)
	}
	test(False, packFalse)
	test(True, packTrue)
	test(IntVal(0), packPlus)
	test(IntVal(1), packPlus, 129, 10)
	test(IntVal(-1), packMinus, 126, ^byte(10*2))
	test(IntVal(-1000), packMinus, 123, ^byte(10*2))
	test(IntVal(-1010), packMinus, 123, ^byte(10*2+1), ^byte(10*2))
	test(dv("-100.99"), packMinus, 124, ^byte(10*2+1), ^byte(9*2+1), ^byte(90*2))
	test(NegInf, packMinus, 0, 0)
	test(SuStr(""), []byte{}...)
	test(SuStr("hello"), 'h', 'e', 'l', 'l', 'o')
	test(SuStr("\x00a"), packStrLo, 0, 'a')
	test(SuStr("\ta"), packStrLo, '\t', 'a')
	test(SuStr("\x0d"), packStrLo, 0x0d)
	test(SuStr("\x0e"), 0x0e)
	test(SuStr("\xf2"), 0xf2)
	test(SuStr("\xf3"), packStrHi, 0xf3)
	test(SuStr("\xfa"), packStrHi, 0xfa)
	test(SuStr("\xfb"), packStrHi, 0xfb)
	test(SuStr("\xff"), packStrHi, 0xff)
	test(DateFromLiteral("#20261221"), packDate, 0x0f, 0xd5, 0x95)
	test(DateFromLiteral("#20261221.1200"), packDate, 0x0f, 0xd5, 0x95, 3)
	test(DateFromLiteral("#20261221.1234"), packDate, 0x0f, 0xd5, 0x95, 3, 0x22)
	test(DateFromLiteral("#20261221.123456"),
		packDate, 0x0f, 0xd5, 0x95, 3, 0x22, 0xe0)
	test(DateFromLiteral("#20261221.123456789"),
		packDate, 0x0f, 0xd5, 0x95, 3, 0x22, 0xe3, 0x15)
	test(DateFromLiteral("#20261221.000000001"),
		packDate, 0x0f, 0xd5, 0x95, 0, 0, 0, 1)
	test(DateFromLiteral("#20261221.000000000002"), // timestamp
		packDate, 0x0f, 0xd5, 0x95, 0, 0, 0, 0, 2)
	test(NilDate, packDate)
	assert.T(t).This(Pack(&SuObject{})[0]).Is(byte(packObject))
	assert.T(t).This(Pack(NewSuRecord())[0]).Is(byte(packRecord))
	for tag := packRecord + 1; tag <= 255; tag++ {
		assert.T(t).This(func() { Unpack(string([]byte{byte(tag)})) }).
			Panics("invalid pack tag")
	}
	assert.T(t).This(func() { Unpack(PackForwardTo("foo")) }).
		Panics("unexpected PackForward: foo")
}

func TestPackOrder(t *testing.T) {
	// "" packs to nothing, so it is first
	vals := []Value{EmptyStr, False, True, IntVal(-10), IntVal(0), IntVal(7),
		SuStr("\x00"), SuStr("\x0d"), SuStr("\x0e"), SuStr("abc"),
		SuStr("\xf2"), SuStr("\xf3"), SuStr("\xfa"), SuStr("\xff\xff"),
		NilDate, DateBegin, DateFromLiteral("#20261221"),
		DateFromLiteral("#20261221.000000000001"),
		DateFromLiteral("#20261221.000000000255"),
		DateFromLiteral("#20261221.000000001"),
		DateFromLiteral("#20261221.0001"),
		DateFromLiteral("#20261221.1200"),
		DateFromLiteral("#20261221.123456789"),
		DateFromLiteral("#20261222"), DateEnd, &SuObject{}, SuObjectOf(One)}
	prev := NewPackFormat()
	defer SetNewPackFormat(prev)
	for _, newFormat := range []bool{false, true} {
		SetNewPackFormat(newFormat)
		for i, x := range vals {
			for j, y := range vals {
				px, py := Pack(x.(Packable)), Pack(y.(Packable))
				assert.T(t).Msg(newFormat, x, y).
					This(strings.Compare(px, py)).Is(cmp.Compare(i, j))
			}
		}
	}
}

// TestPackNegOrder tests negative numbers where the packed digits
// of one are a prefix of another, see newNegDigits
func TestPackNegOrder(t *testing.T) {
	prev := NewPackFormat()
	SetNewPackFormat(true)
	defer SetNewPackFormat(prev)
	vals := []Value{NegInf, IntVal(math.MinInt64), IntVal(math.MinInt64 + 8),
		dv("-1e4"), dv("-1010.01"), IntVal(-1010), IntVal(-1001), dv("-1000.01"),
		IntVal(-1000), IntVal(-999), IntVal(-995), IntVal(-991), IntVal(-990),
		dv("-100.5"), IntVal(-100), dv("-99.99"), IntVal(-99), IntVal(-10),
		IntVal(-1), dv("-.101"), dv("-.1"), Zero}
	assert.T(t).That(slices.IsSortedFunc(vals, Value.Compare))
	for i := range len(vals) - 1 {
		x, y := vals[i], vals[i+1]
		assert.T(t).Msg(x, y).
			That(Pack(x.(Packable)) < Pack(y.(Packable)))
	}
}

// TestPackRandom checks with random values of all the packed types that:
//   - packed values sort the same as the values
//   - unpacking gives back the value
//   - converting to the other format is the same as packing in it
func TestPackRandom(t *testing.T) {
	n := 200_000
	if testing.Short() {
		n = 20_000
	}
	prev := NewPackFormat()
	defer SetNewPackFormat(prev)
	seed1, seed2 := rand.Uint64(), rand.Uint64()
	rnd := rand.New(rand.NewPCG(seed1, seed2))
	for range n {
		x := randPackVal(rnd)
		y := randPackVal(rnd)
		if rnd.IntN(2) == 0 {
			y = nearPackVal(rnd, x)
		}
		var packed [2]string
		for i, newFormat := range []bool{false, true} {
			SetNewPackFormat(newFormat)
			px, py := Pack(x), Pack(y)
			packed[i] = px
			if !Unpack(px).Equal(x) {
				t.Fatalf("seed %d,%d new format %v: %v unpacked as %v",
					seed1, seed2, newFormat, x, Unpack(px))
			}
			got, want := strings.Compare(px, py), cmp.Compare(x.Compare(y), 0)
			if want == 0 && !x.Equal(y) {
				// integers with more than 16 digits
				// are rounded to compare with SuDnum
				continue
			}
			if got != want && (newFormat || !oldNegPrefix(px, py)) {
				t.Fatalf("seed %d,%d new format %v: %v (% x) and %v (% x) "+
					"packed compare %d, should be %d",
					seed1, seed2, newFormat, x, px, y, py, got, want)
			}
		}
		assert.T(t).Msg(x).This(ConvertPackFormat(packed[0], true)).Is(packed[1])
		assert.T(t).Msg(x).This(ConvertPackFormat(packed[1], false)).Is(packed[0])
	}
}

// oldNegPrefix returns whether two packed values are negative numbers that
// the old format sorts incorrectly, see newNegDigits
func oldNegPrefix(px, py string) bool {
	return px != "" && py != "" && px[0] == packOldMinus &&
		(strings.HasPrefix(px, py) || strings.HasPrefix(py, px))
}

type packVal interface {
	Value
	Packable
}

// randPackVal returns a random value of one of the packed types.
// Objects and records are not included because they don't sort
// the same packed (their members are prefixed with their size).
func randPackVal(rnd *rand.Rand) packVal {
	switch rnd.IntN(8) {
	case 0:
		return SuBool(rnd.IntN(2) == 0)
	case 1, 2:
		// not "" because it packs to nothing, so it sorts first
		b := make([]byte, 1+rnd.IntN(3))
		for i := range b {
			// include the boundaries of the escapes
			b[i] = "\x00\x01\x0d\x0eaz\xf2\xf3\xfe\xff"[rnd.IntN(10)]
		}
		return SuStr(b)
	case 3:
		return randPackDate(rnd)
	default:
		return randPackNum(rnd)
	}
}

func randPackDate(rnd *rand.Rand) packVal {
	// often zero
	part := func(n int) int {
		return max(0, rnd.IntN(n*2)-n)
	}
	d := NewDate(1900+rnd.IntN(200), 1+rnd.IntN(12), 1+rnd.IntN(28),
		part(24), part(60), part(60), part(1000))
	if rnd.IntN(4) == 0 {
		return SuTimestamp{SuDate: d, extra: uint8(1 + rnd.IntN(255))}
	}
	return d
}

// randPackNum returns a random number,
// with few digits (so they are often similar) or many
func randPackNum(rnd *rand.Rand) packVal {
	switch rnd.IntN(20) {
	case 0:
		special := []packVal{Zero, Inf, NegInf, SuInt64{n: math.MinInt64},
			SuInt64{n: math.MaxInt64}}
		return special[rnd.IntN(len(special))]
	case 1, 2, 3:
		return IntVal(int(rnd.Uint64()) >> rnd.IntN(64)).(packVal)
	}
	sign := int8(1 - 2*rnd.IntN(2))
	coef := rnd.Uint64N(uint64(math.Pow10(1 + rnd.IntN(16))))
	exp := rnd.IntN(8)
	if rnd.IntN(10) == 0 {
		exp = rnd.IntN(250) - 125
	}
	return SuDnum{Dnum: dnum.New(sign, coef, exp)}
}

// nearPackVal returns a value that is close to x
// if it is a number or a string, otherwise a random value
func nearPackVal(rnd *rand.Rand, x packVal) packVal {
	if s, ok := x.(SuStr); ok {
		return s[:1+rnd.IntN(len(s))]
	}
	dn, ok := x.ToDnum()
	if !ok || dn.IsInf() || dn.IsZero() {
		return randPackVal(rnd)
	}
	// round to fewer digits
	p := uint64(math.Pow10(rnd.IntN(16)))
	return SuDnum{Dnum: dnum.New(int8(dn.Sign()), dn.Coef()/p*p, dn.Exp())}
}
