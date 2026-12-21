// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package db19

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19/index"
	"github.com/apmckinlay/gsuneido/db19/index/iface"
	"github.com/apmckinlay/gsuneido/db19/index/ixkey"
	"github.com/apmckinlay/gsuneido/db19/meta/schema"
	"github.com/apmckinlay/gsuneido/db19/stats"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func init() {
	MakeSuTran = func(ut *UpdateTran) *core.SuTran {
		return core.NewSuTran(nil, true)
	}
}

func TestConcurrent(t *testing.T) {
	db := createDb()
	StartConcur(db, 50*time.Millisecond)
	var nclients = 8
	var ntrans = 40000
	if testing.Short() {
		nclients = 4
		ntrans = 100
	}
	var wg sync.WaitGroup
	for range nclients {
		wg.Go(func() {
			for range ntrans {
				ut := output1(db)
				ut.Commit()
				// time.Sleep(time.Duration(rand.Intn(900)) * time.Microsecond)
			}
		})
	}
	wg.Wait()
	db.ck.Stop()
	db.ck = nil

	db.MustCheck()
	var nout = nclients * ntrans
	rt := db.NewReadTran(core.AllPerms)
	ti := rt.meta.GetRoInfo("mytable")
	assert.T(t).Msg("nrows").This(ti.Nrows).Is(nout)
	assert.T(t).Msg("size").This(ti.Size).Is(nout * recSize)

	db.Close()
	ck(CheckDatabase("tmp.db", true))
	os.Remove("tmp.db")
}

func TestTran(t *testing.T) {
	var err error
	db := createDb()
	db.CheckerSync()

	const nout = 4000
	for i := range nout {
		ut := output1(db)
		db.CommitMerge(ut) // commit synchronously
		if i%100 == 50 {
			if i%500 != 250 {
				db.persist(&execPersistSingle{}, false)
			} else {
				db.Close()
				db, err = OpenDatabase("tmp.db")
				ck(err)
				db.CheckerSync()
				db.MustCheck()
			}
		}
	}
	db.persist(&execPersistSingle{}, false)
	db.MustCheck()
	rt := db.NewReadTran(core.AllPerms)
	ti := rt.meta.GetRoInfo("mytable")
	assert.T(t).Msg("nrows").This(ti.Nrows).Is(nout)
	assert.T(t).Msg("size").This(ti.Size).Is(nout * recSize)
	db.Close()

	db, err = OpenDb("tmp.db", stor.Read, true)
	ck(err)
	db.MustCheck()
	rt = db.NewReadTran(core.AllPerms)
	ti = rt.meta.GetRoInfo("mytable")
	assert.T(t).Msg("nrows").This(ti.Nrows).Is(nout)
	assert.T(t).Msg("size").This(ti.Size).Is(nout * recSize)
	db.Close()
	ck(CheckDatabase("tmp.db", true))
	os.Remove("tmp.db")
}

func createDb() *Database {
	db, err := CreateDatabase("tmp.db")
	ck(err)
	createTbl(db)
	return db
}

func createTbl(db *Database) {
	db.Create(&schema.Schema{
		Table:   "mytable",
		Columns: []string{"one", "two"},
		Indexes: []schema.Index{{Mode: 'k', Columns: []string{"one"}}},
	})
}

var recnum atomic.Int32

func output1(db *Database) *UpdateTran {
	n := recnum.Add(1)
	ut := db.NewUpdateTran(core.AllPerms)
	data := (strconv.Itoa(int(n)) + "transaction")[:12]
	ut.Output(nil, "mytable", mkrec(data, "data"))
	return ut
	// NOTE: does not commit
}

func mkrec(args ...string) core.Record {
	var b core.RecordBuilder
	for _, a := range args {
		b.Add(core.SuStr(a))
	}
	return b.Build()
}

func ck(err error) {
	if err != nil {
		panic(err.Error())
	}
}
func TestExclusive(*testing.T) {
	db := CreateDb(stor.HeapStor(8192))
	db.CheckerSync()

	createTbl(db)
	ut2 := db.NewUpdateTran(core.AllPerms)
	ut := db.NewUpdateTran(core.AllPerms)
	db.RunExclusive("mytable", func() {})
	assert.This(db.ck.Output(ut.ct, "mytable", []string{""})).Is(false)
	assert.This(ut.ct.failure.Load()).Is("conflict with exclusive (mytable)")
	// still fails because ut2 started before EndExclusive
	assert.This(db.ck.Output(ut2.ct, "mytable", []string{""})).Is(false)
	assert.This(ut2.ct.failure.Load()).Is("conflict with exclusive (mytable)")

	ut = db.NewUpdateTran(core.AllPerms)
	assert.That(db.ck.Output(ut.ct, "mytable", []string{""}))
	ut.Commit()
}

func TestRangeEnd(t *testing.T) {
	defer ixkey.SetNewFormat(ixkey.NewFormat())
	for _, newFormat := range []bool{false, true} {
		ixkey.SetNewFormat(newFormat, newFormat)
		sep := ixkey.Sep()
		end := func(n int, flds ...string) string {
			return rangeEnd(strings.Join(flds, sep), n)
		}
		assert := assert.T(t).This
		assert(end(1)).Is(sep + ixkey.Max)
		assert(end(1, "foo")).Is("foo" + sep + ixkey.Max)
		assert(end(2, "foo")).Is("foo" + sep + sep + ixkey.Max)
		assert(end(2, "foo", "bar")).Is("foo" + sep + "bar" + sep + ixkey.Max)
		// more fields than n
		assert(end(1, "foo", "bar")).Is("foo" + sep + ixkey.Max)
		// encoded zeros are not separators
		z := ixkey.Encode("\x00x\x00")
		assert(end(2, z)).Is(z + sep + sep + ixkey.Max)
		assert(end(2, z, z)).Is(z + sep + z + sep + ixkey.Max)
	}
}

func TestOutputDupConflict(*testing.T) {
	checkerAbortT1 = true
	defer func() { checkerAbortT1 = false }()
	db := CreateDb(stor.HeapStor(8192))
	db.CheckerSync()
	createTbl(db)
	t1 := db.NewUpdateTran(core.AllPerms)
	t2 := db.NewUpdateTran(core.AllPerms)
	t1.Output(nil, "mytable", mkrec("1"))
	assert.This(func() { t2.Output(nil, "mytable", mkrec("1")) }).
		Panics("conflicted")
}

func TestGetIndexI(*testing.T) {
	db := CreateDb(stor.HeapStor(8192))
	StartConcur(db, 50*time.Millisecond)
	createTbl(db)

	ut := db.NewUpdateTran(core.AllPerms)
	it := index.NewOverIter("mytable", 0)
	it.Next(ut)                           // incorrectly got r/o info
	ut.Output(nil, "mytable", mkrec("1")) // updates r/w info
	it.Rewind()
	it.Next(ut) // output wasn't visible through r/o info
	assert.That(!it.Eof())
	key, _ := it.Cur()
	assert.This(core.Unpack(key)).Is(core.StrVal("1"))
	ut.Commit()

	db.MustCheck()
}

func TestGetIndexI2(t *testing.T) {
	db := CreateDb(stor.HeapStor(8192))
	StartConcur(db, 50*time.Millisecond)
	createTbl(db)

	ut := db.NewUpdateTran(core.AllPerms)
	ut.GetIndexI("mytable", 0) // creates mut's
	ut.Commit()                // moves mut's to layers but does not merge

	ut = db.NewUpdateTran(core.AllPerms)
	ut.Output(nil, "mytable", mkrec("1")) // merges wrong layer
	ut.Commit()

	db.MustCheck()
}

func TestLookupEmptyRecord(t *testing.T) {
	db := CreateDb(stor.HeapStor(8192))
	defer db.Close()
	db.CheckerSync()
	createTbl(db)

	rt := db.NewReadTran(core.AllPerms)
	assert.T(t).This(rt.Lookup("mytable", 0, "")).Is(core.Record(""))
	ut := db.NewUpdateTran(core.AllPerms)
	assert.T(t).This(ut.Lookup("mytable", 0, "")).Is(core.Record(""))
	assert.T(t).This(ut.ReadCount()).Is(1)
	ut.Output(nil, "mytable", mkrec())
	rec := ut.Lookup("mytable", 0, "")
	assert.T(t).This(rec).Is(core.Record("\x00"))
	assert.T(t).That(RecToOff(db.Store, rec) != 0)
	db.CommitMerge(ut)

	rt = db.NewReadTran(core.AllPerms)
	assert.T(t).This(rt.Lookup("mytable", 0, "")).Is(core.Record("\x00"))
	assert.T(t).This(rt.Lookup("mytable", 0, "missing")).Is(core.Record(""))
	ut = db.NewUpdateTran(core.AllPerms)
	assert.T(t).This(ut.Lookup("mytable", 0, "")).Is(core.Record("\x00"))
	assert.T(t).This(ut.Lookup("mytable", 0, "missing")).Is(core.Record(""))
	assert.T(t).This(ut.ReadCount()).Is(2)
	ut.Abort()
}

func TestUpdateUpdateSameBug(t *testing.T) {
	db := CreateDb(stor.HeapStor(8192))
	StartConcur(db, 50*time.Millisecond)
	createTbl(db)

	// Insert initial record with known size and get its offset
	ut := db.NewUpdateTran(core.AllPerms)
	initialRec := mkrec("short", "data") // small record
	ut.Output(nil, "mytable", initialRec)
	ut.Commit()

	ut = db.NewUpdateTran(core.AllPerms)

	ts := ut.getSchema("mytable")
	key := ts.Indexes[0].Ixspec.Key(initialRec)
	dbRec := ut.Lookup("mytable", 0, key)
	if dbRec == "" {
		t.Fatal("Failed to find inserted record")
	}
	recordOffset := RecToOff(db.Store, dbRec)

	// first update
	firstUpdateRec := mkrec("short", "much_longer_data_string_here")
	ut.Update(nil, "mytable", recordOffset, firstUpdateRec)

	// second update using the original offset
	secondUpdateRec := mkrec("short", "medium_data")
	assert.This(func() {
		ut.Update(nil, "mytable", recordOffset, secondUpdateRec)
	}).Panics("update & update on same record")

	db.MustCheck()
}

func TestUpdateDeleteSameBug(t *testing.T) {
	db := CreateDb(stor.HeapStor(8192))
	StartConcur(db, 50*time.Millisecond)
	createTbl(db)

	ut := db.NewUpdateTran(core.AllPerms)
	initialRec := mkrec("delete", "data") // small record
	ut.Output(nil, "mytable", initialRec)
	ut.Commit()

	ut = db.NewUpdateTran(core.AllPerms)

	ts := ut.getSchema("mytable")
	key := ts.Indexes[0].Ixspec.Key(initialRec)
	dbRec := ut.Lookup("mytable", 0, key)
	if dbRec == "" {
		t.Fatal("Failed to find inserted record")
	}
	recordOffset := RecToOff(db.Store, dbRec)

	// first update
	updateRec := mkrec("delete", "update")
	ut.Update(nil, "mytable", recordOffset, updateRec)

	// then delete using the original offset
	assert.This(func() {
		ut.Delete(nil, "mytable", recordOffset)
	}).Panics("update & delete on same record")

	db.MustCheck()
}

func TestRangesBug(t *testing.T) {
	db := CreateDb(stor.HeapStor(8192))
	StartConcur(db, 50*time.Millisecond)

	db.Create(&schema.Schema{
		Table:   "tmp",
		Columns: []string{"a", "b"},
		Indexes: []schema.Index{{Mode: 'k', Columns: []string{"a"}}},
	})

	ut := db.NewUpdateTran(core.AllPerms)
	ut.Output(nil, "tmp", mkrec("1", "2"))
	ut.Output(nil, "tmp", mkrec("", "3"))
	ut.Commit()

	t1 := db.NewUpdateTran(core.AllPerms)
	t2 := db.NewUpdateTran(core.AllPerms)

	// read record where a = ""
	ts := t1.getSchema("tmp")
	emptyKey := ts.Indexes[0].Ixspec.Key(mkrec("", ""))
	dbRec := t1.Lookup("tmp", 0, emptyKey)
	assert.T(t).That(dbRec != "")

	// update tmp where a = 1 set a = 11
	oneKey := ts.Indexes[0].Ixspec.Key(mkrec("1", ""))
	dbRec1 := t1.Lookup("tmp", 0, oneKey)
	assert.T(t).That(dbRec1 != "")
	t1.Update(nil, "tmp", RecToOff(db.Store, dbRec1), mkrec("11", "2"))

	// update tmp where a = "" set a = 9
	dbRec2 := t2.Lookup("tmp", 0, emptyKey)
	assert.T(t).That(dbRec2 != "")
	t2.Update(nil, "tmp", RecToOff(db.Store, dbRec2), mkrec("9", "3"))

	// wait till pending actions are done, with a low priority blocking request
	db.ck.Transactions()
	db.ck.Transactions()

	assert.This(func() { t1.Commit(); t2.Commit() }).Panics("conflicted")

	db.MustCheck()
}

func TestCursorDeleteBehavior(t *testing.T) {
	db := CreateDb(stor.HeapStor(8192))
	StartConcur(db, 50*time.Millisecond)

	// Create table with key column k
	db.Create(&schema.Schema{
		Table:   "testtable",
		Columns: []string{"k"},
		Indexes: []schema.Index{{Mode: 'k', Columns: []string{"k"}}},
	})

	// Insert records with k values 0-5
	ut := db.NewUpdateTran(core.AllPerms)
	for i := range 6 {
		ut.Output(nil, "testtable", mkrec(strconv.Itoa(i)))
	}
	ut.Commit()

	// Create iterator (cursor equivalent)
	iter := index.NewOverIter("testtable", 0)

	// Helper function equivalent to next() closure
	next := func() int {
		rt := db.NewReadTran(core.AllPerms)
		iter.Next(rt)
		if iter.Eof() {
			return -1
		}
		_, off := iter.Cur()
		rec := rt.GetRecord(off)
		kStr := rec.GetStr(0)
		kInt, _ := strconv.Atoi(kStr)
		return kInt
	}

	// Test sequence: next() should return 0, 1, 2
	assert.T(t).Msg("first next").This(next()).Is(0)
	assert.T(t).Msg("second next").This(next()).Is(1)
	assert.T(t).Msg("third next").This(next()).Is(2)

	// Go back one record using Prev
	ut = db.NewUpdateTran(core.AllPerms)
	iter.Prev(ut)
	if !iter.Eof() {
		_, off := iter.Cur()
		rec := ut.GetRecord(off)
		kStr := rec.GetStr(0)
		kInt, _ := strconv.Atoi(kStr)
		assert.T(t).Msg("prev result").This(kInt).Is(1)

		// Delete the record (k=1)
		ut.Delete(nil, "testtable", off)
	}
	ut.Commit()

	// Continue with next() - should get 2 (skipping deleted record 1)
	assert.T(t).Msg("next after delete").This(next()).Is(2)

	db.MustCheck()
}

func TestPerm(t *testing.T) {
	assert := assert.T(t)
	db := CreateDb(stor.HeapStor(8192))
	StartConcur(db, 50*time.Millisecond)
	createTbl(db)

	rec := mkrec("one", "data")
	ut := db.NewUpdateTran(core.AllPerms)
	ut.Output(nil, "mytable", rec)
	ut.Commit()

	ut = db.NewUpdateTran(core.AllPerms)
	key := ut.getSchema("mytable").Indexes[0].Ixspec.Key(rec)
	off := RecToOff(db.Store, ut.Lookup("mytable", 0, key))
	ut.Abort()

	// nil permissions deny permission-checked reads and writes
	rt := db.NewReadTran(nil)
	assert.This(func() {
		rt.IndexIter("mytable", 0)
	}).Panics("not authorized: mytable")
	rt.Abort()
	ut = db.NewUpdateTran(nil)
	assert.This(func() {
		ut.IndexIter("mytable", 0)
	}).Panics("not authorized: mytable")
	assert.This(func() {
		ut.Output(nil, "mytable", mkrec("two", "data"))
	}).Panics("not authorized: mytable")
	assert.This(func() {
		ut.Update(nil, "mytable", off, mkrec("one", "changed"))
	}).Panics("not authorized: mytable")
	assert.This(func() {
		ut.Delete(nil, "mytable", off)
	}).Panics("not authorized: mytable")
	ut.Abort()

	// no permission for the table denies read (via IndexIter) and write
	none := &core.Perms{}
	ut = db.NewUpdateTran(none)
	assert.This(func() {
		ut.IndexIter("mytable", 0)
	}).Panics("not authorized: mytable")
	assert.This(func() {
		ut.Output(nil, "mytable", mkrec("two", "data"))
	}).Panics("not authorized: mytable")
	ut.Abort()

	// read-only permission allows read but denies write
	read := &core.Perms{}
	read.AddTable("mytable", "read")
	ut = db.NewUpdateTran(read)
	ut.Lookup("mytable", 0, key)
	ut.IndexIter("mytable", 0)
	assert.This(func() {
		ut.Output(nil, "mytable", mkrec("two", "data"))
	}).Panics("not authorized: mytable")
	assert.This(func() {
		ut.Update(nil, "mytable", off, mkrec("one", "changed"))
	}).Panics("not authorized: mytable")
	assert.This(func() {
		ut.Delete(nil, "mytable", off)
	}).Panics("not authorized: mytable")
	ut.Abort()

	// write permission includes read and allows write
	write := &core.Perms{}
	write.AddTable("mytable", "write")
	ut = db.NewUpdateTran(write)
	ut.Lookup("mytable", 0, key)
	ut.IndexIter("mytable", 0)
	two := mkrec("two", "data")
	ut.Output(nil, "mytable", two)
	twoKey := ut.getSchema("mytable").Indexes[0].Ixspec.Key(two)
	off2 := RecToOff(db.Store, ut.Lookup("mytable", 0, twoKey))
	off3 := ut.Update(nil, "mytable", off2, mkrec("two", "changed"))
	ut.Delete(nil, "mytable", off3)
	ut.Abort()

	db.MustCheck()
}

func TestFkeyCascadeDeleteNoPerm(t *testing.T) {
	db := CreateDb(stor.HeapStor(8192))
	StartConcur(db, 50*time.Millisecond)
	defer db.Close()

	db.Create(&schema.Schema{
		Table:   "hdr",
		Columns: []string{"a", "b"},
		Indexes: []schema.Index{{Mode: 'k', Columns: []string{"a"}}},
	})
	db.Create(&schema.Schema{
		Table:   "lin",
		Columns: []string{"d", "e", "f"},
		Indexes: []schema.Index{
			{Mode: 'k', Columns: []string{"e"}},
			{Mode: 'i', Columns: []string{"d"},
				Fk: schema.Fkey{Table: "hdr", Columns: []string{"a"}, Mode: schema.Cascade},
			},
		},
	})

	// insert parent and child with explicit full access
	ut := db.NewUpdateTran(core.AllPerms)
	ut.Output(nil, "hdr", mkrec("1", "b1"))
	ut.Output(nil, "lin", mkrec("1", "e1", "f1"))
	ut.Commit()

	// delete from hdr with NO write permission on lin
	perms := &core.Perms{}
	perms.AddTable("hdr", "write")
	ut = db.NewUpdateTran(perms)
	hdrKey := ut.getSchema("hdr").Indexes[0].Ixspec.Key(mkrec("1", "b1"))
	off := RecToOff(db.Store, ut.Lookup("hdr", 0, hdrKey))
	ut.Delete(nil, "hdr", off)
	ut.Commit()

	// cascade should have deleted lin despite no permission
	rt := db.NewReadTran(core.AllPerms)
	ti := rt.GetInfo("lin")
	assert.T(t).This(ti.Nrows).Is(0)
	db.MustCheck()
}

func TestCombineBug(t *testing.T) {
	db := CreateDb(stor.HeapStor(8192))
	StartConcur(db, 50*time.Millisecond)

	db.Create(&schema.Schema{
		Table:   "testtable",
		Columns: []string{"k"},
		Indexes: []schema.Index{{Mode: 'k', Columns: []string{"k"}}},
	})

	ut := db.NewUpdateTran(core.AllPerms)
	ut.Output(nil, "testtable", mkrec("2"))
	ts := ut.getSchema("testtable")
	key := ts.Indexes[0].Ixspec.Key(mkrec("2"))
	ut.Commit()
	db.Persist()

	// Delete the record in a separate transaction
	ut = db.NewUpdateTran(core.AllPerms)
	dbRec := ut.Lookup("testtable", 0, key)
	ut.Delete(nil, "testtable", RecToOff(db.Store, dbRec))
	ut.Commit()

	// Re-output the record in a separate transaction
	ut = db.NewUpdateTran(core.AllPerms)
	ut.Output(nil, "testtable", mkrec("2"))
	ut.Commit()

	// All in one transaction, delete, re-output, delete
	ut = db.NewUpdateTran(core.AllPerms)
	// First delete
	dbRec = ut.Lookup("testtable", 0, key)
	ut.Delete(nil, "testtable", RecToOff(db.Store, dbRec))
	// Re-output the same record
	ut.Output(nil, "testtable", mkrec("2"))
	// Look up the newly output record and delete it again
	dbRec2 := ut.Lookup("testtable", 0, key)
	ut.Delete(nil, "testtable", RecToOff(db.Store, dbRec2))
	ut.Commit()

	db.MustCheck()
}

func TestSchemaSkipScanIter(t *testing.T) {
	db := CreateDb(stor.HeapStor(8192))
	db.CheckerSync()
	defer db.Close()
	st := make(stats.Stats)
	for _, table := range []string{"aa", "ab", "ba", "ca"} {
		db.Create(&schema.Schema{
			Table:   table,
			Columns: []string{"a", "b", "c"},
			Indexes: []schema.Index{
				{Mode: 'k', Columns: []string{"a"}},
				{Mode: 'i', Columns: []string{"b"}},
				{Mode: 'i', Columns: []string{"c"}},
			},
		})
		st[table] = stats.TableStats{Columns: map[string]stats.ColStats{
			"a": {Cardinality: 1},
			"b": {Cardinality: 42, Quantiles: []string{core.Pack(core.SuStr("median"))},
				Tops: []stats.Top{{Value: core.Pack(core.SuStr("top")), Frac: .5}}},
			"c": {Cardinality: 3},
		}}
	}
	db.SetStats(st)
	db.Create(&schema.Schema{
		Table:   "zz",
		Columns: []string{"a"},
		Indexes: []schema.Index{{Mode: 'k', Columns: []string{}}},
	})
	rt := db.NewReadTran(core.AllPerms)
	ut := db.NewUpdateTran(core.AllPerms)
	defer ut.Abort()
	for _, table := range []string{"columns", "indexes", "dbstats"} {
		t.Run(table, func(t *testing.T) {
			testSchemaSkipScanIter(t, rt, table)
			testSchemaSkipScanIter(t, ut, table)
		})
	}
	it := rt.IndexIter("indexes", 0)
	it.SkipScan(iface.All, index.Range{Org: "", End: "\x00"}, 1)
	it.Next(rt)
	assert.T(t).False(it.Eof())
	assert.T(t).This(it.GetRecord(rt).GetStr(0)).Is("zz")
	assert.T(t).This(it.GetRecord(rt).GetStr(1)).Is("")
	it.Next(rt)
	assert.T(t).True(it.Eof())
}

func testSchemaSkipScanIter(t *testing.T, rt interface {
	index.OiTran
	IndexIter(string, int) index.IndexIter
}, table string) {
	t.Helper()
	a := assert.T(t)
	it := rt.IndexIter(table, 0)
	pack := func(s string) string { return core.Pack(core.SuStr(s)) }
	check := func(name, col string) {
		t.Helper()
		a.True(it.HasCur())
		key, off := it.Cur()
		a.This(key).Is(ixkey.CompKey(pack(name), pack(col)))
		a.That(off > 0)
		a.This(it.CurOff()).Is(off)
		rec := it.GetRecord(rt)
		a.This(rec.GetStr(0)).Is(name)
		a.This(rec.GetStr(1)).Is(col)
		if table == "dbstats" && col == "b" {
			a.This(core.ToInt(rec.GetVal(2))).Is(42)
			a.This(rec.GetVal(3).(*core.SuObject).ListGet(0)).Is(core.SuStr("median"))
			top := rec.GetVal(4).(*core.SuObject).ListGet(0).(*core.SuObject)
			a.This(top.ListGet(0).String()).Is(".5")
			a.This(top.ListGet(1)).Is(core.SuStr("top"))
		}
	}
	type pair struct{ name, col string }
	expected := []pair{
		{"aa", "b"}, {"aa", "c"},
		{"ab", "b"}, {"ab", "c"},
		{"ba", "b"}, {"ba", "c"},
		{"ca", "b"}, {"ca", "c"},
	}
	if table == "columns" {
		expected = append(expected,
			pair{"columns", "column"},
			pair{"dbstats", "column"},
			pair{"dbstats", "common"},
			pair{"indexes", "columns"},
		)
	}
	it.SkipScan(iface.All, index.Range{Org: pack("b"), End: pack("d")}, 1)
	for _, p := range expected {
		it.Next(rt)
		check(p.name, p.col)
	}
	it.Next(rt)
	a.True(it.Eof())
	it.Prev(rt)
	a.True(it.Eof())
	it.Rewind()
	for i := len(expected) - 1; i >= 0; i-- {
		it.Prev(rt)
		check(expected[i].name, expected[i].col)
	}
	it.Prev(rt)
	a.True(it.Eof())

	it.SkipScan(index.Range{Org: pack("ab"), End: pack("ca")},
		index.Range{Org: pack("b"), End: pack("d")}, 1)
	it.Next(rt)
	check("ab", "b")
	it.Next(rt)
	check("ab", "c")
	it.Prev(rt)
	check("ab", "b")
	it.Next(rt)
	check("ab", "c")
	it.Next(rt)
	check("ba", "b")
	it.Next(rt)
	check("ba", "c")
	it.Next(rt)
	a.True(it.Eof())

	it.SkipScan(index.Range{Org: pack("ca"), End: pack("ab")},
		index.Range{Org: pack("b"), End: pack("d")}, 1)
	it.Next(rt)
	a.True(it.Eof())
	it.Rewind()
	it.Prev(rt)
	a.True(it.Eof())

	it.SkipScan(iface.All, index.Range{Org: pack("z"), End: ixkey.Max}, 1)
	it.Next(rt)
	a.True(it.Eof())
	it.Rewind()
	it.Prev(rt)
	a.True(it.Eof())

	it.SkipScan(iface.All, index.Range{Org: pack("b"), End: pack("c")}, 1)
	it.Range(index.Range{Org: pack("aa"), End: pack("ab")})
	for _, col := range []string{"a", "b", "c"} {
		it.Next(rt)
		check("aa", col)
	}
	it.Next(rt)
	a.True(it.Eof())
}

// recSize is the size of the records output1 creates (in the current pack format)
var recSize = len(mkrec("123transacti", "data"))
