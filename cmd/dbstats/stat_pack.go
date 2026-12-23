// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package main

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/apmckinlay/gsuneido/core"
)

// packStat compares the old (gsndo004) and new (gsndo005) pack and
// index key formats, for records (after compaction) and index keys.
// It works on a database in either format.
// In the old format it estimates what converting would save,
// in the new format what converting did save.
type packStat struct {
	Base
	ran bool
	t   *packTally // current table
	packTally
	tables []*packTally

	nstrs   int // non-empty strings
	nescape int // strings that need an escape byte in the new format
	nfalse  int

	nkeys     int
	keysOld   int // key bytes in the old format
	keysNew   int // key bytes in the new format
	leadSaved int // part of keysOld-keysNew from the first field of a key
	badKeys   int // keys whose size in their own format didn't match
}

type packTally struct {
	table   string
	recsOld int // record bytes in the old format
	recsNew int // record bytes in the new format
}

var thePackStat = &packStat{}

func init() {
	Register("pack", 10, thePackStat)
}

func (ps *packStat) VisitTable(t *Table) {
	ps.ran = true
	ps.t = &packTally{table: t.Table}
	ps.tables = append(ps.tables, ps.t)
}

func (ps *packStat) VisitRecord(_ *Table, r *Record) {
	old, new := 0, 0
	for _, f := range r.Fields {
		o, n := packSizes(f)
		old += o
		new += n
		if f != "" && core.PackedIsStr(f) {
			ps.nstrs++
			if s := core.PackedStr(f); s != "" && needsEscape[s[0]] {
				ps.nescape++
			}
		} else if f == packedFalseOld || f == packedFalseNew {
			ps.nfalse++
		}
	}
	ps.t.recsOld += recSize(len(r.Fields), old)
	ps.t.recsNew += recSize(len(r.Fields), new)
}

func (ps *packStat) VisitIndexKey(_ *Table, ix *Index, key string, _ uint64) {
	ps.nkeys++
	parts := KeyParts(ix, key)
	old, new := 0, 0
	if !ix.Encodes {
		old, new = packSizes(key)
	} else {
		for i, p := range parts {
			o, n := keyPartSizes(p)
			old += o
			new += n
			if i == 0 {
				ps.leadSaved += o - n
			}
		}
		if len(parts) > 1 {
			old += 2 * (len(parts) - 1) // separators
			new += len(parts) - 1
		}
	}
	if !ix.Encodes {
		ps.leadSaved += old - new
	}
	if (dbNewFormat && new != len(key)) || (!dbNewFormat && old != len(key)) {
		ps.badKeys++
	}
	ps.keysOld += old
	ps.keysNew += new
}

// keySaved returns the index key saving excluding the first field
// (see the note in Results)
func (ps *packStat) keySaved() int {
	return ps.keysOld - ps.leadSaved - ps.keysNew
}

func (ps *packStat) Results(w io.Writer, db *Db) {
	for _, t := range ps.tables {
		ps.recsOld += t.recsOld
		ps.recsNew += t.recsNew
	}
	section(w, "Pack format (new gsndo005 vs old gsndo004)")
	if db.NewFormat {
		fmt.Fprintln(w, "  (this database is in the new format, so this is what it saved)")
	}
	fmt.Fprintln(w, "  Records (after compaction)")
	fmt.Fprintf(w, "  old format %s, new format %s\n", mb(ps.recsOld), mb(ps.recsNew))
	line(w, "new pack format", ps.recsOld, ps.recsNew)
	fmt.Fprintf(w, "  fields %d, non-empty strings %d (%s), needing an escape %d, false %d\n",
		db.Nfields, ps.nstrs, pct(ps.nstrs, db.Nfields), ps.nescape, ps.nfalse)
	fmt.Fprintln(w, "  Index keys (pack format and key separators)")
	fmt.Fprintf(w, "  keys %d, old format %s, new format %s\n",
		ps.nkeys, mb(ps.keysOld), mb(ps.keysNew))
	line(w, "all fields", ps.keysOld, ps.keysNew)
	line(w, "excluding first field", ps.keysOld-ps.leadSaved, ps.keysNew)
	fmt.Fprintln(w, "  (btree nodes share a common prefix, which usually includes")
	fmt.Fprintln(w, "  the first field's tag, so the second figure is the better estimate)")
	saved := db.Scale(ps.recsOld - ps.recsNew + ps.keySaved())
	all := db.Scale(ps.recsOld) + db.BtreeBytes
	if db.NewFormat {
		all += db.Scale(ps.keySaved())
	}
	fmt.Fprintln(w, "  Overall (old format records after compaction plus index btrees)")
	fmt.Fprintf(w, "  size %s\n", mb(all))
	line(w, "new pack format", all, all-saved)
	if ps.badKeys > 0 {
		fmt.Fprintln(w, "  WARNING:", ps.badKeys, "keys did not match their computed size")
	}

	slices.SortFunc(ps.tables, func(a, b *packTally) int {
		return cmp.Compare(b.recsOld-b.recsNew, a.recsOld-a.recsNew)
	})
	fmt.Fprintln(w, "  Tables saving most (records after compaction)")
	fmt.Fprintf(w, "    %-30s %10s %10s %7s\n", "table", "old format", "saves", "")
	for _, t := range ps.tables[:min(20, len(ps.tables))] {
		if t.recsOld == t.recsNew {
			break
		}
		fmt.Fprintf(w, "    %-30s %10s %10s %7s\n", t.table, mb(t.recsOld),
			mb(t.recsOld-t.recsNew), pct(t.recsOld-t.recsNew, t.recsOld))
	}
}

// format helpers ---------------------------------------------------

// dbNewFormat is whether the database is in the new format (set by walk).
// db19.OpenDb sets the matching ixkey format for decoding keys.
var dbNewFormat bool

var packedFalseOld = core.ConvertPackFormat(core.PackBool(false), false)
var packedFalseNew = core.ConvertPackFormat(core.PackBool(false), true)

// needsEscape is whether a string with this first byte
// needs an escape byte in the new format
var needsEscape = func() (esc [256]bool) {
	oldTag := core.ConvertPackFormat(core.PackStr("x"), false)[:1]
	for c := range 256 {
		p := core.ConvertPackFormat(oldTag+string([]byte{byte(c)}), true)
		esc[c] = len(p) == 2
	}
	return
}()

// packSizes returns the size of a packed value in the old and new formats,
// avoiding conversion for the common cases
func packSizes(p string) (old, new int) {
	if p == "" {
		return 0, 0
	}
	if core.PackedIsStr(p) {
		s := core.PackedStr(p)
		if s == "" { // non-canonical, e.g. from the stats table
			return 1, 1
		}
		new = len(s)
		if needsEscape[s[0]] {
			new++
		}
		return 1 + len(s), new
	}
	if core.PackedIsDate(p) || core.PackedIsObject(p) {
		return len(core.ConvertPackFormat(p, false)),
			len(core.ConvertPackFormat(p, true))
	}
	// booleans, numbers, and forward references only change their tag
	return len(p), len(p)
}

// keyPartSizes is like packSizes but for a field of an encoded key,
// where each zero byte takes two bytes
func keyPartSizes(p string) (old, new int) {
	if p == "" {
		return 0, 0
	}
	if core.PackedIsStr(p) {
		old, new = packSizes(p)
		z := strings.Count(core.PackedStr(p), "\x00")
		return old + z, new + z
	}
	po := core.ConvertPackFormat(p, false)
	pn := core.ConvertPackFormat(p, true)
	return len(po) + strings.Count(po, "\x00"), len(pn) + strings.Count(pn, "\x00")
}
