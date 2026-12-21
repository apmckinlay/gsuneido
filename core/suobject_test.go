// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package core

import (
	"strconv"
	"strings"
	"testing"

	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/dnum"
	"github.com/apmckinlay/gsuneido/util/pack"
	"github.com/apmckinlay/gsuneido/util/slc"
)

func TestSuObject(t *testing.T) {
	assert := assert.T(t).This
	DefaultSingleQuotes = true
	defer func() { DefaultSingleQuotes = false }()
	ob := SuObject{}
	assert(ob.String()).Is("#()")
	assert(ob.Size()).Is(0)
	iv := SuInt16(123)
	ob.Add(iv)
	assert(ob.Size()).Is(1)
	assert(ob.String()).Is("#(123)")
	sv := SuStr("hello")
	ob.Add(sv)
	assert(ob.Size()).Is(2)
	assert(ob.Get(nil, Zero)).Is(iv)
	assert(ob.Get(nil, One)).Is(sv)

	ob.Set(sv, iv)
	assert(ob.String()).Is("#(123, 'hello', hello: 123)")
	ob.Set(iv, sv)
	assert(ob.Size()).Is(4)
}

func TestSuObjectString(t *testing.T) {
	DefaultSingleQuotes = true
	defer func() { DefaultSingleQuotes = false }()

	ob := SuObject{}
	assert.T(t).This(ob.String()).Is("#()")
	ob.Add(Zero)
	assert.T(t).This(ob.String()).Is("#(0)")
	ob.Add(One)
	assert.T(t).This(ob.String()).Is("#(0, 1)")

	ob = SuObject{}
	ob.Set(SuInt16(123), Zero)
	assert.T(t).This(ob.String()).Is("#(123: 0)")
	ob.Set(SuInt16(456), SuStr("abc"))
	assert.T(t).This(ob.Show()).Is("#(123: 0, 456: 'abc')")

	ob = SuObject{}
	ob.Set(EmptyStr, False)
	assert.T(t).This(ob.String()).Is("#('': false)")
	ob.Set(StrVal("a"), True)
	assert.T(t).This(ob.Show()).Is("#('': false, a:)")
	ob.Add(True)
	assert.T(t).This(ob.Show()).Is("#(true, '': false, a:)")

	test := func(k string, expected string) {
		t.Helper()
		ob := SuObject{}
		ob.Set(SuStr(k), SuInt16(123))
		assert.T(t).This(ob.String()).Is(expected)
	}
	test("foo", "#(foo: 123)")
	test("123", "#('123': 123)")
	test("foo bar", "#('foo bar': 123)")
}

func TestSuObjectObjectAsKey(t *testing.T) {
	ob := SuObject{}
	ob.Set(&SuObject{}, SuInt16(123))
	assert.T(t).This(ob.Get(nil, &SuObject{})).Is(SuInt16(123))
}

func TestSuObjectMigrate(t *testing.T) {
	assert := assert.T(t).This
	ob := SuObject{}
	for i := 1; i < 5; i++ {
		ob.Set(SuInt16(i), SuInt16(i))
	}
	assert(ob.NamedSize()).Is(4)
	assert(ob.ListSize()).Is(0)
	ob.Add(Zero)
	assert(ob.NamedSize()).Is(0)
	assert(ob.ListSize()).Is(5)
}

func TestSuObjectPut(t *testing.T) {
	assert := assert.T(t).This
	ob := SuObject{}
	ob.Set(One, One) // put
	assert(ob.NamedSize()).Is(1)
	assert(ob.ListSize()).Is(0)
	ob.Set(Zero, Zero) // add + migrate
	assert(ob.NamedSize()).Is(0)
	assert(ob.ListSize()).Is(2)
	ob.Set(Zero, SuInt16(10)) // set
	ob.Set(One, SuInt16(11))  // set
	assert(ob.Get(nil, Zero)).Is(SuInt16(10))
	assert(ob.Get(nil, One)).Is(SuInt16(11))
}

func TestSuObjectDelete(t *testing.T) {
	assert := assert.T(t).This
	ob := SuObject{}
	ob.Delete(nil, Zero)
	ob.Delete(nil, SuStr("baz"))
	for i := range 5 {
		ob.Add(SuInt16(i))
	}
	ob.Set(SuStr("foo"), SuInt16(8))
	ob.Set(SuStr("bar"), SuInt16(9))
	assert(ob.Show()).Is("#(0, 1, 2, 3, 4, bar: 9, foo: 8)")
	ob.Delete(nil, SuStr("foo"))
	assert(ob.Show()).Is("#(0, 1, 2, 3, 4, bar: 9)")
	ob.Delete(nil, SuInt16(2))
	assert(ob.Show()).Is("#(0, 1, 3, 4, bar: 9)")
	ob.Delete(nil, Zero)
	assert(ob.Show()).Is("#(1, 3, 4, bar: 9)")
	ob.Delete(nil, SuInt16(2))
	assert(ob.Show()).Is("#(1, 3, bar: 9)")

	ob.DeleteAll()
	assert(ob.Show()).Is("#()")
	assert(ob.Size()).Is(0)
}

func TestSuObjectErase(t *testing.T) {
	assert := assert.T(t).This
	ob := SuObject{}
	ob.Erase(nil, Zero)
	ob.Erase(nil, SuStr("baz"))
	for i := range 5 {
		ob.Add(SuInt16(i))
	}
	ob.Set(SuInt16(88), SuInt16(8))
	ob.Set(SuInt16(99), SuInt16(9))
	assert(ob.Show()).Is("#(0, 1, 2, 3, 4, 88: 8, 99: 9)")
	ob.Erase(nil, SuInt16(88))
	assert(ob.Show()).Is("#(0, 1, 2, 3, 4, 99: 9)")
	ob.Erase(nil, SuInt16(2))
	assert(ob.Show()).Is("#(0, 1, 3: 3, 4: 4, 99: 9)")
	ob.Erase(nil, One)
	assert(ob.Show()).Is("#(0, 3: 3, 4: 4, 99: 9)")
}

func TestSuObjectEquals(t *testing.T) {
	x := &SuObject{}
	y := &SuObject{}
	eq(t, x, y)
	x.Add(One)
	neq(t, x, y)
	y.Add(One)
	eq(t, x, y)
	x.Set(SuInt16(4), SuInt16(6))
	neq(t, x, y)
	y.Set(SuInt16(4), SuInt16(7))
	neq(t, x, y)
	y.Set(SuInt16(4), SuInt16(6))
	eq(t, x, y)
	x.Set(SuInt16(9), x) // recursive
	neq(t, x, y)
	y.Set(SuInt16(9), y)
	eq(t, x, y)

	a := &SuObject{}
	a.Set(StrVal("a"), StrVal("aa"))
	b := &SuObject{}
	b.Set(StrVal("x"), StrVal("aa"))
	neq(t, a, b)
}

func eq(t *testing.T, x *SuObject, y *SuObject) {
	assert.T(t).True(x.Equal(y))
	assert.T(t).True(y.Equal(x))
}

func neq(t *testing.T, x *SuObject, y *SuObject) {
	assert.T(t).False(x.Equal(y))
	assert.T(t).False(y.Equal(x))
}

func TestSuObjectHashNamedOrder(t *testing.T) {
	mk := func(args ...any) *SuObject {
		ob := &SuObject{}
		ob.Add(One)
		for i := 0; i < len(args); i += 2 {
			ob.Set(SuStr(args[i].(string)), SuInt16(args[i+1].(int)))
		}
		return ob
	}
	same := func(x, y *SuObject) {
		t.Helper()
		eq(t, x, y)
		assert.T(t).This(x.Hash()).Is(y.Hash())
	}
	diff := func(x, y *SuObject) {
		t.Helper()
		neq(t, x, y)
		assert.T(t).That(x.Hash() != y.Hash())
	}
	same(mk("a", 1, "b", 2), mk("b", 2, "a", 1))
	same(mk("a", 1, "b", 2, "c", 3, "d", 4), mk("d", 4, "b", 2, "a", 1, "c", 3))
	same(mk("a", 1, "b", 2, "c", 3, "d", 4, "e", 5),
		mk("e", 5, "d", 4, "c", 3, "b", 2, "a", 1))
	// swapped values
	diff(mk("a", 1, "b", 2), mk("a", 2, "b", 1))
	diff(mk("a", 1), mk("a", 2))
	diff(mk("a", 1), mk("b", 1))
}

func TestSuObjectSlice(t *testing.T) {
	assert := assert.T(t)
	ob := SuObject{}
	ob.Add(SuInt16(12))
	ob.Add(SuInt16(34))
	ob.Add(SuInt16(56))
	ob.Set(StrVal("a"), SuInt16(123))
	assert.This(ob.String()).Is("#(12, 34, 56, a: 123)")
	ob2 := ob.Slice(0)
	assert.True(ob.Equal(ob2))
	ob2 = ob.Slice(1)
	assert.This(ob2.String()).Is("#(34, 56, a: 123)")
	ob2 = ob.Slice(10)
	assert.This(ob2.String()).Is("#(a: 123)")
}

func TestSuObjectPackValue(t *testing.T) {
	test := func(v1 Value) {
		t.Helper()
		enc := pack.NewEncoder(50)
		var hash uint64
		packValue(v1, &hash, enc)
		s := enc.String()
		dec := pack.NewDecoder(s)
		v2 := unpackValue(dec)
		assert.T(t).This(v2).Is(v1)
	}
	test(SuInt16(123))
	test(SuStr("hello"))
}

func TestSuObjectPack(t *testing.T) {
	ob := &SuObject{}
	check := func() {
		t.Helper()
		s := Pack(ob)
		assert.T(t).This(Unpack(s)).Is(ob)
	}
	check()
	ob.Add(SuInt16(1))
	check()
	ob.Add(SuInt16(2))
	check()
	ob.Set(StrVal("a"), SuInt16(3))
	check()
	ob.Set(StrVal("b"), SuInt16(4))
	check()
	ob.Add(SuStr(strings.Repeat("helloworld", 100)))
}

func TestSuObjectPack2(t *testing.T) {
	oldPackFormat(t)
	ob := &SuObject{}
	ob.Add(One)
	ob.Set(StrVal("a"), SuInt16(2))
	buf := Pack(ob)
	expected := []byte{6, 1, 3, packOldPlus, 129, 10, 1, 2, packOldString, 97, 3,
		packOldPlus, 129, 20}
	assert.T(t).This([]byte(buf)).Is(expected)
}

func TestSuObjectPack3(t *testing.T) {
	ob := &SuObject{}
	ob.Add(One)
	var hash1, hash2 uint64
	size := ob.PackSize(&hash1)
	ob.DeleteAll()
	buf := pack.NewEncoder(size)
	ob.Pack(&hash2, buf)
	assert.T(t).This(hash1).Isnt(hash2)
	assert.T(t).This(size).Isnt(len(buf.Buffer()))

	size = ob.PackSize(&hash1)
	ob.Add(One)
	buf = pack.NewEncoder(size)
	assert.T(t).This(func() { ob.Pack(&hash2, buf) }).Panics("index out of range")
}

func TestSuObjectPackCanonical(t *testing.T) {
	named := func(args ...Value) *SuObject {
		ob := &SuObject{}
		for i := 0; i < len(args); i += 2 {
			ob.Set(args[i], args[i+1])
		}
		return ob
	}
	a, b := SuStr("a"), SuStr("b")
	test := func(keys ...Value) {
		t.Helper()
		n := len(keys)
		fwd, rev := &SuObject{}, &SuObject{}
		for i := range n {
			fwd.Set(keys[i], IntVal(i))
			rev.Set(keys[n-1-i], IntVal(n-1-i))
		}
		assert.T(t).This(fwd.NamedSize()).Is(n)
		s := Pack(fwd)
		assert.T(t).This(Pack(rev)).Is(s)
		assert.T(t).This(Unpack(s)).Is(fwd)
		// nested
		assert.T(t).This(Pack(SuObjectOf(rev))).Is(Pack(SuObjectOf(fwd)))
		// record
		assert.T(t).This(Pack(SuRecordFromObject(rev))).
			Is(Pack(SuRecordFromObject(fwd)))
	}
	test(a)
	test(a, b)
	// mixed types
	test(EmptyStr, False, True, IntVal(-1), IntVal(123), a, b,
		SuDnum{Dnum: dnum.FromStr("1.5")}, DateFromLiteral("20260102"),
		SuObjectOf(), SuObjectOf(One))
	// object keys that Compare as equal
	test(named(a, One), named(b, One), named(a, One, b, One))
	// keys where Compare is cyclic, because int <=> SuDnum rounds
	const n = 10_000_000_000_000_000
	x := SuObjectOf(IntVal(n), IntVal(2))
	y := SuObjectOf(SuDnum{Dnum: dnum.FromInt(n)}, IntVal(1))
	z := SuObjectOf(IntVal(n+1), IntVal(0))
	assert.T(t).That(y.Compare(x) < 0 && x.Compare(z) < 0 && z.Compare(y) < 0)
	test(x, y, z)
	test(y, z, x)
	test(z, x, y)
	// nested, the keys themselves must be canonical
	test(named(x, a, y, a, z, a), named(x, b, y, b, z, b))
	// around and above the size of the stack buffer
	for _, n := range []int{15, 16, 17, 100} {
		keys := make([]Value, n)
		for i := range keys {
			keys[i] = SuStr(strconv.Itoa(i))
		}
		test(keys...)
	}

	// key order
	pa, pb := Pack(SuStr("a")), Pack(SuStr("b"))
	expected := Pack(&SuObject{})[:1] + "\x00\x02" +
		string(rune(len(pa))) + pa + "\x01" + PackBool(true) +
		string(rune(len(pb))) + pb + "\x01" + PackBool(false)
	assert.T(t).This(Pack(named(b, False, a, True))).Is(expected)
}

func BenchmarkSuObjectPack(b *testing.B) {
	bench := func(name string, ob *SuObject) {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				Pack(ob)
			}
		})
	}
	for _, n := range []int{0, 1, 4, 16, 17, 100} {
		ob := SuObjectOf(One)
		for i := range n {
			ob.Set(SuStr("member"+strconv.Itoa(i*7919%1000)), IntVal(i))
		}
		bench("str"+strconv.Itoa(n), ob)
	}
	for _, n := range []int{4, 16, 100} {
		ob := &SuObject{}
		for i := range n {
			ob.Set(IntVal(1000+i*7919%1000), IntVal(i))
		}
		bench("int"+strconv.Itoa(n), ob)
	}
	ob := &SuObject{}
	for range 10 {
		outer := &SuObject{}
		outer.Set(ob, One)
		outer.Set(SuStr("a"), One)
		ob = outer
	}
	bench("nestedKeys", ob)
}

func TestSuObjectCompare(t *testing.T) {
	x := &SuObject{}
	x.Add(Zero)
	y := &SuObject{}
	y.Add(One)
	for range 2 {
		assert.T(t).This(x.Compare(y)).Is(-1)
		assert.T(t).This(y.Compare(x)).Is(1)
		x.SetConcurrent()
		y.SetConcurrent()
	}
}

func TestSuObjectCopyOnWrite(t *testing.T) {
	x := &SuObject{}
	x.Add(IntVal(123))
	x.Set(SuStr("abc"), IntVal(456))
	assert.This(x.String()).Is("#(123, abc: 456)")
	y := x.Copy().(*SuObject)
	assert.This(y.String()).Is("#(123, abc: 456)")
	assert.True(slc.Same(x.list, y.list))

	x.Add(Zero)
	assert.This(x.String()).Is("#(123, 0, abc: 456)")
	assert.This(y.String()).Is("#(123, abc: 456)")
	assert.False(slc.Same(x.list, y.list))
}

func TestSuObject_BinarySearch2_SetConcurrentUnlock(t *testing.T) {
	ob := &SuObject{}
	for _, n := range []int{1, 2, 3, 4, 5} {
		ob.Add(SuInt16(n))
	}

	lt := &SuBuiltin2{
		Fn: func(a1, a2 Value) Value {
			ob.SetConcurrent() // flip shouldLock false -> true during released read lock
			return False
		},

		Nparams: 2, Signature: ^Sig2, Flags: []Flag{0, 0}}

	th := &Thread{}
	ob.BinarySearch2(th, SuInt16(3), lt)
}

func BenchmarkGetPut(b *testing.B) {
	x := &SuObject{}
	for _, m := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		x.Set(SuStr(m), SuInt16(123))
	}
	for b.Loop() {
		x.GetPut(nil, StrVal("a"), One, F, false)
	}
}

var F = OpAdd
