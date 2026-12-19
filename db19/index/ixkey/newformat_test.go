// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package ixkey

import (
	"math/rand"
	"strings"
	"testing"

	"github.com/apmckinlay/gsuneido/util/assert"
)

func withFormat(newFormat bool, fn func()) {
	defer SetNewFormat(NewFormat())
	SetNewFormat(newFormat, newFormat)
	fn()
}

func TestNewFormat(t *testing.T) {
	defer SetNewFormat(NewFormat())
	SetNewFormat(true, true)
	assert := assert.T(t)

	assert.This(CompKey("a", "b", "c")).Is("a\x00b\x00c")
	assert.This(CompKey("a", "", "c")).Is("a\x00\x00c")
	assert.This(CompKey("a", "", "")).Is("a")
	assert.This(CompKey("a\x00", "")).Is("a\x00\xff")
	assert.This(CompKey("\x00", "\x00\x00")).Is("\x00\xff\x00\x00\xff\x00\xff")

	fields := []int{0, 1, 2}
	fields2 := []int{3, 4}
	assert.This(key(mkrec("a\x00b"), []int{0}, nil)).Is("a\x00b") // not encoded
	assert.This(key(mkrec("a", "", "c"), fields, nil)).Is("a\x00\x00c")
	assert.This(key(mkrec("", "", "", "a", "b"), fields, fields2)).
		Is("\x00\x00\x00a\x00b")
	assert.This(key(mkrec("x", "", "", "a", "b"), fields, fields2)).Is("x")

	assert.True(HasPrefix("foo", "foo"))
	assert.True(HasPrefix("foo\x00", "foo"))
	assert.True(HasPrefix("foo\x00bar", "foo"))
	assert.False(HasPrefix("foo\x00bar", "fo"))
	assert.False(HasPrefix("foo\x00\xffbar", "foo"))

	assert.This(NextSep("", 0)).Is(-1)
	assert.This(NextSep("ab", 0)).Is(-1)
	assert.This(NextSep("a\x00\xff", 0)).Is(-1)
	assert.This(NextSep("a\x00\xff\x00", 0)).Is(3)
	assert.This(NextSep("a\x00b\x00", 2)).Is(3)

	// a separator and Max is the same as an encoded zero
	assert.This(Decode("a\x00" + Max)).Is([]string{"a\x00"})
}

func TestSetNewFormat(t *testing.T) {
	defer SetNewFormat(NewFormat())
	spec := Spec{Fields: []int{0, 1}}
	rec := mkrec("a", "b")
	test := func(read, write bool, encoded, key string) {
		t.Helper()
		SetNewFormat(read, write)
		assert.T(t).This(CompKey("a", "b")).Is(encoded)
		assert.T(t).This(spec.Key(rec)).Is(key)
	}
	test(false, false, "a\x00\x00b", "a\x00\x00b")
	test(false, true, "a\x00\x00b", "a\x00b")
	test(true, false, "a\x00b", "a\x00\x00b")
	test(true, true, "a\x00b", "a\x00b")
}

// oldToNew converts an encoded key (without Max)
func oldToNew(s string) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		sb.WriteByte(s[i])
		if s[i] == 0 {
			i++
			if s[i] == 1 {
				sb.WriteByte(0xff)
			} else if s[i] != 0 {
				panic("invalid old key")
			}
		}
	}
	return sb.String()
}

// randVal returns values with lots of zeros, and that do not start with 0xff
func randVal() string {
	const bytes = "\x00\x00\x01\x02\x08\xfe\xff"
	buf := make([]byte, rand.Intn(5))
	for i := range buf {
		n := len(bytes)
		if i == 0 {
			n--
		}
		buf[i] = bytes[rand.Intn(n)]
	}
	return string(buf)
}

func randVals(n int) []string {
	vals := make([]string, n)
	for i := range vals {
		vals[i] = randVal()
	}
	return vals
}

// TestNewFormatSameAsOld checks that each of the functions
// gives equivalent results for the old and new formats
func TestNewFormatSameAsOld(t *testing.T) {
	const nf = 4
	spec := Spec{Fields: []int{0, 1, 2, 3}}
	specu := Spec{Fields: []int{0, 1}, Fields2: []int{2, 3}}
	assert := assert.T(t)
	// each result is built with the old and then the new format
	var results [2][]any
	for range 20000 {
		x := randVals(nf)
		y := x
		if rand.Intn(2) == 0 {
			y = randVals(nf)
		}
		n := 1 + rand.Intn(nf-1)
		for i, newFormat := range []bool{false, true} {
			withFormat(newFormat, func() {
				cvt := oldToNew
				if newFormat {
					cvt = func(s string) string { return s }
				}
				k := CompKey(x...)
				prefix, suffix := SplitPrefixSuffix(k, n)
				r := []any{
					cvt(k),
					cvt(spec.Key(mkrec(x...))),
					cvt(specu.Key(mkrec(x...))),
					cvt(Encode(x[0])),
					Decode(k),
					cvt(prefix), cvt(suffix),
					cvt(JoinPrefixSuffix(prefix, n, suffix)),
					HasPrefix(k, CompKey(y[:n]...)),
				}
				for j := range nf + 1 {
					r = append(r, Decode1(k, j))
				}
				for j := 1; j < nf; j++ {
					trunc := TruncFunc(spec, Spec{Fields: spec.Fields[:j]})
					s := trunc(k)
					if j > 1 { // otherwise not encoded
						s = cvt(s)
					}
					r = append(r, s)
				}
				results[i] = r
			})
		}
		assert.This(results[1]).Is(results[0])
	}
}

// TestNewFormatOrder checks that keys have the same order as the records
func TestNewFormatOrder(t *testing.T) {
	defer SetNewFormat(NewFormat())
	SetNewFormat(true, true)
	for _, spec := range []Spec{
		{Fields: []int{0, 1, 2}},
		{Fields: []int{0}, Fields2: []int{1, 2}},
		{Fields: []int{0, 1}, Fields2: []int{2}},
	} {
		for range 20000 {
			x, y := mkrec(randVals(3)...), mkrec(randVals(3)...)
			assert.T(t).This(strings.Compare(spec.Key(x), spec.Key(y))).
				Is(spec.Compare(x, y))
		}
	}
}

// TestNewFormatRange checks that a separator and Max
// works as the end of a prefix range, and as an exclusive start
func TestNewFormatRange(t *testing.T) {
	defer SetNewFormat(NewFormat())
	SetNewFormat(true, true)
	assert := assert.T(t)
	for range 50000 {
		x := randVals(3)
		p := randVals(1 + rand.Intn(2))
		for i := range p {
			if rand.Intn(3) > 0 {
				p[i] = x[i]
			}
		}
		cmp := 0
		for i := range p {
			if cmp = strings.Compare(x[i], p[i]); cmp != 0 {
				break
			}
		}
		k := CompKey(x...)
		org := CompKey(p...)
		end := CompKey(append(p, Max)...)
		assert.This(org <= k && k < end).Is(cmp == 0)
		assert.This(k >= end).Is(cmp > 0)
	}
}
