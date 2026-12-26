// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package main

import (
	"bytes"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/index/ixkey"
	"github.com/apmckinlay/gsuneido/db19/meta/schema"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/util/assert"
)

// withFormat sets the pack and index key formats for the test
func withFormat(t *testing.T, newFormat bool) {
	r, w := ixkey.NewFormat()
	p := core.NewPackFormat()
	t.Cleanup(func() {
		ixkey.SetNewFormat(r, w)
		core.SetNewPackFormat(p)
	})
	ixkey.SetNewFormat(newFormat, newFormat)
	core.SetNewPackFormat(newFormat)
}

// withRegistry gives the test its own empty registry,
// so tests don't depend on which statistics currently exist
func withRegistry(t *testing.T) {
	saved := registry
	t.Cleanup(func() { registry = saved })
	registry = nil
}

func TestSelectVisitors(t *testing.T) {
	withRegistry(t)
	one, two, three := &countStat{}, &countStat{}, &countStat{}
	Register("two", 2, two)
	Register("three", 3, three)
	Register("one", 1, one)
	assert.T(t).This(statNames()).Is([]string{"one", "two", "three"})
	assert.T(t).This(func() { Register("two", 4, two) }).
		Panics("duplicate dbstats visitor two")

	test := func(list string, expected ...Visitor) {
		t.Helper()
		vs, err := selectVisitors(list)
		assert.T(t).This(err).Is(nil)
		assert.T(t).This(len(vs)).Is(len(expected))
		for i := range vs {
			assert.T(t).That(vs[i] == expected[i]) // same pointer
		}
	}
	test("", one, two, three)
	test("two", two)
	test("three,one", one, three) // in registered order
	_, err := selectVisitors("one,nonesuch")
	assert.T(t).This(err.Error()).
		Is("unknown stats: nonesuch (valid: one,two,three)")
}

// countStat checks what the framework visits
type countStat struct {
	Base
	tables, keys, recs int
	keys0              []string
}

func (cs *countStat) VisitTable(*Table) { cs.tables++ }
func (cs *countStat) VisitIndexKey(_ *Table, ix *Index, key string, _ uint64) {
	cs.keys++
	if ix.Num == 0 {
		cs.keys0 = append(cs.keys0, strings.Clone(key))
	}
}
func (cs *countStat) VisitRecord(_ *Table, r *Record) {
	cs.recs++
	// the deleted column is not in Fields
	if len(r.Fields) != 3 || len(r.Record) == r.Size() {
		panic("deleted column not removed")
	}
}
func (cs *countStat) Results(w io.Writer, _ *Db) {
	section(w, "Count stat")
	fmt.Fprintln(w, "    records", cs.recs)
}

func TestWalk(t *testing.T) {
	for _, newFormat := range []bool{false, true} {
		withFormat(t, newFormat)
		dbfile := filepath.Join(t.TempDir(), "dbstats.db")
		db, err := db19.CreateDatabaseVersion(dbfile, newFormat)
		assert.T(t).This(err).Is(nil)
		db19.StartConcur(db, 50*time.Millisecond)
		db.Create(&schema.Schema{
			Table:   "tbl",
			Columns: []string{"id", "-", "name", "date"},
			Indexes: []schema.Index{
				{Mode: 'k', Columns: []string{"id"}},
				{Mode: 'i', Columns: []string{"name", "date"}},
			},
		})
		const nrecs = 1000
		ut := db.NewUpdateTran(core.AllPerms)
		for i := range nrecs {
			var b core.RecordBuilder
			b.Add(core.IntVal(i))
			b.Add(core.SuStr("deleted"))
			b.Add(core.SuStr(strings.Repeat("x", i%50)))
			b.Add(core.NewDate(2026, 1+i%12, 1, 0, 0, 0, 0))
			ut.Output(nil, "tbl", b.Build())
		}
		ut.Commit()
		db.Close()
		db, err = db19.OpenDb(dbfile, stor.Read, false)
		assert.T(t).This(err).Is(nil)

		cs := &countStat{}
		visitors := []Visitor{cs}
		info := walk(db, visitors, 1, false)
		assert.T(t).This(cs.tables).Is(1)
		assert.T(t).This(cs.recs).Is(nrecs)
		assert.T(t).This(cs.keys).Is(2 * nrecs)
		assert.T(t).That(slices.IsSorted(cs.keys0))
		assert.T(t).This(info.Nrecs).Is(nrecs)
		assert.T(t).This(info.Nkeys).Is(2 * nrecs)
		assert.T(t).This(info.NewFormat).Is(newFormat)
		assert.T(t).That(info.Compacted < info.Stored)
		assert.T(t).That(info.LeafBytes > 0 && info.BtreeBytes >= info.LeafBytes)

		var buf bytes.Buffer
		report(&buf, info, visitors)
		out := buf.String()
		assert.T(t).That(strings.Contains(out, "tables 1, records 1000,"))
		assert.T(t).That(strings.Contains(out, "\nCount stat\n    records 1000\n"))

		// sampling visits every n'th key
		info = walk(db, []Visitor{&countStat{}}, 10, false)
		assert.T(t).This(info.Nkeys).Is(2 * nrecs / 10)
		db.Close()
	}
}

func TestDecodeKey(t *testing.T) {
	for _, newFormat := range []bool{false, true} {
		withFormat(t, newFormat)
		test := func(parts ...string) {
			t.Helper()
			key := ixkey.CompKey(parts...)
			assert.T(t).This(decodeKey(nil, key)).Is(ixkey.Decode(key))
		}
		test()
		test("abc")
		test("abc", "def")
		test("", "def")
		test("a\x00b", "\x00", "c")
		test(core.Pack(core.False), core.Pack(core.Zero))
	}
}
