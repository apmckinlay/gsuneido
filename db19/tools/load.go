// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package tools

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/apmckinlay/gsuneido/core"
	. "github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/index"
	"github.com/apmckinlay/gsuneido/db19/index/btree"
	"github.com/apmckinlay/gsuneido/db19/meta"
	"github.com/apmckinlay/gsuneido/db19/meta/schema"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/dbms/query"
	"github.com/apmckinlay/gsuneido/options"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/cksum"
	"github.com/apmckinlay/gsuneido/util/errs"
	"github.com/apmckinlay/gsuneido/util/hacks"
	"github.com/apmckinlay/gsuneido/util/openpgputil"
	"github.com/apmckinlay/gsuneido/util/sortlist"
	"github.com/apmckinlay/gsuneido/util/system"
)

type slBuilder = sortlist.Builder[uint64]

type loadJob struct {
	db    *Database
	list  *slBuilder
	ts    *meta.Schema
	nrecs int
	size  int
}

// LoadDatabase imports a dumped database from a file.
// Data is copied in the main thread.
// A worker pool builds the indexes with a task per table.
// This means table data and indexes are interleaved.
// This is not optimal for execution but it is faster. (e.g. 3x)
// It returns the number of tables loaded. Errors are fatal.
// It does NOT check foreign key data
// because it assumes the dump was from a valid database.
func LoadDatabase(from, dbfile, privateKey, passphrase string) (
	nTables, nViews int, err error) {
	var errVal atomic.Value // error
	defer func() {
		if e := recover(); e != nil {
			err = errs.From(e)
		}
	}()
	f, r, newFormat := loadOpen(from, privateKey, passphrase)
	defer f.Close()
	// create the database with the dump's format (no conversion)
	db, tmpfile := tmpdb(newFormat)
	defer func() { db.Close(); os.Remove(tmpfile) }()

	// start the workers that build the indexes
	var wg sync.WaitGroup
	channel := make(chan *loadJob)
	finishWorkers := sync.OnceFunc(func() {
		close(channel)
		wg.Wait()
	})
	defer finishWorkers() // stop workers before closing the database on panic
	for range options.Nworkers {
		wg.Go(func() { loadWorker(channel, &errVal) })
	}

	// load the tables
	nTables = 0
	for ; errVal.Load() == nil; nTables++ {
		schema := readLinePrefixed(r, "====== ")
		if schema == "" {
			break
		}
		sch := query.NewAdminParser(schema).Schema()
		ts := &meta.Schema{Schema: sch}
		nrecs, size, list := loadTable1(db, r, schema, ts, false)
		if strings.HasPrefix(schema, "views ") {
			nViews = nrecs
			nTables--
		} else {
			channel <- &loadJob{db: db, ts: ts,
				nrecs: nrecs, size: size, list: list}
		}
	}
	finishWorkers()
	if errVal.Load() != nil {
		return 0, 0, errVal.Load().(error)
	}
	trace("SIZE", db.Store.Size())
	db.CheckAllFkeys()
	db.GetState().Write()
	db.Close()
	ck(system.RenameBak(tmpfile, dbfile))
	return nTables, nViews, nil
}

func loadWorker(jobs <-chan *loadJob, errVal *atomic.Value) {
	// keep receiving after an error so the sender can't block
	for job := range jobs {
		if errVal.Load() == nil {
			job.load(errVal)
		}
	}
}

// load recovers per job so an index build error does not end the worker.
func (job *loadJob) load(errVal *atomic.Value) {
	defer func() {
		if e := recover(); e != nil {
			errVal.Store(fmt.Errorf("error loading %s: %v", job.ts.Table, e))
		}
	}()
	loadTable2(job.db, job.ts, job.nrecs, job.size, job.list, false, false)
}

// LoadTable is used by -load <table>
func LoadTable(table, dbfile string) (int, error) {
	var db *Database
	var err error
	if _, err = os.Stat(dbfile); os.IsNotExist(err) {
		// create the database with the dump's format (no conversion)
		var newFormat bool
		newFormat, err = dumpNewFormat(table + ".su")
		if err == nil {
			db, err = CreateDatabaseVersion(dbfile, newFormat)
		}
	} else {
		db, err = OpenDatabase(dbfile)
	}
	if err != nil {
		return 0, fmt.Errorf("error loading %s: %w", table, err)
	}
	defer db.Close()
	nrecs, err := loadDbTable(table, table+".su", "", "", db)
	if err != nil {
		return 0, err
	}
	db.GetState().Write()
	return nrecs, nil
}

// LoadDbTable is used by dbms.Load / Database.Load
// i.e. on an already open database
func LoadDbTable(table, from, privateKey, passphrase string,
	db *Database) (n int, err error) {
	nrecs, err := loadDbTable(table, from, privateKey, passphrase, db)
	if err != nil {
		return 0, err
	}
	db.Persist() // for safety, not strictly required
	return nrecs, nil
}

func loadDbTable(table, from, privateKey, passphrase string,
	db *Database) (n int, err error) {
	if table == StatsTableName {
		return 0, fmt.Errorf("can't modify system table: %s", table)
	}
	if db.IsCorrupted() {
		return 0, fmt.Errorf("load not allowed when database is locked")
	}
	db.AddExclusive(table)
	defer func() {
		db.EndExclusive(table)
		if e := recover(); e != nil {
			err = fmt.Errorf("error loading %s: %v", table, e)
		}
	}()
	f, r, newFormat := loadOpen(from, privateKey, passphrase)
	defer f.Close()
	schema := table + " " + readLinePrefixed(r, "====== ")
	ts := tableSchema(db, schema)
	// convert if the dump's pack format differs from the database
	convert := newFormat != db.NewFormat()
	nrecs, size, list := loadTable1(db, r, schema, ts, convert)
	loadTable2(db, ts, nrecs, size, list, true, convert)
	return nrecs, nil
}

// loadOpen opens a dump file and checks its version.
// newFormat is true if the dump is from a database
// with the new format.
func loadOpen(filename, privateKey, passphrase string) (
	f *os.File, r *bufio.Reader, newFormat bool) {
	f, err := os.Open(filename)
	ck(err)
	if privateKey == "" {
		r = bufio.NewReader(f)
	} else {
		decryptor, err := openpgputil.DecryptArmored(privateKey, passphrase, f)
		pgpck(err)
		r = bufio.NewReader(decryptor)
	}
	s, err := r.ReadString('\n')
	ck(err)
	if !strings.HasPrefix(s, dumpVersionBase) {
		panic("not a valid dump file")
	}
	if s != dumpVersion && s != dumpVersionPrev && s != dumpVersionNew {
		panic("invalid dump version")
	}
	return f, r, s == dumpVersionNew
}

// dumpNewFormat returns whether an (unencrypted) dump file
// is from a database with the new format
func dumpNewFormat(filename string) (newFormat bool, err error) {
	defer func() {
		if e := recover(); e != nil {
			err = errs.From(e)
		}
	}()
	f, _, newFormat := loadOpen(filename, "", "")
	f.Close()
	return newFormat, nil
}
func tableSchema(db *Database, schem string) *meta.Schema {
	sch := query.NewAdminParser(schem).Schema()
	ts := &meta.Schema{Schema: sch}
	tsCur := db.GetState().Meta.GetRoSchema(ts.Table)
	if tsCur != nil && tsCur.HasFkeyToHere() {
		panic("can't overwrite table that foreign keys point to")
	}
	if ts.HasFkey() {
		panic("can't load single table with foreign keys")
	}
	return ts
}

// loadTable1 reads the data.
// If convert is true, values are converted to the database's pack format
// and stored forward references are replaced, see removeForwards.
func loadTable1(db *Database, r *bufio.Reader, schema string, ts *meta.Schema,
	convert bool) (
	nrows int, size int, list *sortlist.Builder[uint64]) {
	trace(schema)
	if strings.HasPrefix(schema, "views ") {
		return loadViews(db, r, schema), 0, nil
	}
	store := db.Store
	list = sortlist.NewUnsorted(func(x uint64) bool { return x == 0 })
	if convert {
		nrows, size = readRecordsConvert(r, store, list, ts, db.NewFormat())
	} else {
		nrows, size = readRecords(r, store, list)
	}
	trace("nrecs", nrows, "data size", size)
	list.Finish()
	return nrows, size, list
}

// loadTable2 builds the indexes.
// It is multi-threaded when loading an entire database
func loadTable2(db *Database, ts *meta.Schema,
	nrows int, size int, list *slBuilder, overwrite, converted bool) {
	indexes := buildIndexes(ts, list, db, nrows, converted)
	ti := meta.NewInfo(ts.Table, indexes, nrows, size)
	if overwrite {
		db.OverwriteTable(ts, ti)
	} else {
		db.AddNewTable(ts, ti)
	}
}

func readLinePrefixed(r *bufio.Reader, pre string) string {
	s, err := r.ReadString('\n')
	if err == io.EOF {
		return ""
	}
	ck(err)
	if !strings.HasPrefix(s, pre) {
		panic("not a valid dump file")
	}
	return s[len(pre):]
}

func readRecords(in *bufio.Reader, store *stor.Stor, list *slBuilder) (
	nrecs int, size int) {
	intbuf := make([]byte, 4)
	for { // each record
		_, err := io.ReadFull(in, intbuf)
		if err == io.EOF {
			break
		}
		ck(err)
		n := int(binary.BigEndian.Uint32(intbuf))
		if n == 0 {
			break
		}
		off, buf := store.Alloc(n + cksum.Len)
		_, err = io.ReadFull(in, buf[:n])
		ck(err)
		cksum.Update(buf)
		list.Add(off)
		nrecs++
		size += n
	}
	return nrecs, size
}

// readRecordsConvert is like readRecords
// but converts values to the old or new pack format
// and replaces forward references
func readRecordsConvert(in *bufio.Reader, store *stor.Stor, list *slBuilder,
	ts *meta.Schema, newFormat bool) (nrecs int, size int) {
	nforwards := make([]int, len(ts.Columns))
	intbuf := make([]byte, 4)
	var recbuf []byte
	for { // each record
		_, err := io.ReadFull(in, intbuf)
		if err == io.EOF {
			break
		}
		ck(err)
		n := int(binary.BigEndian.Uint32(intbuf))
		if n == 0 {
			break
		}
		if cap(recbuf) < n {
			recbuf = make([]byte, n)
		}
		_, err = io.ReadFull(in, recbuf[:n])
		ck(err)
		// rec is still recbuf itself if there are no changes
		rec := removeForwards(core.Record(hacks.BStoS(recbuf[:n])), nforwards)
		rec = core.ConvertRecordPackFormat(rec, newFormat)
		n = len(rec)
		off, buf := store.Alloc(n + cksum.Len)
		copy(buf, rec)
		cksum.Update(buf)
		list.Add(off)
		nrecs++
		size += n
	}
	warnForwards("load", ts, nforwards)
	return nrecs, size
}

// buildIndexes builds the btrees for a table.
// converted is true if the pack format of the records was converted.
// Conversion preserves the order of simple values,
// except for some negative numbers that the old format sorts incorrectly,
// so the first index may need to be sorted.
// It may not preserve the order of objects
// (because packed members have a length prefix)
// but the sort also handles that.
func buildIndexes(ts *meta.Schema, list *slBuilder, db *Database,
	nrecs int, converted bool) []*index.Overlay {
	i := -1
	defer func() {
		if e := recover(); e != nil {
			index := ""
			if i != -1 {
				index = ts.Indexes[i].String() + " "
			}
			panic(fmt.Sprintf("%s%v", index, e))
		}
	}()
	ts.SetupIndexes()
	ov := make([]*index.Overlay, len(ts.Indexes))
	// The list starts in index zero's order.
	for i = range ts.Indexes {
		ix := &ts.Indexes[i]
		trace(ix)
		less := MakeLess(db.Store, &ix.Ixspec)
		if i != 0 {
			list.Sort(less)
		}
		before := db.Store.Size()
		bt := buildIndex(ts, ix, list, db, nrecs, i == 0 && (ix.Mode != 'k' || converted))
		if bt == nil {
			// Either the pack format conversion changed the order, or
			// non-key indexes include BestKey, which SetupIndexes may
			// recompute differently from the source (e.g. if a key was added
			// later), so the dump order may not match the new index entries.
			// The partial btree is left as garbage (until compact).
			list.Sort(less)
			bt = buildIndex(ts, ix, list, db, nrecs, false)
		}
		if bt.TreeLevels() > 6 {
			log.Println("ERROR: btree levels > 6 in", ts.Table, "nrecs", nrecs, "treeLevels", bt.TreeLevels(), "index", ts.Indexes[i].Columns)
		}
		ov[i] = index.OverlayFor(bt)
		trace("size", db.Store.Size()-before)
	}
	return ov
}

// buildIndex builds a btree from the list, which must be in index order.
// If allowUnordered, it returns nil if the list is out of order.
func buildIndex(ts *meta.Schema, ix *schema.Index, list *slBuilder,
	db *Database, nrecs int, allowUnordered bool) (bt *btree.T) {
	if allowUnordered {
		defer func() {
			if e := recover(); e != nil {
				if e != btree.KeysOutOfOrder {
					panic(e)
				}
				bt = nil
			}
		}()
	}
	bldr := db.BtreeBuilder()
	iter := list.Iter()
	n := 0
	for off := iter(); off != 0; off = iter() {
		if !bldr.Add(IndexKey(db.Store, &ix.Ixspec, off), off) {
			panic("cannot build index: duplicate value: " +
				ts.Table + " " + ix.String())
		}
		n++
	}
	assert.That(n == nrecs)
	return bldr.Finish()
}

func loadViews(db *Database, in *bufio.Reader, schema string) int {
	assert.That(strings.HasPrefix(schema, "views (view_name,view_definition)"))
	intbuf := make([]byte, 4)
	buf := make([]byte, 32768)
	nrecs := 0
	for { // each record
		_, err := io.ReadFull(in, intbuf)
		if err == io.EOF {
			break
		}
		ck(err)
		n := int(binary.BigEndian.Uint32(intbuf))
		if n == 0 {
			break
		}
		_, err = io.ReadFull(in, buf[:n])
		ck(err)

		rec := core.Record(string(buf[:n]))
		name := rec.GetStr(0)
		def := rec.GetStr(1)
		db.AddView(name, def)

		nrecs++
	}
	return nrecs
}

func ck(err error) {
	if err != nil {
		panic(err.Error())
	}
}

func trace(...any) {
	// fmt.Println(args...) // comment out to disable tracing
}
