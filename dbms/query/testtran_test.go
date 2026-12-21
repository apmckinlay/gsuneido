// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	"slices"
	"testing"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19/index/ixkey"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestSetFields(t *testing.T) {
	test := func(table string, iIndex int, expected []string) {
		t.Helper()
		schema := testSchemas[table]
		setFields(schema)
		assert.T(t).This(schema.Indexes[iIndex].Fields).Is(expected)
	}
	// key - Fields equals Columns
	test("supplier", 0, []string{"supplier"})
	// non-key - Fields includes key columns
	test("supplier", 1, []string{"city", "supplier"})

	// key with multiple columns
	test("hist", 0, []string{"date", "item", "id"})
	// non-key - key columns not in index columns are added
	test("hist", 1, []string{"item", "date", "id"})

	// single column key
	test("hist2", 0, []string{"date"})
	// non-key with single column key
	test("hist2", 1, []string{"id", "date"})

	// all schemas have Fields set
	for table, schema := range testSchemas {
		setFields(schema)
		for i, ix := range schema.Indexes {
			if len(ix.Fields) == 0 {
				t.Errorf("%s index %d Fields not set", table, i)
			}
			if ix.Mode == 'k' {
				if !slices.Equal(ix.Fields, ix.Columns) {
					t.Errorf("%s key %d Fields should equal Columns", table, i)
				}
			}
		}
	}
}

// One byte bounds should not give an empty range
func TestTestTran_RangeFrac(t *testing.T) {
	test := func(end string, expected float64) {
		t.Helper()
		assert.T(t).This(testTran{}.RangeFrac("customer", 0, "", end)).Is(expected)
	}
	test(PackBool(false), .1)
	test(PackBool(true), .1)
	test(Pack(Zero), .1)
	_, end := PackedNumRange()
	test(end, .1)
	_, end = PackedStrRange()
	test(end, .1)
	_, end = PackedDateRange()
	test(end, .1)

	test(Pack(SuInt16(5)), .5)
	test(ixkey.Max, 1)
}
