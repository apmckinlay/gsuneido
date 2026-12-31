// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package db19

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19/index"
	"github.com/apmckinlay/gsuneido/db19/index/iface"
	"github.com/apmckinlay/gsuneido/db19/meta/schema"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestReadBuf(t *testing.T) {
	whole := iface.WholeKey
	split := func(prefix, suffix string) iface.Key {
		return iface.Key{Prefix: prefix, Suffix: suffix}
	}
	var rb readBuf
	check := func(expected string) {
		t.Helper()
		s := ""
		for _, r := range rb.take() {
			assert.T(t).This(r.from.Prefix + r.to.Prefix).Is("")
			s += fmt.Sprint(r.table, r.index, ":", r.from, "-", r.to, " ")
		}
		assert.T(t).This(s).Is(expected)
		assert.T(t).This(len(rb.reads)).Is(0)
		assert.T(t).This(rb.nadds).Is(0)
	}
	check("")
	// next
	rb.add("t", 0, whole("a"), split("k", "1"))
	rb.add("t", 0, split("k", "1"), split("k", "2"))
	rb.add("t", 0, split("k", "2"), whole("z"))
	check("t0:a-z ")
	// prev
	rb.add("t", 0, split("k", "2"), whole("z"))
	rb.add("t", 0, split("k", "1"), split("k", "2"))
	check("t0:k1-z ")
	// next then prev
	rb.add("t", 0, whole("a"), whole("c"))
	rb.add("t", 0, whole("c"), whole("e"))
	rb.add("t", 0, whole("c"), whole("e"))
	check("t0:a-e t0:c-e ")
	// different table or index
	rb.add("t", 0, whole("a"), whole("c"))
	rb.add("t", 1, whole("c"), whole("e"))
	rb.add("u", 0, whole("c"), whole("e"))
	check("t0:a-c t1:c-e u0:c-e ")
	// interleaved
	rb.add("t", 0, whole("a"), whole("b"))
	rb.add("u", 0, whole("x"), whole("x"))
	rb.add("t", 0, whole("b"), whole("c"))
	rb.add("u", 0, whole("y"), whole("y"))
	rb.add("t", 0, whole("c"), whole("d"))
	check("t0:a-d u0:x-x u0:y-y ")
	// many scans advancing together
	key := func(i int) iface.Key { return whole(fmt.Sprintf("%03d", i)) }
	for i := range 50 {
		for j := range readBufBack {
			rb.add("t", j, key(i), key(i+1))
		}
	}
	assert.T(t).This(len(rb.take())).Is(readBufBack)
	// nested, the outer scan should not get left behind by the lookups
	for nlookups := range readBufBack {
		var rb readBuf
		const nrows = 20
		nouter := 0
		take := func() {
			for _, r := range rb.take() {
				if r.table == "outer" {
					nouter++
				}
			}
		}
		ntakes := 1
		for i := range nrows {
			if rb.add("outer", 0, key(i), key(i+1)) {
				take()
				ntakes++
			}
			for j := range nlookups {
				if rb.add("inner", j, key(i*7), key(i*7)) {
					take()
					ntakes++
				}
			}
		}
		take()
		assert.T(t).Msg("nlookups", nlookups).That(nouter <= ntakes)
	}
}

// TestReadBufOrder checks that the reads are kept in order
// when a scan does a lookup for each row e.g. a join, or a loop with Query1.
// If the lookups get out of order then the checker needs many more ranges
// and the transaction can get "too many reads".
func TestReadBufOrder(t *testing.T) {
	const nrows = 9000
	key := func(i int) iface.Key { return iface.WholeKey(fmt.Sprintf("%05d", i)) }
	var rb readBuf
	prev := ""
	unordered := 0
	check := func() {
		for _, r := range rb.take() {
			if r.table == "inner" {
				if r.from.String() < prev {
					unordered++
				}
				prev = r.from.String()
			}
		}
	}
	db := CreateDb(stor.HeapStor(8192))
	cc := StartCheckCo(db, mergeSink(), nil)
	db.ck = cc
	defer cc.pq.Put(stopPriority, 0, nil)
	ut := db.NewUpdateTran(core.AllPerms)
	read := func(table string, from, to iface.Key) {
		if rb.add(table, 0, from, to) {
			check()
		}
		cc.ReadRange(ut.ct, table, 0, from, to)
	}
	for i := range nrows {
		read("outer", key(i), key(i+1))
		read("inner", key(i), key(i))
	}
	check()
	assert.T(t).This(unordered).Is(0)
	assert.T(t).This(prev).Is(key(nrows - 1).String())
	// ReadCount sends the remaining reads and returns the checker's total.
	// The scan should be combined into one range, plus one for each lookup.
	// Any lost reads would make this smaller, and it is -1 if the tran aborted.
	assert.T(t).This(ut.ReadCount()).Is(1 + nrows)
}

func readBufDb(nrows int) *Database {
	db := CreateDb(stor.HeapStor(8192))
	StartConcur(db, 1e12)
	db.Create(&schema.Schema{
		Table:   "mytable",
		Columns: []string{"one", "two"},
		Indexes: []schema.Index{{Mode: 'k', Columns: []string{"one"}}},
	})
	ut := db.NewUpdateTran(core.AllPerms)
	for i := range nrows {
		ut.Output(nil, "mytable", mkrec(fmt.Sprintf("key%04d", i), "x"))
	}
	ut.Commit()
	// use Persist, not PersistSync, because the merger is running
	db.Persist() // so the rows are in the btree
	// Adding an index to existing data uses btree.Builder,
	// which gives leaf nodes with prefixes, unlike inserting into an empty btree.
	db.AlterCreate(&schema.Schema{
		Table:   "mytable",
		Indexes: []schema.Index{{Mode: 'i', Columns: []string{"two", "one"}}},
	})
	for _, ov := range db.Persist().Meta.GetRoInfo("mytable").Indexes {
		ov.CheckMerged()
	}
	return db
}

// TestReadBufScan checks that a scan gets combined
func TestReadBufScan(t *testing.T) {
	db := readBufDb(500)
	defer db.ck.Stop()
	for _, cur := range []bool{false, true} {
		for _, step := range []func(index.IndexIter, index.OiTran){
			index.IndexIter.Next, index.IndexIter.Prev} {
			ut := db.NewUpdateTran(core.AllPerms)
			it := ut.IndexIter("mytable", 1) // has prefixes
			n := 0
			for step(it, ut); !it.Eof(); step(it, ut) {
				if cur {
					it.Cur() // e.g. index filters
				}
				n++
				if n == 250 {
					// must be split, or else this does not test Cur
					r := ut.ct.readBuf.reads[0]
					assert.T(t).That(r.from.Prefix != "" || r.to.Prefix != "")
				}
			}
			assert.T(t).This(n).Is(500)
			assert.T(t).This(len(ut.ct.readBuf.reads)).Is(1)
			assert.T(t).This(ut.ReadCount()).Is(1)
			assert.T(t).This(len(ut.ct.readBuf.reads)).Is(0)
			ut.Commit()
		}
	}
}

func TestReadBufConflict(t *testing.T) {
	db := readBufDb(10)
	defer db.ck.Stop()
	test := func(write1, write2 bool, expected string) {
		t.Helper()
		t1 := db.NewUpdateTran(core.AllPerms)
		t2 := db.NewUpdateTran(core.AllPerms)
		if write1 {
			output(t1)
		}
		it := t1.IndexIter("mytable", 0)
		for it.Next(t1); !it.Eof(); it.Next(t1) {
		}
		assert.T(t).This(len(t1.ct.readBuf.reads)).Is(1)
		if write2 {
			output(t2)
		}
		t2.Commit()
		assert.T(t).This(t1.Complete()).Like(expected)
	}
	const conflict = "read in this transaction conflicted with " +
		"write in another transaction (mytable)"
	test(true, true, conflict)
	test(true, false, "")
	test(false, true, "") // conflicts are ignored if no writes
}

func output(ut *UpdateTran) {
	n := recnum.Add(1)
	ut.Output(nil, "mytable", mkrec(fmt.Sprintf("new%06d", n), "x"))
}

// TestReadBufRandom runs random overlapping transactions through CheckCo
// and verifies the results independently of how the checker works.
// The actions are from one goroutine so their order is known.
func TestReadBufRandom(t *testing.T) {
	const nkeys = 300
	type rng struct{ from, to string }
	type tran struct {
		ut         *UpdateTran
		start, end int
		reads      []rng
		writes     []string
		ok         bool
	}
	key := func(i int) string { return fmt.Sprintf("%03d", i) }
	conflict := func(r, w *tran) bool {
		for _, k := range w.writes {
			for _, rg := range r.reads {
				if rg.from <= k && k <= rg.to {
					return true
				}
			}
		}
		return false
	}
	db := CreateDb(stor.HeapStor(8192))
	cc := StartCheckCo(db, mergeSink(), nil)
	db.ck = cc
	defer cc.pq.Put(stopPriority, 0, nil)

	clock := 0
	tick := func() int { clock++; return clock }
	read := func(tr *tran, from, to int) {
		// split like a btree would
		k := func(i int) iface.Key {
			return iface.Key{Prefix: key(i)[:1], Suffix: key(i)[1:]}
		}
		cc.ReadRange(tr.ut.ct, "t", 0, k(from), k(to))
		tr.reads = append(tr.reads, rng{key(from), key(to)})
	}
	ntrans := 20000
	if testing.Short() {
		ntrans = 4000
	}
	var active, done []*tran
	nok, nfail := 0, 0
	for len(done) < ntrans {
		if len(active) < 5 {
			active = append(active, &tran{start: tick(),
				ut: db.NewUpdateTran(core.AllPerms)})
		}
		i := rand.IntN(len(active))
		tr := active[i]
		switch rand.IntN(6) {
		case 0, 1: // scan forward or back, possibly more than the buffer limits
			n := 1 + rand.IntN(8)
			lo := rand.IntN(nkeys - n)
			if rand.IntN(2) == 0 {
				for j := lo; j < lo+n; j++ {
					read(tr, j, j+1)
				}
			} else {
				for j := lo + n; j > lo; j-- {
					read(tr, j-1, j)
				}
			}
		case 2: // lookup
			j := rand.IntN(nkeys)
			read(tr, j, j)
		case 3:
			j := rand.IntN(nkeys)
			read(tr, j, j) // like dupOutputBlock
			cc.Output(tr.ut.ct, "t", []string{key(j)})
			tr.writes = append(tr.writes, key(j))
		default:
			tr.end = tick()
			tr.ok = cc.Commit(tr.ut)
			active = append(active[:i], active[i+1:]...)
			done = append(done, tr)
		}
	}
	for _, tr := range active {
		cc.Abort(tr.ut.ct, "")
		tr.end = tick()
		done = append(done, tr)
	}
	overlapping := func(tr *tran, fn func(*tran) bool) bool {
		for _, x := range done {
			if x != tr && x.start < tr.end && tr.start < x.end && fn(x) {
				return true
			}
		}
		return false
	}
	for _, tr := range done[:ntrans] {
		if tr.ok {
			nok++
			// must not have read anything written by
			// a transaction that committed while it was running
			missed := len(tr.writes) > 0 && overlapping(tr, func(x *tran) bool {
				return x.ok && x.end < tr.end && conflict(tr, x)
			})
			assert.T(t).Msg("missed conflict").That(!missed)
		} else {
			nfail++
			// must have had an actual conflict
			assert.T(t).Msg("false conflict").That(len(tr.writes) > 0 &&
				overlapping(tr, func(x *tran) bool {
					return conflict(tr, x) || conflict(x, tr)
				}))
		}
	}
	assert.T(t).That(nok > ntrans/10)
	assert.T(t).That(nfail > ntrans/100)
}
