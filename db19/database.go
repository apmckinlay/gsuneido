// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package db19

import (
	"errors"
	"io"
	"log"
	"os"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19/index"
	"github.com/apmckinlay/gsuneido/db19/index/btree"
	"github.com/apmckinlay/gsuneido/db19/index/ixkey"
	"github.com/apmckinlay/gsuneido/db19/meta"
	"github.com/apmckinlay/gsuneido/db19/meta/schema"
	"github.com/apmckinlay/gsuneido/db19/stats"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/options"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/cksum"
	"github.com/apmckinlay/gsuneido/util/exit"
	"github.com/apmckinlay/gsuneido/util/hacks"
	"github.com/apmckinlay/gsuneido/util/set"
	"github.com/apmckinlay/gsuneido/util/sortlist"
	"github.com/apmckinlay/gsuneido/util/str"
)

// Note: there are also Database methods in
// checkdb.go, state.go, and tran.go

type Database struct {
	filename string

	ck Checker
	triggers
	Store *stor.Stor

	// state is the central immutable state of the database.
	// It must only updated via UpdateState.
	state stateHolder

	mode stor.Mode
	// schemaLock is used to prevent concurrent schema modification
	schemaLock atomic.Bool

	closed    atomic.Bool
	corrupted atomic.Bool

	stats    atomic.Pointer[stats.Stats]
	busy     stats.BusyTally
	busyOnce sync.Once

	// schemaCache holds recent schema-table materializations, keyed by
	// schema HAMT identity. See schema.go.
	schemaCache schemaCache

	// newFormat is true if the database uses
	// the new pack and index key formats (magicNew)
	newFormat bool
}

// magicOld is the database version with the old pack and index key formats
const magicOld = "gsndo004"

// magicNew is the database version with the new pack and index key formats.
// See core.SetNewPackFormat and ixkey.SetNewFormat
const magicNew = "gsndo005"

const magicLen = len(magicOld)
const magicBase = "gsndo"
const tailSize = 8 // len(shutdown/corrupt)
const shutdown = "\x2b\xc1\x85\x63\x8d\x71\x65\x6d"
const corrupt = "\xff\xff\xff\xff\xff\xff\xff\xff"

const maxTables = 4000

// StatsTableName is the name of the system table that stores persistent
// column statistics used by the query optimizer.
const StatsTableName = "_stats_"

// CreateDatabase creates an empty database in the named file
// with the old format.
// NOTE: The returned Database does not have a checker.
func CreateDatabase(filename string) (*Database, error) {
	return CreateDatabaseVersion(filename, false)
}

// CreateDatabaseVersion creates an empty database in the named file
// with the old or new format.
// NOTE: The returned Database does not have a checker.
func CreateDatabaseVersion(filename string, newFormat bool) (*Database, error) {
	store, err := stor.MmapStor(filename, stor.Create)
	if err != nil {
		return nil, err
	}
	db := CreateDbVersion(store, newFormat)
	db.filename = filename
	return db, nil
}

// CreateDb creates an empty database in the store
// with the old format.
// NOTE: The returned Database does not have a checker.
func CreateDb(store *stor.Stor) *Database {
	return CreateDbVersion(store, false)
}

// CreateDbVersion creates an empty database in the store
// with the old or new format.
// It sets the (global) index key format to match.
// NOTE: The returned Database does not have a checker.
func CreateDbVersion(store *stor.Stor, newFormat bool) *Database {
	ixkey.SetNewFormat(newFormat, newFormat)
	var db Database
	db.state.set(&DbState{store: store, Meta: &meta.Meta{}})
	_, buf := store.Alloc(magicLen)
	if newFormat {
		copy(buf, magicNew)
	} else {
		copy(buf, magicOld)
	}
	db.Store = store
	db.mode = stor.Create
	db.newFormat = newFormat
	return &db
}

// NewFormat returns whether the database uses
// the new pack and index key formats.
// Values written to the database must be packed in the matching format,
// see core.SetNewPackFormat
func (db *Database) NewFormat() bool {
	return db.newFormat
}

// OpenDatabase opens the database in the named file for read & write.
// NOTE: The returned Database does not have a checker yet.
func OpenDatabase(filename string) (*Database, error) {
	return OpenDb(filename, stor.Update, true)
}

// OpenDb opens the database in the named file.
// NOTE: The returned Database does not have a checker.
func OpenDb(filename string, mode stor.Mode, check bool) (db *Database, err error) {
	store, err := stor.MmapStor(filename, mode)
	if err != nil {
		return nil, err
	}
	return OpenDbStor(store, mode, check)
}

// OpenDbStor opens the database in the store.
// It sets the (global) index key format to match.
// NOTE: The returned Database does not have a checker.
func OpenDbStor(store *stor.Stor, mode stor.Mode, check bool) (db *Database, err error) {
	defer func() {
		if err != nil {
			store.Close(true)
		}
	}()
	newFormat := version(store)
	ixkey.SetNewFormat(newFormat, newFormat)
	db = &Database{Store: store, mode: mode, newFormat: newFormat}
	var size uint64
	switch db.readTail() {
	case shutdown:
		size = store.Size() - tailSize
	case corrupt:
		return nil, errors.New("corruption previously detected")
	default:
		return nil, errors.New("not shut down properly?")
	}

	defer func() {
		if e := recover(); e != nil {
			err = errCorruptWrap(e)
			db = nil
		}
	}()
	state := ReadState(db.Store, size-uint64(stateLen))
	db.state.set(state)
	if check {
		if err := db.QuickCheck(); err != nil {
			return nil, err
		}
	}
	db.SetStats(ReadStats(db))
	return db, nil
}

// version checks the version of the database
// and returns whether it uses the new format
func version(store *stor.Stor) (newFormat bool) {
	buf := store.Data(0)
	if bufHasPrefix(buf, magicOld) {
		return false
	}
	if bufHasPrefix(buf, magicNew) {
		return true
	}
	if bufHasPrefix(buf, magicBase) {
		core.Fatal("unsupported database version - run compact")
	}
	core.Fatal("not a valid database file")
	return false
}

func bufHasPrefix(buf []byte, prefix string) bool {
	return len(buf) >= len(prefix) && string(buf[:len(prefix)]) == prefix
}

func (db *Database) readTail() string {
	buf := db.Store.Data(db.Store.Size() - tailSize)
	return string(buf[:min(tailSize, len(buf))])
}

// CheckerSync is for tests.
// It assigns a synchronous transaction checker to the database.
// WARNING: CheckerSync does NOT call tran.commit so LayeredOnto is NOT done.
func (db *Database) CheckerSync() {
	db.ck = NewCheck(db)
}

// AddNewTable is used by compact and loading entire database.
// It panics if the table already exists.
func (db *Database) AddNewTable(ts *meta.Schema, ti *meta.Info) {
	db.UpdateState(func(state *DbState) {
		if state.Meta.GetRoSchema(ts.Table) != nil {
			panic("duplicate table")
		}
		state.Meta = state.Meta.Put(ts, ti)
	})
}

// OverwriteTable is used when loading a single table.
// If the table already exists it is replaced.
func (db *Database) OverwriteTable(ts *meta.Schema, ti *meta.Info) {
	db.UpdateState(func(state *DbState) {
		state.Meta = state.Meta.Put(ts, ti)
	})
}

// CheckAllFkeys is used after loading an entire database.
func (db *Database) CheckAllFkeys() {
	state := db.GetState()
	for ts := range state.Meta.Tables() {
		state.Meta.CheckFkeys(&ts.Schema)
	}
}

// schema changes ---------------------------------------------------

// Creating new indexes on an existing table (ensure and alter create)
// must be serialized with check/merge
// to ensure that merge sees a state consistent with the transaction.

func (db *Database) Create(schema *schema.Schema) {
	db.lockSchema()
	defer db.unlockSchema()
	db.RunExclusive(schema.Table, func() {
		db.UpdateState(func(state *DbState) {
			if state.Meta.GetRoSchema(schema.Table) != nil {
				panic("can't create existing table: " + schema.Table)
			}
			db.create(state, schema)
		})
	})
}

func (db *Database) lockSchema() {
	if db.IsCorrupted() {
		panic("database is locked")
	}
	if !db.schemaLock.CompareAndSwap(false, true) {
		panic("concurrent schema modifications are not allowed")
	}
}

func (db *Database) unlockSchema() {
	db.schemaLock.Store(false)
}

func (db *Database) create(state *DbState, sch *schema.Schema) {
	nTables := 0
	for range state.Meta.Tables() {
		nTables++
	}
	if nTables >= maxTables {
		panic("too many tables (limit " + strconv.Itoa(maxTables) + ")")
	}
	sch.Check()
	schema.CheckUniqueIndexes(sch.Table, sch.Indexes, sch.Indexes)
	ts := &meta.Schema{Schema: *sch}
	ts.SetupIndexes()
	indexes := db.createIndexes(ts.Indexes)
	ti := meta.NewInfo(sch.Table, indexes, 0, 0)
	state.Meta = state.Meta.PutNew(ts, ti, sch)
}

func (db *Database) createIndexes(idxs []schema.Index) []*index.Overlay {
	ov := make([]*index.Overlay, len(idxs))
	for i := range ov {
		bt := db.CreateBtree()
		ov[i] = index.OverlayFor(bt)
	}
	return ov
}

func (db *Database) CreateBtree() *btree.T {
	return btree.CreateBtree(db.Store)
}

func (db *Database) BtreeBuilder() *btree.Builder {
	return btree.NewBuilder(db.Store)
}

// Ensure assumes the schema is not already a subset
// (callers should check SchemaSubset first, e.g. to skip permission checks).
func (db *Database) Ensure(sch *schema.Schema) {
	db.lockSchema()
	defer db.unlockSchema()
	handled := false
	var newIdxs []schema.Index
	db.RunExclusive(sch.Table, func() {
		db.UpdateState(func(state *DbState) {
			ts := state.Meta.GetRoSchema(sch.Table)
			if ts == nil { // table doesn't exist
				db.create(state, sch)
				handled = true
			} else {
				var m *meta.Meta
				newIdxs, m = state.Meta.Ensure(sch, db.Store)
				if len(newIdxs) == 0 { // no new indexes OR no data yet
					state.Meta = m
					handled = true
				}
				// else discard meta and just use newIdxs
			}
		})
	})
	if handled {
		return
	}
	// buildIndexes is potentially slow (if there's a lot of data)
	// so we don't want to do it inside RunExclusive/UpdateState
	db.AddExclusive(sch.Table)
	defer func() {
		if e := recover(); e != nil {
			db.EndExclusive(sch.Table)
			panic(e)
		}
	}()
	bts := db.buildIndexes(sch.Table, sch.Columns, newIdxs)
	db.RunEndExclusive(sch.Table, func() {
		db.UpdateState(func(state *DbState) {
			_, meta := state.Meta.Ensure(sch, db.Store) // final run
			// now meta and table info are copies
			if bts != nil {
				installIndexes(meta.GetRoInfo(sch.Table), bts)
			}
			state.Meta = meta
		})
	})
}

// SchemaSubset returns whether the table (ts) already has the ensure schema
func (db *Database) SchemaSubset(schema *schema.Schema) bool {
	state := db.GetState()
	ts := state.Meta.GetRoSchema(schema.Table)
	if ts == nil || // table doesn't exist
		!set.HasSubset(ts.Columns, schema.Columns) ||
		!set.HasSubset(ts.Derived, schema.Derived) {
		return false
	}
	for i := range schema.Indexes {
		ix := ts.FindIndex(schema.Indexes[i].Columns)
		if ix == nil {
			return false
		}
		if !ix.Equal(&schema.Indexes[i]) {
			panic("ensure: index exists but is different")
		}
	}
	return true
}

func (db *Database) AddExclusive(table string) {
	if db.ck != nil {
		if !db.ck.AddExclusive(table) {
			panic("already exclusive: " + table)
		}
	}
}

func (db *Database) EndExclusive(table string) {
	if db.ck != nil {
		db.ck.EndExclusive(table)
	}
}

func (db *Database) RunEndExclusive(table string, fn func()) {
	if db.ck == nil { // for tests
		fn()
		return
	}
	if e := db.ck.RunEndExclusive(table, fn); e != nil {
		panic(e)
	}
}

func (db *Database) RunExclusive(table string, fn func()) {
	if db.ck == nil { // for tests
		fn()
		return
	}
	if e := db.ck.RunExclusive(table, fn); e != nil {
		panic(e)
	}
}

// installIndexes replaces the empty overlays for newly created indexes
// (at the end of ti.Indexes) with ones for the btrees from buildIndexes.
// ti must be a copy, it is modified.
//
// The number of layers must match the existing indexes as of now,
// not as of buildIndexes, because commits from before the table was exclusive
// may have been merged while the indexes were being built.
// Extra layers would never get merged, and so would not be persisted.
func installIndexes(ti *meta.Info, bts []*btree.T) {
	nlayers := ti.Indexes[0].Nlayers()
	nold := len(ti.Indexes) - len(bts)
	for i, bt := range bts {
		ti.Indexes[nold+i] = index.OverlayForN(bt, nlayers)
	}
}

// buildIndexes creates the new btrees when there is existing data.
// It is used by Ensure and AlterCreate.
func (db *Database) buildIndexes(table string,
	newCols []string, newIdxs []schema.Index) []*btree.T {
	if len(newIdxs) == 0 {
		return nil
	}
	rt := db.NewReadTran(core.AllPerms)
	ti := rt.meta.GetRoInfo(table)
	if ti == nil {
		panic("nonexistent table: " + table)
	}
	if ti.Nrows == 0 {
		return nil
	}

	ts := *rt.meta.GetRoSchema(table) // copy
	ts.Columns = set.Union(ts.Columns, newCols)
	schema.CheckIndexes(ts.Table, ts.Columns, newIdxs)
	for i := range newIdxs {
		if ts.FindIndex(newIdxs[i].Columns) != nil {
			panic("duplicate index: " +
				str.Join("(,)", newIdxs[i].Columns) + " in " + ts.Table)
		}
	}

	nold := len(ts.Indexes)
	// Clip to force a copy because SetupNewIndexes modifies existing entries
	ts.Indexes = append(slices.Clip(ts.Indexes), newIdxs...)
	newIdxs = ts.SetupNewIndexes(nold)
	list := sortlist.NewSorting(func(x uint64) bool { return x == 0 },
		MakeLess(db.Store, &newIdxs[0].Ixspec))
	iter := rt.IndexIter(table, 0) // read first index (preexisting)
	for iter.Next(rt); !iter.Eof(); iter.Next(rt) {
		off := iter.CurOff()
		list.Add(off)
	}
	list.Finish()
	bts := make([]*btree.T, len(newIdxs))
	for i := range newIdxs {
		ix := &newIdxs[i]
		fk := &ix.Fk
		if fk.Table != "" {
			fks := rt.getSchema(fk.Table)
			fk.IIndex = fks.IIndex(fk.Columns)
		}
		if i != 0 {
			list.Sort(MakeLess(db.Store, &ix.Ixspec))
		}
		bldr := db.BtreeBuilder()
		iter := list.Iter()
		for off := iter(); off != 0; off = iter() {
			rec := OffToRec(db.Store, off)
			key := ix.Ixspec.Key(rec)
			if !bldr.Add(key, off) {
				panic("cannot build index: duplicate value: " +
					table + " " + ix.String())
			}
			// check foreign key
			if fk.Table != "" {
				k := ix.Ixspec.Trunc(len(fk.Columns)).Key(rec)
				if k != "" && !rt.fkeyOutputExists(fk.Table, fk.IIndex, k) {
					panic("cannot build index: blocked by foreign key: " +
						fk.Table + " " + ix.String())
				}
			}
		}
		bts[i] = bldr.Finish()
	}
	return bts
}

// MakeLess handles _lower! but not rules.
// It is used for indexes (which don't support rules).
func MakeLess(store *stor.Stor, is *ixkey.Spec) func(x, y uint64) bool {
	return func(x, y uint64) bool {
		xr := OffToRec(store, x)
		yr := OffToRec(store, y)
		return is.Compare(xr, yr) < 0
	}
}

func (db *Database) RenameTable(from, to string) bool {
	db.lockSchema()
	defer db.unlockSchema()
	result := false
	db.RunExclusive(from, func() {
		db.UpdateState(func(state *DbState) {
			if m := state.Meta.RenameTable(from, to); m != nil {
				state.Meta = m
				result = true
			}
		})
	})
	return result
}

// Drop removes a table or view
func (db *Database) Drop(table string) error {
	db.lockSchema()
	defer db.unlockSchema()
	state := db.GetState()
	if ts := state.Meta.GetRoSchema(table); ts == nil &&
		state.Meta.GetView(table) == "" {
		return errors.New("can't drop nonexistent table: " + table)
	}
	var err error
	db.RunExclusive(table, func() {
		db.UpdateState(func(state *DbState) {
			if m := state.Meta.Drop(table); m != nil {
				state.Meta = m
			} else {
				err = errors.New("can't drop nonexistent table: " + table)
			}
		})
	})
	return err
}

// AlterRename renames columns
func (db *Database) AlterRename(table string, from, to []string) bool {
	db.lockSchema()
	defer db.unlockSchema()
	result := false
	db.RunExclusive(table, func() {
		db.UpdateState(func(state *DbState) {
			if m := state.Meta.AlterRename(table, from, to); m != nil {
				state.Meta = m
				result = true
			}
		})
	})
	return result
}

// AlterCreate creates columns or indexes
func (db *Database) AlterCreate(sch *schema.Schema) {
	db.lockSchema()
	defer db.unlockSchema()
	db.AddExclusive(sch.Table)
	defer func() {
		if e := recover(); e != nil {
			db.EndExclusive(sch.Table)
			panic(e)
		}
	}()
	// buildIndexes is potentially slow (if there's a lot of data)
	// so we don't want to do it inside UpdateState
	bts := db.buildIndexes(sch.Table, sch.Columns, sch.Indexes)
	db.RunEndExclusive(sch.Table, func() {
		db.UpdateState(func(state *DbState) {
			meta := state.Meta.AlterCreate(sch, db.Store)
			// now meta and table info are copies
			if bts != nil {
				installIndexes(meta.GetRoInfo(sch.Table), bts)
			}
			state.Meta = meta
		})
	})
}

// AlterDrop removes columns or indexes
func (db *Database) AlterDrop(schema *schema.Schema) bool {
	db.lockSchema()
	defer db.unlockSchema()
	result := false
	db.RunExclusive(schema.Table, func() {
		db.UpdateState(func(state *DbState) {
			if m := state.Meta.AlterDrop(schema); m != nil {
				state.Meta = m
				result = true
			}
		})
	})
	if result && len(schema.Indexes) > 0 {
		// indexes are tracked by ordinal, so drop any scan weights
		// recorded against the old ordinals
		db.busy.ResetScans(schema.Table)
	}
	return result
}

func (db *Database) AddView(name, def string) bool {
	if db.IsCorrupted() {
		panic("database is locked")
	}
	result := false
	db.UpdateState(func(state *DbState) {
		if m := state.Meta.AddView(name, def); m != nil {
			state.Meta = m
			result = true
		}
	})
	return result
}

func (db *Database) GetView(name string) string {
	return db.GetState().Meta.GetView(name)
}

//-------------------------------------------------------------------

func (db *Database) Schema(table string) string {
	state := db.GetState()
	ts := state.Meta.GetRoSchema(table)
	if ts == nil {
		return ""
	}
	return ts.Schema.String2()
}

func (db *Database) Size() uint64 {
	db.ckOpen()
	return db.Store.Size()
}

// Transactions only returns the update transactions.
// It returns nil if corrupted.
func (db *Database) Transactions() []int {
	db.ckOpen()
	if db.IsCorrupted() {
		return nil
	}
	return db.ck.Transactions()
}

func (db *Database) Final() int {
	db.ckOpen()
	if db.IsCorrupted() {
		return 0
	}
	return db.ck.Final()
}

func (db *Database) ckOpen() {
	if db.closed.Load() {
		log.Println("database: use after close")
		runtime.Goexit()
	}
}

// Corrupt marks the database as corrupted.
func (db *Database) Corrupt() {
	if db.corrupted.Swap(true) {
		return
	}
	log.Println("ERROR: database corruption detected")
	options.DbStatus.Store("corrupted")
	if db.mode != stor.Read {
		_, buf := db.Store.Alloc(tailSize)
		copy(buf, corrupt)
	} else {
		if f, err := os.OpenFile(db.filename, os.O_RDWR, 0); err == nil {
			defer f.Close()
			f.Seek(-tailSize, io.SeekEnd)
			f.WriteString(corrupt)
		}
	}
}

func (db *Database) IsCorrupted() bool {
	return db.corrupted.Load()
}

func (db *Database) Close() {
	db.close(true)
}
func (db *Database) CloseKeepMapped() {
	db.close(false)
}
func (db *Database) close(unmap bool) {
	if db.closed.Swap(true) {
		return
	}
	if db.ck != nil {
		db.ck.Stop() // writes final state
	}
	if db.mode != stor.Read && !db.IsCorrupted() && db.readTail() != shutdown {
		_, buf := db.Store.Alloc(tailSize)
		copy(buf, shutdown)
	}
	db.Store.Close(unmap)
}

// PersistClose is for tests when no checker
func (db *Database) PersistClose() {
	assert.That(db.ck == nil)
	db.persist(&execPersistSingle{}, false)
	db.close(false)
}

func (db *Database) Closed() bool {
	return db.closed.Load()
}

//-------------------------------------------------------------------

func IndexKey(store *stor.Stor, is *ixkey.Spec, recoff uint64) string {
	return is.Key(OffToRec(store, recoff))
}

// RecToOff returns the database offset of rec, or zero for a derived record.
func RecToOff(store *stor.Stor, rec core.Record) uint64 {
	if rec == "" {
		return 0
	}
	off, _ := store.OffsetOf(unsafe.StringData(string(rec)))
	return off
}

func OffToRec(store *stor.Stor, off uint64) core.Record {
	buf := store.Data(off)
	size := core.RecLen(buf)
	return core.Record(hacks.BStoS(buf[:size]))
}

// OffToRecCk verifies the checksum following the record
func OffToRecCk(store *stor.Stor, off uint64) core.Record {
	buf := store.Data(off)
	size := core.RecLen(buf)
	cksum.MustCheck(buf[:size+cksum.Len])
	return core.Record(hacks.BStoS(buf[:size]))
}

// ReadStats reads the record stored in the stats table by compact.go
// and returns the parsed Stats.
func ReadStats(db *Database) stats.Stats {
	defer func() {
		if r := recover(); r != nil {
			log.Println("ERROR ReadStats:", r)
		}
	}()
	rt := db.NewReadTran(core.AllPerms)
	defer rt.Abort()
	ti := rt.GetInfo(StatsTableName)
	if ti == nil || ti.Nrows == 0 {
		return nil
	}
	iter := rt.IndexIter(StatsTableName, 0)
	iter.Next(rt)
	if iter.Eof() {
		return nil
	}
	off := iter.CurOff()
	rec := rt.GetRecord(off)
	data := rec.GetStr(0)
	if len(data) == 0 {
		return nil
	}
	return stats.UnpackStats(data)
}

const busyInterval = 2 * time.Hour

// BusyAdd adds a column with a given weight to the BusyTally.
func (db *Database) BusyAdd(col string, weight int) {
	db.busyOnce.Do(db.initBusy)
	db.busy.Add(col, weight)
}

func (db *Database) busyAddScan(table string, index, cost int) {
	db.busyOnce.Do(db.initBusy)
	db.busy.AddScan(table, index, cost)
}

func (db *Database) initBusy() {
	go func() {
		ticker := time.NewTicker(busyInterval)
		for range ticker.C {
			db.saveBusy()
		}
	}()
	startTime := time.Now()
	exit.Add("busy", func() { // for testing/development
		if time.Since(startTime) < busyInterval {
			db.saveBusy()
		}
	})
}

func (db *Database) saveBusy() {
	meta := db.GetState().Meta
	getIndexes := func(table string) [][]string {
		ts := meta.GetRoSchema(table)
		if ts == nil {
			return nil
		}
		indexes := make([][]string, len(ts.Indexes))
		for i, ix := range ts.Indexes {
			indexes[i] = ix.Columns
		}
		return indexes
	}
	db.busy.Save(getIndexes)
}

// Stats returns the current stats. The result must be treated as immutable.
func (db *Database) Stats() stats.Stats {
	if p := db.stats.Load(); p != nil {
		return *p
	}
	return nil
}

// ClearStats discards the in-memory query optimizer statistics.
func (db *Database) ClearStats() {
	db.stats.Store(nil)
}

// SetStats replaces the in-memory query optimizer statistics.
// It is used after regenerating the persistent stats table.
func (db *Database) SetStats(st stats.Stats) {
	db.stats.Store(&st)
}
