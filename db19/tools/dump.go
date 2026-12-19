// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package tools

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/apmckinlay/gsuneido/core"
	. "github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/index"
	"github.com/apmckinlay/gsuneido/db19/meta"
	"github.com/apmckinlay/gsuneido/db19/meta/schema"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/options"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/hacks"
	"github.com/apmckinlay/gsuneido/util/openpgputil"
	"github.com/apmckinlay/gsuneido/util/str"
	"github.com/apmckinlay/gsuneido/util/system"
)

// dumpVersion is from a database with the old pack format
const dumpVersion = "Suneido dump 3\n"
const dumpVersionPrev = "Suneido dump 2\n"

// dumpVersionNew is from a database with the new pack format.
// Dumps write the records as is (no conversion) to keep them fast.
const dumpVersionNew = "Suneido dump 4\n"
const dumpVersionBase = "Suneido dump"

// DumpDatabase exports the entire database to a file
func DumpDatabase(dbfile, to string) (nTables, nViews int, err error) {
	db, err := OpenDb(dbfile, stor.Read, false)
	if err != nil {
		return 0, 0, err
	}
	defer db.Close()
	return Dump(db, to, "")
}

// Dump exports an entire open database to a file
// If checks as it dumps and could mark the database as corrupted.
func Dump(db *Database, to, publicKey string) (nTables, nViews int, err error) {
	if db.IsCorrupted() {
		return 0, 0, fmt.Errorf("dump not allowed when database is locked")
	}
	defer func() {
		if e := recover(); e != nil {
			if strings.HasPrefix(fmt.Sprint(e), "OpenPGP: ") {
				panic(e)
			}
			db.Corrupt()
			err = fmt.Errorf("dump failed: %v", e)
		}
	}()
	f, w, err := dumpOpen(to, publicKey, db.NewPackFormat())
	if err != nil {
		return 0, 0, err
	}
	tmpfile := f.Name()
	defer func() { f.Close(); os.Remove(tmpfile) }()
	nTables, nViews = dump(db, w)
	if err := w.Flush(); err != nil {
		return 0, 0, fmt.Errorf("dump failed: %v", err)
	}
	if err := dumpCloseRename(f, to); err != nil {
		return 0, 0, fmt.Errorf("dump failed: %v", err)
	}
	return nTables, nViews, nil
}

func dump(db *Database, w WriterPlus) (nTables, nViews int) {
	ics := newIndexCheckers()
	defer ics.finish()
	state := db.Persist()
	nViews = dumpViews(state, w)
	type tableSize struct {
		table string
		nrows int
	}
	tables := make([]tableSize, 0, 512)
	for sc := range state.Meta.Tables() {
		ti := state.Meta.GetRoInfo(sc.Table)
		tables = append(tables, tableSize{sc.Table, ti.Nrows})
	}
	// sort largest first to minimize load tail (like compact),
	// tiebreak by name for deterministic output
	sort.Slice(tables, func(i, j int) bool {
		if tables[i].nrows != tables[j].nrows {
			return tables[i].nrows > tables[j].nrows
		}
		return tables[i].table < tables[j].table
	})
	for _, ts := range tables {
		dumpTable2(db, state, ts.table, true, w, ics)
	}
	return len(tables), nViews
}

// DumpTable exports a table to a binary file
func DumpTable(dbfile, table, to string) (nrecs int, err error) {
	db, err := OpenDb(dbfile, stor.Read, false)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	return DumpDbTable(db, table, to, "")
}

// DumpDbTable exports a table to a binary file from an open database.
// It returns the number of records dumped or panics on error.
// If checks as it dumps and could mark the database as corrupted.
func DumpDbTable(db *Database, table, to, publicKey string) (nrecs int, err error) {
	if db.IsCorrupted() {
		return 0, fmt.Errorf("dump not allowed when database is locked")
	}
	defer func() {
		if e := recover(); e != nil {
			if strings.HasPrefix(fmt.Sprint(e), "OpenPGP: ") {
				panic(e)
			}
			db.Corrupt()
			err = fmt.Errorf("dump failed: %v", e)
		}
	}()
	f, w, err := dumpOpen(to, publicKey, db.NewPackFormat())
	if err != nil {
		return 0, err
	}
	tmpfile := f.Name()
	defer func() { f.Close(); os.Remove(tmpfile) }()
	nrecs = dumpDbTable(db, table, w)
	if nrecs == -1 {
		return 0, errors.New("can't find " + table)
	}
	if err := w.Flush(); err != nil {
		return 0, err
	}
	if err := dumpCloseRename(f, to); err != nil {
		return 0, err
	}
	return nrecs, nil
}

func dumpDbTable(db *Database, table string, w WriterPlus) int {
	ics := newIndexCheckers()
	defer ics.finish()
	state := db.Persist()
	return dumpTable2(db, state, table, false, w, ics)
}

func dumpOpen(to, publicKey string, newPackFormat bool) (*os.File, WriterPlus, error) {
	to = strings.ReplaceAll(to, `\`, `/`)
	dir := path.Dir(to)
	f, err := os.CreateTemp(dir, "gs*.tmp")
	if err != nil {
		return nil, nil, err
	}
	var w WriterPlus
	if publicKey == "" {
		w = bufio.NewWriter(f)
	} else {
		encryptor, err := openpgputil.EncryptArmored(publicKey, f)
		pgpck(err)
		w = writerPlus{encryptor}
	}
	if newPackFormat {
		w.WriteString(dumpVersionNew)
	} else {
		w.WriteString(dumpVersion)
	}
	return f, w, nil
}

// dumpFile is the part of *os.File used by dumpCloseRename.
// It is an interface so tests can inject errors.
type dumpFile interface {
	Name() string
	Sync() error
	Close() error
}

// dumpCloseRename replaces to with the completed temporary file.
// It syncs and checks for errors before renaming
// so an incomplete dump never replaces a good one.
// e.g. network shares may not report write errors until sync or close.
func dumpCloseRename(f dumpFile, to string) error {
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return system.RenameBak(f.Name(), to)
}

func pgpck(err error) {
	if err != nil {
		panic("OpenPGP: " + strings.Replace(err.Error(), "openpgp: ", "", 1))
	}
}

type WriterPlus interface {
	io.Writer
	WriteString(s string) (n int, err error)
	WriteByte(b byte) error
	Flush() error
}

type writerPlus struct {
	io.WriteCloser
}

func (w writerPlus) WriteString(s string) (n int, err error) {
	return w.Write(hacks.Stobs(s))
}

func (w writerPlus) WriteByte(b byte) error {
	_, err := w.Write(hacks.Btobs(b))
	return err
}

func (w writerPlus) Flush() error {
	return w.Close()
}

func dumpTable2(db *Database, state *DbState, table string, multi bool,
	w WriterPlus, ics *indexCheckers) int {
	w.WriteString("====== ")
	sc := state.Meta.GetRoSchema(table)
	if sc == nil {
		return -1
	}
	sc.Check(state.Meta.GetRoSchema)
	hasdel := sc.HasDeleted()
	info := state.Meta.GetRoInfo(table)
	schema := sc.DumpString()
	if !multi {
		schema = str.AfterFirst(schema, " ")
	}
	w.WriteString(schema + "\n")
	sum := uint64(0)
	nrows := info.Indexes[0].CheckBtree(func(off uint64) {
		sum += off                       // addition so order doesn't matter
		rec := OffToRecCk(db.Store, off) // verify data checksums
		if hasdel {
			rec = squeeze(rec, sc.Columns)
		}
		writeInt(w, len(rec))
		w.WriteString(string(rec))
	})
	writeInt(w, 0) // end of table records
	if nrows != info.Nrows {
		panic(fmt.Sprintln("dump", table, sc.Indexes[0].Columns,
			"count", nrows, "should equal info", info.Nrows))
	}
	ics.checkOtherIndexes(db.Store, sc, info, nrows, sum) // concurrent
	return nrows
}

// squeeze removes deleted fields. It is used by dump and compact.
func squeeze(rec core.Record, cols []string) core.Record {
	var rb core.RecordBuilder
	for i, col := range cols {
		if col != "-" {
			rb.AddRaw(rec.GetRaw(i))
		}
	}
	return rb.Trim().Build()
}

func writeInt(w WriterPlus, n int) {
	assert.That(0 <= n && n <= math.MaxUint32)
	w.WriteByte(byte(n >> 24))
	w.WriteByte(byte(n >> 16))
	w.WriteByte(byte(n >> 8))
	w.WriteByte(byte(n))
}

func dumpViews(state *DbState, w WriterPlus) int {
	w.WriteString("====== views (view_name,view_definition) key(view_name)\n")
	nrecs := 0
	views := make([]string, 0, 32)
	for name := range state.Meta.Views() {
		views = append(views, name)
	}
	sort.Strings(views)
	for _, name := range views {
		def := state.Meta.GetView(name)
		var b core.RecordBuilder
		b.Add(core.SuStr(name))
		b.Add(core.SuStr(def))
		rec := b.Trim().Build()
		writeInt(w, len(rec))
		w.WriteString(string(rec))
		nrecs++
	}
	writeInt(w, 0) // end of table records
	return nrecs
}

// ------------------------------------------------------------------
// Concurrent checking of additional indexes

func newIndexCheckers() *indexCheckers {
	ics := indexCheckers{work: make(chan indexCheck, 32), // ???
		stop: make(chan void)}
	nw := options.Nworkers
	for range nw {
		ics.wg.Go(ics.worker)
	}
	return &ics
}

type void struct{}

type indexCheckers struct {
	err    atomic.Value // any
	work   chan indexCheck
	stop   chan void
	wg     sync.WaitGroup
	once   sync.Once
	closed bool
}

type indexCheck struct {
	st    *stor.Stor
	table string
	ix    *schema.Index
	ov    *index.Overlay
	count int
	sum   uint64
}

func (ics *indexCheckers) checkOtherIndexes(st *stor.Stor, sc *meta.Schema,
	info *meta.Info, count int, sum uint64) {
	for i := range info.Indexes {
		if i == 0 { // skip first index
			continue
		}
		select {
		case ics.work <- indexCheck{st: st,
			table: info.Table, ix: &sc.Indexes[i],
			ov: info.Indexes[i], count: count, sum: sum}:
		case <-ics.stop:
			panic("") // overridden by finish
		}
	}
}

func (ics *indexCheckers) worker() {
	var table string
	defer func() {
		if e := recover(); e != nil {
			ics.err.Store(fmt.Errorf("%s: %v", table, e))
			ics.once.Do(func() { close(ics.stop) }) // notify main thread
		}
	}()
	for ic := range ics.work {
		table = ic.table
		CheckOtherIndex(ic.st, ic.ix, ic.ov, ic.count, ic.sum, false, nil)
	}
}

func (ics *indexCheckers) finish() {
	if !ics.closed {
		close(ics.work)
		ics.closed = true
	}
	ics.wg.Wait()
	if err := ics.err.Load(); err != nil {
		panic(err)
	}
}
