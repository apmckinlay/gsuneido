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

var testVals = []core.Value{core.EmptyStr, core.False, core.True,
	core.IntVal(-100), core.Zero, core.IntVal(1000000000),
	core.SuStr("\x00"), core.SuStr("\x07z"), core.SuStr("\x0d"), core.SuStr("\x0e"),
	core.SuStr("abc"), core.SuStr("a\x00b"), core.SuStr("\xf2"), core.SuStr("\xf3x"),
	core.NewDate(2026, 12, 17, 0, 0, 0, 0), core.NewDate(2026, 12, 17, 9, 30, 0, 0),
	core.SuObjectOf(core.One, core.SuStr("abc")), core.NewSuRecord()}

func TestPackSizes(t *testing.T) {
	for _, newFormat := range []bool{false, true} {
		withFormat(t, newFormat)
		for _, v := range testVals {
			p := core.Pack(v.(core.Packable))
			old, new := packSizes(p)
			assert.T(t).Msg(v).This(old).Is(len(core.ConvertPackFormat(p, false)))
			assert.T(t).Msg(v).This(new).Is(len(core.ConvertPackFormat(p, true)))
		}
	}
	// raw range strings lose the tag, escaped ones keep the same size
	_, n := packSizes(core.ConvertPackFormat(core.PackStr("abc"), false))
	assert.T(t).This(n).Is(3)
	assert.T(t).That(needsEscape[0x0d] && !needsEscape[0x0e] &&
		!needsEscape[0xf2] && needsEscape[0xf3])
}

// TestKeySizes checks the computed key sizes against keys built
// in each format
func TestKeySizes(t *testing.T) {
	parts := []core.Value{core.SuStr("abc"), core.False, core.IntVal(0),
		core.NewDate(2026, 12, 17, 0, 0, 0, 0), core.SuStr("a\x00b")}
	build := func(newFormat bool) string {
		withFormat(t, newFormat)
		var packed []string
		for _, v := range parts {
			packed = append(packed, core.Pack(v.(core.Packable)))
		}
		return ixkey.CompKey(packed...)
	}
	oldKey, newKey := build(false), build(true)
	ix := &Index{Index: &schema.Index{}, Encodes: true}
	for _, newFormat := range []bool{false, true} {
		withFormat(t, newFormat)
		dbNewFormat = newFormat
		key := oldKey
		if newFormat {
			key = newKey
		}
		var ps packStat
		keySeq++
		ps.VisitIndexKey(nil, ix, key, 0)
		assert.T(t).This(ps.keysOld).Is(len(oldKey))
		assert.T(t).This(ps.keysNew).Is(len(newKey))
		assert.T(t).This(ps.leadSaved).Is(1) // "abc" loses its tag
		assert.T(t).This(ps.badKeys).Is(0)
	}
	dbNewFormat = false
}

func TestDateOnly(t *testing.T) {
	withFormat(t, false)
	d := core.Pack(core.NewDate(2026, 12, 18, 0, 0, 0, 0))
	assert.T(t).That(dateOnly(d))
	dt := core.Pack(core.NewDate(2026, 12, 18, 9, 30, 0, 0))
	assert.T(t).That(!dateOnly(dt))
	var tl dateTally
	tl.add(d)
	tl.add(dt)
	assert.T(t).This(tl.n).Is(2)
	assert.T(t).This(tl.noTime).Is(1)
	assert.T(t).This(tl.old).Is(18)
	assert.T(t).This(tl.new).Is(len(core.ConvertPackFormat(d, true)) +
		len(core.ConvertPackFormat(dt, true)))
}

func TestHeaderStats(t *testing.T) {
	var tl headerTally
	// 10 fields, 3 empty before the last non-empty, 2 trailing empty
	sizes := []int{5, 0, 5, 0, 0, 5, 5, 5, 0, 0}
	tl.add(sizes, 25)
	assert.T(t).This(tl.hdr).Is(2 + 11)
	assert.T(t).This(tl.nempty).Is(3)
	assert.T(t).This(tl.ntrailing).Is(2)
	assert.T(t).This(tl.nrec8).Is(1)
	// bitmap of 8 fields (1 byte) plus 6 offsets
	assert.T(t).This(tl.hdrBitmap).Is(2 + 1 + 6)
	assert.T(t).This(tl.nbitmapRec).Is(1)
	// 12-bit offsets don't help a small record
	assert.T(t).This(tl.hdr12).Is(tl.hdr)
	assert.T(t).This(tl.hdrBoth).Is(tl.hdrBitmap)
}

func TestHeaderStats12(t *testing.T) {
	var tl headerTally
	sizes := slices.Repeat([]int{100}, 20)
	tl.add(sizes, 2000)
	assert.T(t).This(tl.nrec16).Is(1)
	assert.T(t).This(tl.nrec16u4k).Is(1)
	assert.T(t).This(tl.hdr).Is(2 + 2*21)
	assert.T(t).This(tl.hdr12).Is(2 + (3*21+1)/2)
	// no empty fields, so a bitmap only adds bytes
	assert.T(t).This(tl.hdrBitmap).Is(tl.hdr)
	assert.T(t).This(tl.nbitmapRec).Is(0)
	assert.T(t).This(recSize(20, 2000)).Is(2000 + tl.hdr)
}

func TestLeafEntries(t *testing.T) {
	// 10 keys of 10 bytes, offsets within 64 KB of each other
	offs := []uint64{1000000, 1000100, 1065535}
	offs = append(offs, slices.Repeat([]uint64{1000200}, 7)...)
	size := 4 + 7*10 + 100
	old, new := leafEntries(size, 10, 0, offs)
	assert.T(t).This(old).Is(72)
	assert.T(t).This(new).Is(6 + 10*(1+2) + 1)
	// offsets spread too far to save anything
	far := []uint64{0, 1 << 40}
	old, new = leafEntries(4+14+10, 2, 0, far)
	assert.T(t).This(new).Is(old)
}

func TestAppendedSize(t *testing.T) {
	for _, newFormat := range []bool{false, true} {
		withFormat(t, newFormat)
		name := core.Pack(core.SuStr("smith"))
		id := core.Pack(core.SuStr("id\x00123"))
		key := ixkey.CompKey(name, id)
		assert.T(t).This(appendedSize(key, 1)).Is(len(key) - len(ixkey.CompKey(name)))
		assert.T(t).This(appendedSize(key, 2)).Is(0)
		// unique index with an empty value appends the key
		key = ixkey.CompKey("", id)
		assert.T(t).This(appendedSize(key, 1)).Is(len(key))
	}
}

func TestLengthStats(t *testing.T) {
	var tl lengthStat
	sizes := []int{5, 0, 5, 0, 0, 5, 5, 5, 0, 0}
	tl.add(sizes, 25, 2+11)
	assert.T(t).This(tl.flen[0]).Is(5)
	// lengths and varints are no smaller than offsets for a small record
	assert.T(t).This(tl.hdrAlt[altLens]).Is(13)
	assert.T(t).This(tl.hdrAlt[altVarint]).Is(13)
	// 9 boundaries up to 25 with 1 low bit: 9 + 9 + 12 + 1 = 31 bits
	assert.T(t).This(tl.hdrAlt[altEF]).Is(2 + 1 + 1 + 4)
	// b = 3 bits for all 10 lengths, no exceptions
	assert.T(t).This(tl.hdrAlt[altPFD]).Is(2 + 1 + 1 + 4)
	// 1 byte bitmap plus the 5 non-empty fields
	assert.T(t).This(tl.hdrAlt[altBmLens]).Is(2 + 1 + 1 + 5)
	assert.T(t).This(tl.hdrAlt[altBmVarint]).Is(2 + 1 + 1 + 5)
	assert.T(t).This(tl.hdrAlt[altBmEF]).Is(2 + 1 + 1 + 1 + 3)
	assert.T(t).This(tl.hdrAlt[altBmPFD]).Is(2 + 1 + 1 + 1 + 2)
}

func TestPfdHdr(t *testing.T) {
	// b = 2, with 300 as an exception (position byte and 2 byte value)
	assert.T(t).This(pfdHdr([]int{3, 3, 3, 3, 300})).Is(1 + 2 + 3)
	assert.T(t).This(pfdHdr(nil)).Is(0)
}

func TestEfHdr(t *testing.T) {
	assert.T(t).This(efHdr([]int{10})).Is(0)
	// 1 boundary up to 20: l = 4, 4 + 1 + 1 + 1 = 7 bits
	assert.T(t).This(efHdr([]int{10, 10})).Is(1 + 1)
}

func TestVarintHdr(t *testing.T) {
	lens := slices.Repeat([]int{200}, 17)
	// 2-byte varints, plus offsets of fields 8 and 16
	assert.T(t).This(varintHdr(lens)).Is(17*2 + 2*2)
}

func TestSelectVisitors(t *testing.T) {
	all, err := selectVisitors("")
	assert.T(t).This(err).Is(nil)
	assert.T(t).This(len(all)).Is(len(registry))
	vs, err := selectVisitors("dates,pack")
	assert.T(t).This(err).Is(nil)
	assert.T(t).This(vs).Is([]Visitor{registry[0].v, registry[len(registry)-1].v})
	_, err = selectVisitors("pack,nonesuch")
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
		for _, s := range []string{"Pack format", "Compression", "Record headers",
			"Lengths", "Btree leaf", "Key appended", "Dates"} {
			assert.T(t).Msg(s).That(strings.Contains(out, s))
		}
		assert.T(t).That(!strings.Contains(out, "WARNING"))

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
