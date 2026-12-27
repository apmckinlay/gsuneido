// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package core

import (
	"testing"

	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestObIter(t *testing.T) {
	ob := SuObjectOf(SuStr("x"), SuStr("y"))
	ob.Set(SuStr("a"), SuStr("z"))
	rec := SuRecordFromObject(ob)
	collect := func(it Iter) string {
		s := ""
		for x := it.Next(); x != nil; x = it.Next() {
			s += x.String() + " "
		}
		assert.T(t).This(it.Next()).Is(nil) // stays finished
		return s
	}
	type container interface {
		Container
		Iter() Iter
	}
	for _, c := range []container{ob, rec} {
		test := func(it Iter, expected string) {
			t.Helper()
			assert.T(t).This(collect(it)).Is(expected)
			assert.T(t).This(collect(it.Dup())).Is(expected)
		}
		test(c.Iter(), `'x' 'y' 'z' `)
		test(IterValues(c, true, true), `'x' 'y' 'z' `)
		test(IterValues(c, true, false), `'x' 'y' `)
		test(IterValues(c, false, true), `'z' `)
		test(IterValues(c, false, false), `'x' 'y' 'z' `)
		test(IterMembers(c, true, true), `0 1 'a' `)
		test(IterMembers(c, false, true), `'a' `)
		test(IterAssocs(c, true, true), `#(0, 'x') #(1, 'y') #('a', 'z') `)
		assert.T(t).This(c.Iter().Instantiate().String()).Is(`#('x', 'y', 'z')`)
	}
	test := func(ob *SuObject) {
		t.Helper()
		it := ob.Iter()
		it.Next()
		ob.Add(One)
		assert.T(t).This(func() { it.Next() }).Panics("object modified during iteration")
	}
	test(ob)
	test(SuObjectOf(One))
}
