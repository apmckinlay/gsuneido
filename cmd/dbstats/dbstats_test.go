// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package main

import (
	"bytes"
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
	"github.com/apmckinlay/gsuneido/util/dnum"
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

func TestExponents(t *testing.T) {
	pos4, both4, pos8, both8 := expSchemes[0], expSchemes[1], expSchemes[2], expSchemes[3]
	assert.T(t).This(curStrMin).Is(14)
	assert.T(t).This(pos4.strMin()).Is(24)
	assert.T(t).This(both4.strMin()).Is(34)
	assert.T(t).This(pos8.strMin()).Is(32)
	assert.T(t).This(both8.strMin()).Is(50)
	assert.T(t).This(expSchemes[4].strMin()).Is(24)
	for _, newFormat := range []bool{false, true} {
		withFormat(t, newFormat)
		test := func(v core.Value, expected ...int) {
			t.Helper()
			p := core.PackValue(v)
			for i, es := range expSchemes {
				assert.T(t).Msg(v, es).This(es.saves(p)).Is(expected[i])
			}
		}
		num := func(s string) core.Value {
			return core.SuDnum{Dnum: dnum.FromStr(s)}
		}
		test(core.Zero, 0, 0, 0, 0, 0)
		test(core.One, 1, 1, 1, 1, 1)
		test(core.IntVal(-1), 0, 1, 0, 1, 1)
		test(core.IntVal(9999), 1, 1, 1, 1, 1)
		test(core.IntVal(10000), 0, 0, 1, 1, 1)
		test(core.IntVal(-10000), 0, 0, 0, 1, 0)
		test(core.IntVal(999999), 0, 0, 1, 1, 1)
		test(core.IntVal(1000000), 0, 0, 1, 1, 0)
		test(core.IntVal(-10), 0, 1, 0, 1, 0)
		test(num(".1"), 1, 1, 1, 1, 1)
		test(num(".01"), 1, 1, 1, 1, 0)
		test(core.IntVal(100000000), 0, 0, 0, 0, 0)
		test(num(".00001"), 1, 1, 1, 1, 0) // exponent -4
		test(num(".000001"), 0, 0, 1, 1, 0)
		test(num("-.000001"), 0, 0, 0, 1, 0)
		test(core.Inf, 0, 0, 0, 0, 0)
		test(core.NegInf, 0, 0, 0, 0, 0)
		test(core.EmptyStr, 0, 0, 0, 0, 0)
		test(core.True, 0, 0, 0, 0, 0)
		test(core.SuStr("abc"), 0, 0, 0, 0, 0)
		test(core.SuStr("\x0d"), 0, 0, 0, 0, 0) // already escaped
		test(core.SuStr(" x"), 0, -1, 0, -1, 0)
		test(core.SuStr("123"), 0, 0, 0, -1, 0)
		test(core.SuStr("234"), 0, 0, 0, 0, 0)
	}
}

func TestSelectVisitors(t *testing.T) {
	all, err := selectVisitors("")
	assert.T(t).This(err).Is(nil)
	assert.T(t).This(len(all)).Is(len(registry))
	vs, err := selectVisitors("exponents")
	assert.T(t).This(err).Is(nil)
	assert.T(t).This(vs).Is([]Visitor{registry[0].v})
	_, err = selectVisitors("exponents,nonesuch")
	assert.T(t).That(err != nil)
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
func (cs *countStat) Results(w io.Writer, _ *Db) {}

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
		visitors := append([]Visitor{cs}, all(t)...)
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
		report(&buf, info, visitors[1:])
		out := buf.String()
		assert.T(t).That(strings.Contains(out, "Small number exponents"))

		// sampling visits every n'th key
		info = walk(db, []Visitor{&countStat{}}, 10, false)
		assert.T(t).This(info.Nkeys).Is(2 * nrecs / 10)
		db.Close()
	}
}

func all(t *testing.T) []Visitor {
	vs, err := selectVisitors("")
	assert.T(t).This(err).Is(nil)
	return vs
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
