// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package main

import (
	"cmp"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19"
	"github.com/apmckinlay/gsuneido/db19/index/btree"
	"github.com/apmckinlay/gsuneido/db19/index/ixkey"
	"github.com/apmckinlay/gsuneido/db19/meta"
	"github.com/apmckinlay/gsuneido/db19/meta/schema"
	"github.com/apmckinlay/gsuneido/util/hacks"
)

// This file is the framework that walks the database.
// Each statistic is a Visitor in its own file (stat_*.go)
// that registers itself with Register in an init function.

// Visitor gathers one statistic.
// Embed Base to get no-op versions of the methods a visitor doesn't need.
//
// For each table (with indexes) VisitTable is called first,
// then for each index, VisitNode for each btree node
// and, for each leaf node, VisitIndexKey for each key (in key order).
// VisitRecord is called for each record, in the order of the first index,
// right after VisitIndexKey for that record's key.
// When sampling (-sample n), only every n'th key and record are visited,
// nodes are always all visited.
// Results is called at the end to print the results.
type Visitor interface {
	VisitTable(t *Table)
	VisitNode(t *Table, ix *Index, nd btree.Node)
	VisitIndexKey(t *Table, ix *Index, key string, off uint64)
	VisitRecord(t *Table, rec *Record)
	Results(w io.Writer, db *Db)
}

// Base provides no-op Visitor methods, to embed in visitors
type Base struct{}

func (Base) VisitTable(*Table)                            {}
func (Base) VisitNode(*Table, *Index, btree.Node)         {}
func (Base) VisitIndexKey(*Table, *Index, string, uint64) {}
func (Base) VisitRecord(*Table, *Record)                  {}

type registered struct {
	name  string
	order int
	v     Visitor
}

var registry []registered

// Register adds a visitor. order determines the order of the results,
// name is used to select statistics with -stats
func Register(name string, order int, v Visitor) {
	for _, r := range registry {
		if r.name == name {
			panic("duplicate dbstats visitor " + name)
		}
	}
	registry = append(registry, registered{name: name, order: order, v: v})
	slices.SortStableFunc(registry, func(a, b registered) int {
		return cmp.Compare(a.order, b.order)
	})
}

// selectVisitors returns the visitors named in the comma separated list,
// or all of them if the list is empty
func selectVisitors(list string) ([]Visitor, error) {
	var vs []Visitor
	if list == "" {
		for _, r := range registry {
			vs = append(vs, r.v)
		}
		return vs, nil
	}
	names := strings.Split(list, ",")
	for _, r := range registry {
		if i := slices.Index(names, r.name); i >= 0 {
			vs = append(vs, r.v)
			names = slices.Delete(names, i, i+1)
		}
	}
	if len(names) > 0 {
		return nil, fmt.Errorf("unknown stats: %s (valid: %s)",
			strings.Join(names, ","), strings.Join(statNames(), ","))
	}
	return vs, nil
}

func statNames() []string {
	var names []string
	for _, r := range registry {
		names = append(names, r.name)
	}
	return names
}

// Db is the information about the database that is given to Results
type Db struct {
	File      string
	FileSize  uint64
	NewFormat bool // gsndo005 pack and index key formats
	Sample    int  // every n'th key and record is visited
	Totals
}

// Totals are gathered by the framework for all the visitors to use.
// Record and key figures are for the sampled records and keys,
// use Scale to compare them to btree bytes, which are not sampled.
type Totals struct {
	Ntables    int
	Nrecs      int // records visited
	Stored     int // their bytes as stored (may include deleted columns)
	Compacted  int // their bytes after compaction (without deleted columns)
	Nfields    int // their fields after compaction
	Nkeys      int // index keys visited (all indexes)
	KeyBytes   int // their bytes
	BtreeBytes int // index btree node bytes (all nodes, all indexes)
	LeafBytes  int // index btree leaf node bytes
	Nleaves    int
}

// Scale returns a sampled figure scaled to the whole database
func (db *Db) Scale(n int) int {
	return n * db.Sample
}

// Table is a table being visited
type Table struct {
	*meta.Schema
	Info    *meta.Info
	Indexes []*Index
	indexed map[string]bool
}

// IsIndexed returns whether a column is in any of the table's indexes
func (t *Table) IsIndexed(col string) bool {
	return t.indexed[col]
}

// Index is an index being visited
type Index struct {
	*schema.Index
	// Num is the position of the index in the table, 0 is the first
	Num int
	// Encodes is whether its keys are encoded composite keys (see ixkey)
	Encodes bool
}

// Record is a record being visited
type Record struct {
	core.Record // as stored
	Off         uint64
	// Fields are the raw (packed) field values as they would be
	// after compaction, i.e. without deleted columns
	Fields []string
	// Cols are the column names of Fields,
	// "" for fields past the end of the schema columns
	Cols []string
	// Data is the total length of Fields
	Data int
}

// Size returns the record size after compaction (header plus Data)
func (r *Record) Size() int {
	return recSize(len(r.Fields), r.Data)
}

// recSize is the size of a record with nfields fields of datasize bytes
// (the same as core tblength)
func recSize(nfields, datasize int) int {
	if nfields == 0 {
		return 1
	}
	length := 2 + (1 + nfields) + datasize
	if length < 0x100 {
		return length
	}
	length = 2 + 2*(1+nfields) + datasize
	if length < 0x10000 {
		return length
	}
	return 2 + 4*(1+nfields) + datasize
}

// walker -----------------------------------------------------------

type walker struct {
	db       *db19.Database
	visitors []Visitor
	sample   int
	n        int // keys seen in the current index, for sampling
	key      []byte
	rec      Record
	Totals
	prog progress
}

// walk visits the whole database (the persisted state)
func walk(db *db19.Database, visitors []Visitor, sample int, showProgress bool) *Db {
	w := &walker{db: db, visitors: visitors, sample: max(1, sample)}
	w.prog.show = showProgress
	dbNewFormat = db.NewFormat()
	state := db.GetState()
	for sc := range state.Meta.Tables() {
		if info := state.Meta.GetRoInfo(sc.Table); info != nil {
			w.prog.total += info.Nrows * len(info.Indexes)
		}
	}
	for sc := range state.Meta.Tables() {
		w.table(sc, state.Meta.GetRoInfo(sc.Table))
	}
	w.prog.done()
	return &Db{FileSize: db.Store.Size(), NewFormat: db.NewFormat(),
		Sample: w.sample, Totals: w.Totals}
}

func (w *walker) table(sc *meta.Schema, info *meta.Info) {
	if info == nil || len(sc.Indexes) == 0 {
		return
	}
	w.Ntables++
	t := &Table{Schema: sc, Info: info, indexed: map[string]bool{}}
	for i := range sc.Indexes {
		ix := &sc.Indexes[i]
		for _, c := range ix.Columns {
			t.indexed[strings.TrimSuffix(c, "_lower!")] = true
		}
		t.Indexes = append(t.Indexes,
			&Index{Index: ix, Num: i, Encodes: ix.Ixspec.Encodes()})
	}
	for _, v := range w.visitors {
		v.VisitTable(t)
	}
	for i, ov := range info.Indexes {
		if i >= len(t.Indexes) {
			break
		}
		ix := t.Indexes[i]
		w.n = 0
		ov.BtreeWalk(func(nd btree.Node) {
			w.node(t, ix, nd)
		})
	}
}

func (w *walker) node(t *Table, ix *Index, nd btree.Node) {
	w.BtreeBytes += nd.Size()
	for _, v := range w.visitors {
		v.VisitNode(t, ix, nd)
	}
	if !nd.IsLeaf() {
		return
	}
	w.Nleaves++
	w.LeafBytes += nd.Size()
	for i := range nd.Nkeys() {
		w.prog.tick(t.Table)
		w.n++
		if w.n%w.sample != 0 {
			continue
		}
		w.key = nd.AppendKey(w.key[:0], i)
		key := hacks.BStoS(w.key) // only valid during the visit
		off := nd.Offset(i)
		w.Nkeys++
		w.KeyBytes += len(key)
		keySeq++
		for _, v := range w.visitors {
			v.VisitIndexKey(t, ix, key, off)
		}
		if ix.Num == 0 {
			w.record(t, off)
		}
	}
}

func (w *walker) record(t *Table, off uint64) {
	rec := db19.OffToRec(w.db.Store, off)
	r := &w.rec
	r.Record = rec
	r.Off = off
	r.Fields = r.Fields[:0]
	r.Cols = r.Cols[:0]
	r.Data = 0
	for i := range rec.Count() {
		col := ""
		if i < len(t.Columns) {
			col = t.Columns[i]
		}
		if col == "-" {
			continue // deleted, removed by compaction
		}
		f := rec.GetRaw(i)
		r.Fields = append(r.Fields, f)
		r.Cols = append(r.Cols, col)
		r.Data += len(f)
	}
	w.Nrecs++
	w.Stored += len(rec)
	w.Compacted += r.Size()
	w.Nfields += len(r.Fields)
	for _, v := range w.visitors {
		v.VisitRecord(t, r)
	}
}

// progress shows the percentage of index entries walked so far on stderr,
// so large databases don't look stuck
type progress struct {
	show  bool
	total int // index entries in all tables, from the table info
	n     int
	last  time.Time
	shown bool
}

func (p *progress) tick(table string) {
	p.n++
	if !p.show || p.total == 0 || p.n%4096 != 0 {
		return
	}
	if now := time.Now(); now.Sub(p.last) >= 250*time.Millisecond {
		p.last = now
		pct := min(100, 100*p.n/p.total)
		fmt.Fprintf(os.Stderr, "\r%3d%% %-40.40s", pct, table)
		p.shown = true
	}
}

func (p *progress) done() {
	if p.shown {
		fmt.Fprintf(os.Stderr, "\r%-45s\r", "")
	}
}

// keySeq identifies the current key, for KeyParts
var keySeq int

var partsCache struct {
	seq   int
	parts []string
	one   [1]string
}

// KeyParts returns the decoded fields of a key passed to VisitIndexKey,
// a single field for an index that doesn't encode its keys.
// It is cached so visitors can share the work of decoding.
// The result is only valid during the visit.
func KeyParts(ix *Index, key string) []string {
	if !ix.Encodes {
		partsCache.one[0] = key
		return partsCache.one[:]
	}
	if partsCache.seq != keySeq || partsCache.parts == nil {
		partsCache.seq = keySeq
		partsCache.parts = decodeKey(partsCache.parts[:0], key)
	}
	return partsCache.parts
}

// decodeKey appends the fields of an encoded key to dst.
// It is the same as ixkey.Decode but only allocates to unescape zero bytes.
func decodeKey(dst []string, key string) []string {
	if key == "" {
		return dst
	}
	sep := len(ixkey.Sep())
	esc := "\x00\x01"
	if sep == 1 {
		esc = "\x00\xff"
	}
	for i := 0; ; {
		j := ixkey.NextSep(key, i)
		end := j
		if j == -1 {
			end = len(key)
		}
		p := key[i:end]
		if strings.IndexByte(p, 0) != -1 {
			p = strings.ReplaceAll(p, esc, "\x00")
		}
		dst = append(dst, p)
		if j == -1 {
			return dst
		}
		i = j + sep
	}
}
