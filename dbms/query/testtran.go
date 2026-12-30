// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	"iter"
	"slices"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19/index"
	"github.com/apmckinlay/gsuneido/db19/index/ixkey"
	"github.com/apmckinlay/gsuneido/db19/meta"
	"github.com/apmckinlay/gsuneido/db19/stats"
	"github.com/apmckinlay/gsuneido/db19/stor"
)

// testTran has hard coded table schemas for tests
// See also: sizeTran
type testTran struct {
	stats stats.Stats // optional, nil means no stats
}

var _ QueryTran = (*testTran)(nil)

var testSchemas = map[string]*Schema{
	"table": {Columns: []string{"a", "b", "c"},
		Indexes: []Index{{Mode: 'k', Columns: []string{"a"}}}},
	"table2": {Columns: []string{"c", "d", "e"},
		Indexes: []Index{{Mode: 'k', Columns: []string{"e"}}}},
	"customer": {Columns: []string{"id", "name", "city"},
		Indexes: []Index{{Mode: 'k', Columns: []string{"id"}}}},
	"supplier": {Columns: []string{"supplier", "name", "city"}, Indexes: []Index{
		{Mode: 'k', Columns: []string{"supplier"}},
		{Mode: 'i', Columns: []string{"city"}}}},
	"hist": {Columns: []string{"date", "item", "id", "cost"}, Indexes: []Index{
		{Mode: 'k', Columns: []string{"date", "item", "id"}},
		{Mode: 'i', Columns: []string{"item"}}}},
	"hist2": {Columns: []string{"date", "item", "id", "cost"}, Indexes: []Index{
		{Mode: 'k', Columns: []string{"date"}},
		{Mode: 'i', Columns: []string{"id"}}}},
	"trans": {Columns: []string{"item", "id", "cost", "date"}, Indexes: []Index{
		{Mode: 'k', Columns: []string{"date", "item", "id"}},
		{Mode: 'i', Columns: []string{"item"}}}},
	"inven": {Columns: []string{"item", "qty"},
		Indexes: []Index{{Mode: 'k', Columns: []string{"item"}}}},
	"abc": {Columns: []string{"a", "b", "c"}, Indexes: []Index{
		{Mode: 'k', Columns: []string{"b"}},
		{Mode: 'i', Columns: []string{"a"}},
		{Mode: 'k', Columns: []string{"c"}}}},
	"bcd": {Columns: []string{"b", "c", "d"}, Indexes: []Index{
		{Mode: 'k', Columns: []string{"b"}},
		{Mode: 'k', Columns: []string{"c"}},
		{Mode: 'i', Columns: []string{"d"}}}},
	"cus": {Columns: []string{"cnum", "abbrev", "name"},
		Indexes: []Index{{Mode: 'k', Columns: []string{"cnum"}}}},
	"task": {Columns: []string{"tnum", "cnum"},
		Indexes: []Index{{Mode: 'k', Columns: []string{"tnum"}}}},
	"co": {Columns: []string{"tnum", "signed"},
		Indexes: []Index{{Mode: 'k', Columns: []string{"tnum"}}}},
	"alias": {Columns: []string{"id", "name2"},
		Indexes: []Index{{Mode: 'k', Columns: []string{"id"}}}},
	"comp": {Columns: []string{"a", "b", "c"},
		Indexes: []Index{{Mode: 'k', Columns: []string{"a", "b", "c"}}}},
	"withdeps": {Columns: []string{"a", "b", "b_deps", "c", "c_deps"},
		Indexes: []Index{{Mode: 'k', Columns: []string{"a"}}}},
	"comp2": {Columns: []string{"a", "b", "c"}, Indexes: []Index{
		{Mode: 'k', Columns: []string{"a", "b", "c"}},
		{Mode: 'i', Columns: []string{"b"}}}},
	"ixftab": {Columns: []string{"a", "b", "c", "d"}, Indexes: []Index{
		{Mode: 'k', Columns: []string{"a"}},
		{Mode: 'i', Columns: []string{"b", "c"}}}},
}

func (testTran) GetSchema(table string) *Schema {
	if schema := testSchemas[table]; schema != nil {
		setFields(schema)
		return schema
	}
	return nil
}

func (testTran) HasTable(table string) bool {
	return testSchemas[table] != nil
}

func (testTran) CheckPerm(string, TablePerm) {
}

var testInfo = map[string]*meta.Info{
	"alias": {Nrows: 20, Size: 1000},
	"task":  {Nrows: 200, Size: 20000},
	"trans": {Nrows: 200000, Size: 100000},
	"hist2": {Nrows: 1000, Size: 100000},
	"comp":  {Nrows: 1000, Size: 100000},
	"comp2": {Nrows: 0, Size: 0},
}

func (testTran) GetInfo(table string) *meta.Info {
	if _, ok := testSchemas[table]; !ok {
		return nil
	}
	return testInfoFor(table)
}

func (testTran) GetAllInfo() []*meta.Info {
	infos := make([]*meta.Info, 0, len(testSchemas))
	for table := range testSchemas {
		infos = append(infos, testInfoFor(table))
	}
	return infos
}

// testInfoFor returns the Info for a real test table, applying any
// testInfo override. GetInfo and GetAllInfo must agree on the same tables
// and values, otherwise a keyed lookup disagrees with a scan.
func testInfoFor(table string) *meta.Info {
	info := meta.Info{Table: table, Nrows: 100, Size: 10000}
	if ti, ok := testInfo[table]; ok {
		info.Nrows, info.Size = ti.Nrows, ti.Size
	}
	return &info
}

func (testTran) Schemas() iter.Seq[*meta.Schema] {
	return func(yield func(*meta.Schema) bool) {
		for table, schema := range testSchemas {
			schema.Table = table
			setFields(schema)
			if !yield(&meta.Schema{Schema: *schema}) {
				return
			}
		}
	}
}

func setFields(schema *Schema) {
	if len(schema.Indexes) > 0 && schema.Indexes[0].Fields != nil {
		return // already set
	}
	var bestKey []string
	for i := range schema.Indexes {
		if schema.Indexes[i].Mode == 'k' {
			if len(bestKey) == 0 ||
				len(schema.Indexes[i].Columns) < len(bestKey) {
				bestKey = schema.Indexes[i].Columns
			}
		}
	}
	for i := range schema.Indexes {
		ix := &schema.Indexes[i]
		if ix.Mode == 'k' {
			ix.Fields = ix.Columns
		} else {
			ix.Fields = slices.Clone(ix.Columns)
			for _, col := range bestKey {
				if !slices.Contains(ix.Columns, col) {
					ix.Fields = append(ix.Fields, col)
				}
			}
		}
	}
}

func (testTran) Views() iter.Seq2[string, string] {
	return func(yield func(string, string) bool) {}
}

func (t testTran) GetView(table string) string {
	if table == "myview" {
		return "cus join task"
	}
	return ""
}

func (t testTran) GetStore() *stor.Stor {
	return nil
}

func (t testTran) RangeFrac(table string, iIndex int, org, end string) float64 {
	if len(end) == 1 && end != ixkey.Max {
		// Number?, String?, Date? ranges, or less than false, true, or zero.
		// fracPos can't handle these, it would give an empty range.
		return .1
	}

	schema := t.GetSchema(table)
	ix := schema.Indexes[iIndex]
	decode := len(ix.Fields) > 1 || ix.Mode != 'k'
	orgPos := t.fracPos(org, decode)
	endPos := t.fracPos(end, decode)
	return endPos - orgPos
}

// fracPos treats keys as multi-digit decimal numbers.
// Each component of the key should be an integer from 0 to 9.
func (t testTran) fracPos(key string, decode bool) float64 {
	var vals []string
	if decode {
		vals = decodeBound(key)
	} else {
		vals = []string{key}
	}
	var f float64
	mul := float64(.1)
	for i, s := range vals {
		var n int
		if s == ixkey.Max {
			n = 10
		} else {
			var ok bool
			n, ok = Unpack(s).ToInt()
			if !ok {
				return 0
			}
			if i+1 < len(vals) && vals[i+1] == "" {
				n++
			}
		}
		f += mul * float64(n)
		mul /= 10
	}
	return f
}

func (t testTran) Lookup(_ string, _ int, key string) Record {
	// WARNING: assumes key columns match table columns
	var vals []string
	if ixkey.NextSep(key, 0) != -1 { // composite
		vals = ixkey.Decode(key)
	} else {
		vals = []string{key}
	}
	var rb RecordBuilder
	for _, v := range vals {
		rb.AddRaw(v)
	}
	return rb.Build()
}

func (t testTran) Output(*Thread, string, Record) {
	panic("should not be called")
}

func (t testTran) GetIndexI(string, int) *index.Overlay {
	panic("should not be called")
}

func (t testTran) GetRecord(uint64) Record {
	panic("should not be called")
}

func (t testTran) MakeLess(*ixkey.Spec) func(x, y uint64) bool {
	panic("should not be called")
}

func (t testTran) ReadRange(string, int, index.Key, index.Key) {
}

func (t testTran) IndexIter(string, int) index.IndexIter {
	panic("unimplemented")
}

func (t testTran) Num() int {
	return 0
}

func (t testTran) BusyAdd(string, int) {
}

func (t testTran) BusyAddScan(string, int, int) {
}

func (t testTran) Stats() stats.Stats {
	return t.stats
}
