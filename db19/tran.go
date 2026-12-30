// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package db19

import (
	"fmt"
	"iter"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"slices"

	"github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/core/trace"
	"github.com/apmckinlay/gsuneido/db19/index"
	"github.com/apmckinlay/gsuneido/db19/index/ixkey"
	"github.com/apmckinlay/gsuneido/db19/meta"
	"github.com/apmckinlay/gsuneido/db19/meta/schema"
	"github.com/apmckinlay/gsuneido/db19/stats"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/cksum"
	"github.com/apmckinlay/gsuneido/util/hacks"
	"github.com/apmckinlay/gsuneido/util/str"
)

type tran struct {
	db    *Database
	meta  *meta.Meta
	perms *core.Perms
	// scache is the transaction's captured schema-table materializations.
	// It is resolved lazily on first schema-table access.
	scache        *schemaCacheEntry
	noSchemaCache bool // Asof snapshots must not enter the shared cache
}

// CheckPerm panics if the transaction's permissions do not allow action on table.
// Nil permissions deny all access; use core.AllPerms for unrestricted access.
func (t *tran) CheckPerm(table string, action core.TablePerm) {
	if action == core.PermWrite && IsSystemTable(table) {
		panic("can't modify system table: " + table)
	}
	if !t.perms.TableActAllowed(table, action) {
		panic("not authorized: " + table)
	}
}

// SetPerms overrides the transaction's permissions
// and returns the previous permissions.
func (t *tran) SetPerms(perms *core.Perms) *core.Perms {
	prev := t.perms
	t.perms = perms
	return prev
}

// GetInfo returns read-only Info for the table or nil if not found
func (t *tran) GetInfo(table string) *meta.Info {
	if st := getSchemaTable(table); st != nil {
		nrows := st.nrows(t)
		return &meta.Info{Table: table, Nrows: nrows, Size: nrows * 32}
	}
	return t.meta.GetRoInfo(table)
}

func (t *tran) TableInfo(table string) (nrows, size int) {
	info := t.GetInfo(table)
	if info == nil {
		panic("nonexistent table: " + table)
	}
	return info.Nrows, info.Size
}

func (t *tran) GetSchema(table string) *schema.Schema {
	if st := getSchemaTable(table); st != nil {
		return st.schema()
	}
	return &t.getSchema(table).Schema
}

// HasTable returns true if the table exists (not a view or tombstone)
func (t *tran) HasTable(table string) bool {
	return t.meta.GetRoSchema(table) != nil
}

func (t *tran) getSchema(table string) *meta.Schema {
	if ts := t.meta.GetRoSchema(table); ts != nil {
		return ts
	}
	panic("nonexistent table: " + table)
}

func (t *UpdateTran) getRwInfo(table string) *meta.Info {
	if ti := t.meta.GetRwInfo(table); ti != nil {
		return ti
	}
	panic("nonexistent table: " + table)
}

func (t *tran) GetAllInfo() []*meta.Info {
	return slices.AppendSeq(make([]*meta.Info, 0, 32), t.meta.Infos())
}

func (t *tran) Infos() iter.Seq[*meta.Info] {
	return t.meta.Infos()
}

func (t *tran) Schemas() iter.Seq[*meta.Schema] {
	return t.meta.Tables()
}

func (t *tran) Views() iter.Seq2[string, string] {
	return t.meta.Views()
}

func (t *tran) GetView(name string) string {
	return t.meta.GetView(name)
}

func (t *tran) GetStore() *stor.Stor {
	return t.db.Store
}

func (t *tran) BusyAdd(col string, weight int) {
	t.db.BusyAdd(col, weight)
}

func (t *tran) BusyAddScan(table string, index, cost int) {
	t.db.busyAddScan(table, index, cost)
}

func (t *tran) Stats() stats.Stats {
	return t.db.Stats()
}

//-------------------------------------------------------------------

type ReadTran struct {
	tran
	num  int
	asof int64
	off  uint64
}

var nextReadTran atomic.Int32

func (db *Database) NewReadTran(perms *core.Perms) *ReadTran {
	state := db.GetState()
	return &ReadTran{db: db, perms: perms, meta: state.Meta,
		num: int(nextReadTran.Add(2))} // even
}

func (t *ReadTran) String() string {
	return "rt" + strconv.Itoa(t.num)
}

func (t *ReadTran) Num() int {
	return t.num
}

func (t *ReadTran) GetIndex(table string, cols []string) *index.Overlay {
	ts := t.meta.GetRoSchema(table)
	if ts == nil {
		return nil
	}
	for i, ix := range ts.Indexes {
		if slices.Equal(cols, ix.Columns) {
			return t.GetIndexI(table, i)
		}
	}
	return nil
}

func (t *ReadTran) GetIndexI(table string, iIndex int) *index.Overlay {
	ti := t.meta.GetRoInfo(table)
	if ti == nil {
		return nil
	}
	return ti.Indexes[iIndex]
}

func (t *ReadTran) GetRecord(off uint64) core.Record {
	buf := t.db.Store.Data(off)
	size := core.RecLen(buf)
	return core.Record(hacks.BStoS(buf[:size]))
}

func (t *ReadTran) ColToFld(table, col string) int {
	ts := t.meta.GetRoSchema(table)
	return slices.Index(ts.Columns, col)
}

func (t *ReadTran) RangeFrac(table string, iIndex int, org, end string) float64 {
	if st := getSchemaTable(table); st != nil {
		return st.rangeFrac(t, iIndex, org, end)
	}
	info := t.meta.GetRoInfo(table)
	idx := info.Indexes[iIndex]
	return idx.RangeFrac(org, end, info.Nrows, info.BtreeNrows)
}

// Lookup returns the Record for a key, or "" if not found
func (t *ReadTran) Lookup(table string, iIndex int, key string) core.Record {
	if st := getSchemaTable(table); st != nil {
		return st.lookup(t, iIndex, key)
	}
	idx := t.meta.GetRoInfo(table).Indexes[iIndex]
	off := idx.Lookup(key)
	if off == 0 {
		return ""
	}
	return t.GetRecord(off)
}

// IndexIter returns an IndexIter:
// SimpleIter if there is only a btree (no layers), otherwise a read-only OverIter.
//
// The iterator can only be used with this transaction.
// Next and Prev will panic if they are passed a different transaction,
// even after Rewind. To iterate across transactions (i.e. cursors)
// use index.NewOverIter
func (t *ReadTran) IndexIter(table string, iIndex int) index.IndexIter {
	t.CheckPerm(table, core.PermRead)
	if st := getSchemaTable(table); st != nil {
		return st.indexIter(t, iIndex)
	}
	ti := t.meta.GetRoInfo(table)
	if ti == nil {
		panic("nonexistent table: " + table)
	}
	ov := ti.Indexes[iIndex]
	if si := index.NewSimpleIter(t, ov); si != nil {
		return si
	}
	return index.NewReadOverIter(t, table, iIndex)
}

func (t *ReadTran) ReadRange(string, int, index.Key, index.Key) {
	// Read transactions don't need to track reads.
	// See UpdateTran ReadRange.
}

func (t *ReadTran) Output(*core.Thread, string, core.Record) {
	panic("can't output to read-only transaction")
}

func (t *ReadTran) Delete(*core.Thread, string, uint64) {
	panic("can't delete from read-only transaction")
}

func (t *ReadTran) Update(*core.Thread, string, uint64, core.Record) uint64 {
	panic("can't update from read-only transaction")
}

func (t *ReadTran) ReadCount() int {
	return 0
}

func (t *ReadTran) WriteCount() int {
	return 0
}

func (t *ReadTran) Asof(asof int64) int64 {
	var state *DbState
	switch asof {
	case 0:
		return t.asof
	case -1:
		state = PrevState(t.db.Store, t.off)
	case 1:
		state = NextState(t.db.Store, t.off)
	default:
		if asof >= time.Now().UnixMilli() {
			// Future date - return current state without caching
			state = t.db.GetState()
		} else {
			state = StateAsof(t.db.Store, asof)
		}
	}
	if state == nil {
		return 0
	}
	t.meta = state.Meta
	t.scache = nil // schema may have changed, re-resolve on next access
	t.noSchemaCache = true
	t.asof = state.Asof
	t.off = state.Off
	return t.asof
}

func (t *ReadTran) MakeLess(is *ixkey.Spec) func(x, y uint64) bool {
	return MakeLess(t.db.Store, is)
}

func (t *ReadTran) Complete() string {
	return ""
}

func (t *ReadTran) Abort() string {
	return ""
}

//-------------------------------------------------------------------

type UpdateTran struct {
	ct *CkTran
	ReadTran
	writeCount int
}

func (db *Database) NewUpdateTran(perms *core.Perms) *UpdateTran {
	db.ckOpen()
	ct := db.ck.StartTran()
	if ct == nil {
		return nil
	}
	meta := ct.state.Meta.Mutable()
	return &UpdateTran{ct: ct, db: db, perms: perms, meta: meta}
}

func (t *UpdateTran) String() string {
	return t.ct.String()
}

func (t *UpdateTran) Num() int {
	return t.ct.start
}

func (t *UpdateTran) ReadCount() int {
	// read count is tracked by checker
	// so it knows about range consolidation
	return t.db.ck.ReadCount(t.ct)
}

func (t *UpdateTran) WriteCount() int {
	return t.writeCount
}

func (t *UpdateTran) Asof(asof int64) int64 {
	panic("Asof cannot be used on update transactions")
}

// Complete returns "" on success, otherwise an error
func (t *UpdateTran) Complete() string {
	if !t.db.ck.Commit(t) {
		return t.ct.failure.Load()
	}
	return ""
}

// Commit is used by tests. It panics on error.
func (t *UpdateTran) Commit() {
	t.ck(t.db.ck.Commit(t))
}

// commit is internal, called by checkco (to serialize)
func (t *UpdateTran) commit() int {
	t.db.UpdateState(func(state *DbState) {
		state.Meta = t.meta.LayeredOnto(state.Meta)
	})
	return t.num()
}

// Abort returns "" if it succeeds or if the transaction was already aborted.
func (t *UpdateTran) Abort() string {
	if !t.db.ck.Abort(t.ct, "aborted") {
		return "abort failed"
	}
	return ""
}

func (t *UpdateTran) num() int {
	return t.ct.start
}

// Lookup returns the Record for a key, or "" if not found
func (t *UpdateTran) Lookup(table string, iIndex int, key string) core.Record {
	if st := getSchemaTable(table); st != nil {
		return st.lookup(&t.ReadTran, iIndex, key)
	}
	t.Read(table, iIndex, key, key)
	return t.ReadTran.Lookup(table, iIndex, key)
}

// IndexIter on UpdateTran returns an OverIter
// except for schema tables which have no overlays to track.
func (t *UpdateTran) IndexIter(table string, iIndex int) index.IndexIter {
	t.CheckPerm(table, core.PermRead)
	if st := getSchemaTable(table); st != nil {
		return st.indexIter(&t.ReadTran, iIndex)
	}
	return index.NewOverIter(table, iIndex)
}

// Read adds a transaction read event to the checker
func (t *UpdateTran) Read(table string, iIndex int, from, to string) {
	t.ck(t.db.ck.Read(t.ct, table, iIndex, from, to))
}

// ReadRange is the same as Read, but for keys that may be split
func (t *UpdateTran) ReadRange(table string, iIndex int, from, to index.Key) {
	t.ck(t.db.ck.ReadRange(t.ct, table, iIndex, from, to))
}

const writeMax = 10000

func (t *UpdateTran) write() {
	if t.writeCount++; t.writeCount >= writeMax {
		t.Abort()
		panic("too many writes (output, update, or delete) in one transaction")
	}
}

func (t *UpdateTran) Output(th *core.Thread, table string, rec core.Record) {
	if IsSchemaTable(table) {
		panic("can't output to schema table")
	}
	t.CheckPerm(table, core.PermWrite)
	if t.db.corrupted.Load() {
		return // prevent appending to database
	}
	trace.Dbms.Println("tran Output", table)
	t.write()
	ts := t.getSchema(table)
	ti := t.tran.GetInfo(table) // readonly
	rec = rec.Truncate(len(ts.Columns))
	n := rec.Len()
	off, buf := t.db.Store.Alloc(n + cksum.Len)
	copy(buf, rec[:n])
	cksum.Update(buf)
	keys := make([]string, len(ts.Indexes))
	for i := range ts.Indexes {
		ix := ts.Indexes[i]
		keys[i] = ix.Ixspec.Key(rec)
		if ix.Mode == 'k' && len(ix.Columns) == 0 {
			if ti.Nrows > 0 {
				panic(fmt.Sprint("duplicate key: () in ", table))
			}
			t.Read(table, i, "", "")
		} else {
			t.dupOutputBlock(table, i, ix, ti.Indexes[i], rec, keys[i])
		}
		t.fkeyOutputBlock(ts, i, rec)
	}
	t.ck(t.db.ck.Output(t.ct, table, keys))
	func() {
		defer func() {
			if e := recover(); e != nil {
				t.Abort()
				panic(e)
			}
		}()
		ti = t.getRwInfo(table)
		for i := range ts.Indexes {
			ti.Indexes[i].Insert(keys[i], off)
		}
	}()
	ti.Nrows++
	ti.Size += n
	t.db.CallTrigger(th, t, table, "", rec)
}

func (t *UpdateTran) dupOutputBlock(table string, iIndex int, ix schema.Index,
	ov *index.Overlay, rec core.Record, key string) {
	if needsDupCheck(ix, rec) {
		if ov.Lookup(key) != 0 {
			panic(fmt.Sprint("duplicate key: ",
				str.Join(",", ix.Columns), " in ", table))
		}
		t.Read(table, iIndex, key, key)
	}
}

func needsDupCheck(ix schema.Index, rec core.Record) bool {
	if ix.Primary {
		return true
	}
	if ix.Mode == 'u' && !uniqueIndexEmpty(rec, ix.Ixspec) {
		return true
	}
	return false
}

func uniqueIndexEmpty(rec core.Record, is ixkey.Spec) bool {
	for _, f := range is.Fields {
		if rec.GetRaw(f) != "" {
			return false
		}
	}
	return true
}

func (t *UpdateTran) fkeyOutputBlock(ts *meta.Schema, i int, rec core.Record) {
	ix := &ts.Indexes[i]
	fk := ix.Fk
	if fk.Table != "" {
		key := ix.Ixspec.Trunc(len(fk.Columns)).Key(rec)
		if key != "" && !t.fkeyOutputExists(fk.Table, fk.IIndex, key) {
			panic("output blocked by foreign key: " +
				fk.Table + " " + ix.String())
		}
	}
}

func (t *UpdateTran) fkeyOutputExists(table string, iIndex int, key string) bool {
	t.Read(table, iIndex, key, key)
	return t.ReadTran.fkeyOutputExists(table, iIndex, key)
}

// fkeyOutputExists on ReadTran is used by Database buildIndexes
func (t *ReadTran) fkeyOutputExists(table string, iIndex int, key string) bool {
	idx := t.meta.GetRoInfo(table).Indexes[iIndex]
	return idx.Lookup(key) != 0
}

func (t *UpdateTran) Delete(th *core.Thread, table string, off uint64) {
	t.CheckPerm(table, core.PermWrite)
	t.delete(th, table, off)
}

func (t *UpdateTran) delete(th *core.Thread, table string, off uint64) {
	trace.Dbms.Println("tran Delete", table, off)
	t.write()
	ts := t.getSchema(table)
	rec := t.GetRecord(off)
	n := rec.Len()
	keys := make([]string, len(ts.Indexes))
	for i := range ts.Indexes {
		is := ts.Indexes[i].Ixspec
		keys[i] = is.Key(rec)
		t.fkeyDeleteBlock(ts, i, keys[i])
	}
	t.ck(t.db.ck.Delete(t.ct, table, off, keys))
	func() {
		defer func() {
			if e := recover(); e != nil {
				t.Abort()
				panic(e)
			}
		}()
		ti := t.getRwInfo(table)
		for i := range ts.Indexes {
			t.fkeyDeleteCascade(th, ts, i, keys[i])
		}
		for i := range ts.Indexes {
			prevoff := ti.Indexes[i].Delete(keys[i], off)
			if prevoff != 0 && prevoff != off {
				panic("update & delete on same record")
			}
		}
		assert.That(ti.Nrows > 0)
		ti.Nrows--
		assert.That(ti.Size >= n)
		ti.Size -= n
	}()
	t.db.CallTrigger(th, t, table, rec, "")
}

func (t *UpdateTran) fkeyDeleteBlock(ts *meta.Schema, i int, key string) {
	if key == "" {
		return
	}
	ix := &ts.Indexes[i]
	encoded := ix.Ixspec.Encodes()
	encKey := ""
	fkToHere := ix.FkToHere
	for j := range fkToHere {
		fkth := &fkToHere[j]
		fkis := t.meta.GetRoSchema(fkth.Table).Indexes[fkth.IIndex].Ixspec
		fkey := key
		if !encoded && fkis.Encodes() {
			if encKey == "" {
				encKey = ixkey.Encode(key)
			}
			fkey = encKey
		}
		if fkth.Mode == schema.Block &&
			t.fkeyDeleteExists(fkth, fkey, len(ix.Columns)) {
			panic("delete blocked by foreign key: " +
				fkth.Table + " " + str.Join("(,)", fkth.Columns))
		}
	}
}

func (t *UpdateTran) fkeyDeleteExists(fkth *schema.Fkey, key string, kn int) bool {
	end := rangeEnd(key, kn)
	iter := index.NewOverIter(fkth.Table, fkth.IIndex)
	iter.Range(index.Range{Org: key, End: end})
	iter.Next(fkeyTran{t})
	if !iter.Eof() {
		end, _ = iter.Cur()
	}
	t.Read(fkth.Table, fkth.IIndex, key, end)
	return !iter.Eof()
}

// rangeEnd returns the end of the range for a key.
// Naively, you can just append a separator and Max.
// But that isn't correct if key doesn't have the correct (n) number of fields.
// WARNING: key must be encoded
func rangeEnd(key string, n int) string {
	assert.That(n > 0)
	sep := ixkey.Sep()
	pos := 0
	for n > 0 {
		i := ixkey.NextSep(key, pos)
		if i == -1 {
			break
		}
		pos = i + len(sep)
		n--
	}
	if n == 0 {
		key = key[:pos]
	}
	return key + strings.Repeat(sep, n) + ixkey.Max
}

func (t *UpdateTran) fkeyDeleteCascade(th *core.Thread, ts *meta.Schema, i int, key string) {
	if key == "" {
		return
	}
	ix := ts.Indexes[i]
	encoded := ix.Ixspec.Encodes()
	fkToHere := ix.FkToHere
	for j := range fkToHere {
		fkth := &fkToHere[j]
		if fkth.Mode&schema.CascadeDeletes != 0 {
			iter := t.cascadeRange(fkth, encoded, key, len(ix.Columns))
			ft := fkeyTran{t}
			for iter.Next(ft); !iter.Eof(); iter.Next(ft) {
				t.delete(th, fkth.Table, iter.CurOff())
			}
		}
	}
}

func (t *UpdateTran) cascadeRange(fk *schema.Fkey, encoded bool, key string, kn int) *index.OverIter {
	fkis := t.meta.GetRoSchema(fk.Table).Indexes[fk.IIndex].Ixspec
	if !encoded && fkis.Encodes() {
		key = ixkey.Encode(key)
	}
	end := rangeEnd(key, kn)
	t.Read(fk.Table, fk.IIndex, key, end)
	iter := index.NewOverIter(fk.Table, fk.IIndex)
	iter.Range(index.Range{Org: key, End: end})
	return iter
}

type fkeyTran struct {
	*UpdateTran
}

func (fkeyTran) ReadRange(string, int, index.Key, index.Key) {
}

func (t *UpdateTran) Update(th *core.Thread, table string, oldoff uint64, newrec core.Record) uint64 {
	t.CheckPerm(table, core.PermWrite)
	t.write()
	return t.update(th, table, oldoff, newrec, true)
}

func (t *UpdateTran) update(th *core.Thread, table string, oldoff uint64, newrec core.Record,
	block bool) uint64 {
	if t.db.corrupted.Load() {
		return oldoff // prevent appending to database
	}
	ts := t.getSchema(table)
	newrec = newrec.Truncate(len(ts.Columns))
	n := newrec.Len()
	newrec = newrec[:n]
	oldrec := t.GetRecord(oldoff)
	if newrec == oldrec {
		// in order to update we must already have read the record
		// so we should already have sent a read to the checker
		return oldoff
	}
	newoff, buf := t.db.Store.Alloc(n + cksum.Len)
	copy(buf, newrec)
	cksum.Update(buf)
	ti := t.tran.GetInfo(table) // read-only
	oldkeys := make([]string, len(ts.Indexes))
	newkeys := make([]string, len(ts.Indexes))
	for i := range ts.Indexes {
		ix := ts.Indexes[i]
		is := ix.Ixspec
		oldkeys[i] = is.Key(oldrec)
		newkeys[i] = is.Key(newrec)
		if oldkeys[i] != newkeys[i] {
			t.dupOutputBlock(table, i, ix, ti.Indexes[i], newrec, newkeys[i])
			t.fkeyDeleteBlock(ts, i, oldkeys[i])
			if block {
				t.fkeyOutputBlock(ts, i, newrec)
			}
		}
	}
	t.ck(t.db.ck.Update(t.ct, table, oldoff, oldkeys, newkeys))
	ti = t.getRwInfo(table)
	d := len(newrec) - len(oldrec)
	assert.That(ti.Size+d > 0)
	ti.Size = ti.Size + d
	func() {
		defer func() {
			if e := recover(); e != nil {
				t.Abort()
				panic(e)
			}
		}()
		for i := range ts.Indexes {
			if oldkeys[i] != newkeys[i] {
				t.fkeyUpdateCascade(th, ts, i, newrec, oldkeys[i])
			}
		}
		for i := range ts.Indexes {
			ix := ti.Indexes[i]
			if oldkeys[i] == newkeys[i] {
				prevoff := ix.Update(oldkeys[i], newoff)
				if prevoff != 0 && prevoff != oldoff {
					panic("update & update on same record")
				}
			} else {
				ix.Delete(oldkeys[i], oldoff)
				ix.Insert(newkeys[i], newoff)
			}
		}
	}()
	t.db.CallTrigger(th, t, table, oldrec, newrec)
	return newoff
}

func (t *UpdateTran) fkeyUpdateCascade(th *core.Thread, ts *meta.Schema, i int,
	rec core.Record, key string) { // rec is old, key is new
	ix := ts.Indexes[i]
	ixcols := ix.Columns
	encoded := ix.Ixspec.Encodes()
	fkToHere := ix.FkToHere
	for i := range fkToHere {
		fkth := &fkToHere[i]
		if fkth.Mode&schema.CascadeUpdates == 0 {
			continue
		}
		ts2 := t.GetSchema(fkth.Table)
		ixcols2 := fkth.Columns
		iter := t.cascadeRange(fkth, encoded, key, len(ixcols))
		ft := fkeyTran{t}
		for iter.Next(ft); !iter.Eof(); iter.Next(ft) {
			off := iter.CurOff()
			oldrec := t.GetRecord(off)
			rb := core.RecordBuilder{}
			for i, col2 := range ts2.Columns {
				if j := slices.Index(ixcols2, col2); j != -1 && j < len(ixcols) {
					// col2 is part of the foreign key
					col := ixcols[j]
					k := slices.Index(ts.Columns, col)
					rb.AddRaw(rec.GetRaw(k))
				} else {
					// Column is in foreign key but not in referenced columns - shouldn't happen
					rb.AddRaw(oldrec.GetRaw(i))
				}
			}
			newrec := rb.Trim().Build()
			t.update(th, fkth.Table, off, newrec, false) // no output block
		}
	}
}

func (t *UpdateTran) ck(result bool) {
	if !result {
		failure := t.ct.failure.Load()
		if failure == "" {
			panic("transaction already ended")
		}
		panic("transaction aborted: " + failure)
	}
}
