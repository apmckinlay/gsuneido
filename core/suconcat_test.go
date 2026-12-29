// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package core

import (
	"strings"
	"sync"
	"testing"

	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestSuConcat(t *testing.T) {
	assert := assert.T(t)
	a := NewSuConcat().Add("hello").Add(" ") // leaves spare room
	b := a
	a = a.Add("world")
	assert.That(a.buf == b.buf) // room, so same shared buffer
	assert.This(ToStr(a)).Is("hello world")
	assert.This(ToStr(b)).Is("hello ")
	b = b.Add("there")
	assert.That(a.buf != b.buf) // a already appended, so NOT the same buffer
	assert.This(ToStr(a)).Is("hello world")
	assert.This(ToStr(b)).Is("hello there")

	c := a
	big := strings.Repeat("x", 1000)
	c = c.Add(big)
	assert.That(a.buf != c.buf) // no room, so NOT the same buffer
	assert.This(ToStr(a)).Is("hello world")
	assert.This(ToStr(c)).Is("hello world" + big)

	assert.This(ToStr(NewSuConcat())).Is("")
	assert.This(ToStr(NewSuConcat().Add(""))).Is("")
}

// TestSuConcat_Concurrent should be run with -race
func TestSuConcat_Concurrent(t *testing.T) {
	var lock sync.Mutex
	shared := NewSuConcat().Add("start")
	get := func() SuConcat {
		lock.Lock()
		defer lock.Unlock()
		return shared
	}
	set := func(c SuConcat) {
		lock.Lock()
		defer lock.Unlock()
		shared = c
	}
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			s := string(rune('a' + i))
			for range 1000 {
				x := get()
				y := x.Add(s)
				if y.toStr() != x.toStr()+s {
					t.Error("incorrect result")
					return
				}
				set(y)
			}
		})
	}
	wg.Wait()
}

func TestSuConcat_Equals(t *testing.T) {
	data := []string{"", "a", "ab", "aba", "abc"}
	var str, cat [5]Value
	for i, s := range data {
		str[i] = SuStr(s)
		cat[i] = NewSuConcat().Add(s)
	}
	for i, s := range str {
		for j, c := range cat {
			expected := i == j
			if s.Equal(c) != expected || c.Equal(s) != expected {
				t.Error(s, "vs", c)
			}
		}
	}
}

func BenchmarkSuConcat_build(b *testing.B) {
	for b.Loop() {
		var s Value = NewSuConcat()
		for range 100_000 {
			s = s.(SuConcat).Add("x")
		}
	}
}

func BenchmarkString_build(b *testing.B) {
	for b.Loop() {
		s := ""
		for range 100_000 {
			s += "x"
		}
	}
}
