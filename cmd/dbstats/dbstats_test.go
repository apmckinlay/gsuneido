// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package main

import (
	"bytes"
	"fmt"
	"io"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/index/btree"
	"github.com/apmckinlay/gsuneido/db19/index/ixkey"
	"github.com/apmckinlay/gsuneido/db19/meta"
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

func TestHeads(t *testing.T) {
	var hk headKeys
	add := func(keys ...string) {
		var heads []uint64
		for _, k := range keys {
			hk.addSize(len(k))
			heads = append(heads, keyHead([]byte(k)))
		}
		hk.addHeads(heads, true)
	}
	test := func(size, unique, nodes, matches int) {
		t.Helper()
		assert.T(t).Msg("size", size).This(hk.bySize[size]).
			Is(headCounts{unique: unique, nodes: nodes, matches: matches})
	}
	add("single") // only counts for sizes
	assert.T(t).This(hk.nkeys).Is(1)
	assert.T(t).This(hk.nodes).Is(0)
	add("", "a", "abc", "abd", "b", "b\x00", "xxxxxxxxy", "xxxxxxxxz")
	assert.T(t).This(hk.nodes).Is(1)
	assert.T(t).This(hk.hkeys).Is(8)
	test(1, 1, 0, 1+9+4+4)
	test(2, 2, 0, 1+1+4+4+4)
	test(3, 4, 0, 4+4+4)
	test(8, 4, 0, 4+4+4) // zero padding and past the end of the head
	add("ab", "ac")
	test(1, 1, 0, 18+4)
	test(2, 4, 1, 14+2)

	hk = headKeys{}
	add("", strings.Repeat("x", 16), strings.Repeat("x", 17),
		strings.Repeat("x", 300))
	assert.T(t).This(hk.sizes[0]).Is(1)
	assert.T(t).This(hk.sizes[16]).Is(1)
	assert.T(t).This(hk.sizes[17]).Is(2)
}

func TestHeadCompares(t *testing.T) {
	test := func(leaf bool, keys string, expected ...int) {
		t.Helper()
		var heads []uint64
		for k := range strings.SplitSeq(keys, " ") {
			heads = append(heads, keyHead([]byte(k)))
		}
		var hk headKeys
		hk.addHeads(heads, leaf)
		assert.T(t).This(hk.compares[:len(expected)]).Is(expected)
	}
	// probes for a, b, c are: b a, b, b c
	test(true, "a b c", 5, 3, 3)
	// tree node search does not stop at b, it goes on to c
	test(false, "a b c", 6, 3, 3)
	// one byte heads are no help
	test(true, "xa xb xc", 5, 5, 3)
	test(false, "xa xb xc", 6, 6, 3)
	// searching for xa also has to compare xb
	test(true, "xa xb y", 5, 4, 3)
}

func TestSplitSim(t *testing.T) {
	// builds with the real btree builder, and checks that
	// the simulation of the current behavior gives the same result
	rnd := rand.New(rand.NewPCG(1, 2))
	test := func(nkeys, groups, maxlen int) {
		t.Helper()
		var keys []string
		for range nkeys {
			b := make([]byte, rnd.IntN(maxlen))
			for i := range b {
				b[i] = byte('a' + rnd.IntN(3))
			}
			keys = append(keys, fmt.Sprintf("group%d,%s%d",
				rnd.IntN(groups), b, rnd.IntN(1e9)))
		}
		slices.Sort(keys)
		keys = slices.Compact(keys)
		bldr := btree.NewBuilder(stor.HeapStor(64 * 1024))
		for i, key := range keys {
			bldr.Add(key, uint64(i+1))
		}
		bt := bldr.Finish()

		ss := &splitStat{}
		for i, m := range splitMins {
			ss.sims[i].min = m
		}
		ix := &Index{Index: &schema.Index{Columns: []string{"a"}}}
		var leaves, leafBytes, prefixes int
		var heads headStat
		tbl := &Table{Schema: &meta.Schema{}}
		bt.Walk(func(nd btree.Node) {
			ss.VisitNode(tbl, ix, nd)
			heads.VisitNode(tbl, ix, nd)
			if nd.IsLeaf() {
				leaves++
				leafBytes += nd.Size()
				prefixes += nd.PrefixLen()
			}
		})
		ss.finish()
		now := ss.sims[0].counts[singleField]
		assert.T(t).This(now.leaves).Is(leaves)
		assert.T(t).This(now.leafBytes).Is(leafBytes)
		assert.T(t).This(now.prefixes).Is(prefixes)
		assert.T(t).This(now.nseps).Is(leaves - 1)
		assert.T(t).This(now.leaf.compares).Is(heads.leafTail.compares)
		for i := range ss.sims {
			sc := ss.sims[i].counts[singleField]
			assert.T(t).This(sc.keys).Is(len(keys))
			assert.T(t).This(sc.nseps).Is(sc.leaves - 1)
			assert.T(t).That(sc.leaves >= leaves)
			assert.T(t).This(len(ss.sims[i].keys)).Is(0)
			assert.T(t).This(ss.sims[i].keysLen).Is(0)
		}
	}
	test(1, 1, 5)
	test(100, 1, 5)
	test(5000, 50, 10)
	test(5000, 5, 400) // limited by node size
	test(3000, 3, 2000)
}

func TestLeafEnd(t *testing.T) {
	test := func(min, next, expected int, common ...int) {
		t.Helper()
		sim := splitSim{min: min, common: common, keys: make([]string, len(common))}
		assert.T(t).This(sim.leafEnd(next)).Is(expected)
	}
	test(100, 9, 10, 0, 5, 5, 5, 5, 5, 5, 5, 1, 5)
	test(80, 9, 8, 0, 5, 5, 5, 5, 5, 5, 5, 1, 5)
	test(90, 9, 9, 0, 5, 5, 5, 5, 5, 5, 5, 1, 5)  // 8 is outside the range
	test(80, 1, 10, 0, 5, 5, 5, 5, 5, 5, 5, 1, 5) // tied, so fullest
	test(50, 9, 1, 0)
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
		assert.T(t).That(strings.Contains(out, "Btree key heads"))
		hs := visitors[2].(*headStat)
		assert.T(t).That(hs.leafFull.nkeys >= 2*nrecs)
		assert.T(t).That(hs.treeFull.nkeys > 0)
		assert.T(t).That(strings.Contains(out, "tbl (name,date)"))
		nix := len(hs.indexes)
		assert.T(t).This(hs.indexes[nix-2].name).Is("tbl (id)")
		assert.T(t).This(hs.indexes[nix-2].kind).Is(singleField)
		assert.T(t).This(hs.indexes[nix-1].kind).Is(composite)
		keys := 0
		for _, ih := range hs.indexes {
			keys += ih.keys
		}
		assert.T(t).This(keys).Is(hs.leafTail.hkeys)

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
