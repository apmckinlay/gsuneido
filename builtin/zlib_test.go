// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"strings"
	"sync"
	"testing"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestZlib(t *testing.T) {
	assert := assert.T(t)
	test := func(s string) {
		t.Helper()
		c := zlib_Compress(SuStr(s))
		assert.This(ToStr(zlib_Uncompress(c))).Is(s)
	}
	test("")
	test("hello world")
	test(strings.Repeat("the quick brown fox ", 10000))
	test("hello world") // reused writer must not carry over state
}

func TestZlibConcurrent(*testing.T) {
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := strings.Repeat(string(rune('a'+i)), 1000+i)
			for range 100 {
				c := zlib_Compress(SuStr(s))
				assert.This(ToStr(zlib_Uncompress(c))).Is(s)
			}
		}()
	}
	wg.Wait()
}

func BenchmarkZlibCompress(b *testing.B) {
	s := SuStr(strings.Repeat("some packed actions 0123456789 ", 120))
	for b.Loop() {
		zlib_Compress(s)
	}
}
