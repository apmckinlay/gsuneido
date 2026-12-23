// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package main

import (
	"fmt"
	"io"

	"github.com/apmckinlay/gsuneido/core"
)

// dateStat counts dates in record fields and index keys,
// how many have no time, and what the new date format saves on them.
// Dates inside objects are not counted.
type dateStat struct {
	Base
	recs, keys dateTally
}

type dateTally struct {
	n      int
	noTime int
	stamps int // timestamps
	old    int // bytes in the old format
	new    int // bytes in the new format
}

func init() {
	Register("dates", 70, &dateStat{})
}

func (ds *dateStat) VisitRecord(_ *Table, r *Record) {
	for _, f := range r.Fields {
		ds.recs.add(f)
	}
}

func (ds *dateStat) VisitIndexKey(_ *Table, ix *Index, key string, _ uint64) {
	for _, p := range KeyParts(ix, key) {
		ds.keys.add(p)
	}
}

func (t *dateTally) add(p string) {
	if !core.PackedIsDate(p) {
		return
	}
	old := core.ConvertPackFormat(p, false)
	t.n++
	switch {
	case dateOnly(old):
		t.noTime++
	case len(old) > 9:
		t.stamps++
	}
	t.old += len(old)
	t.new += len(core.ConvertPackFormat(p, true))
}

// dateOnly returns whether a date packed in the old format has no time
func dateOnly(p string) bool {
	return len(p) == 9 && p[5:] == "\x00\x00\x00\x00"
}

func (ds *dateStat) Results(w io.Writer, db *Db) {
	section(w, "Dates (new format vs old)")
	if db.NewFormat {
		fmt.Fprintln(w, "  (this database is in the new format, so this is what it saved)")
	}
	print := func(name string, t *dateTally) {
		fmt.Fprintf(w, "  in %s %d, with no time %d, timestamps %d\n",
			name, t.n, t.noTime, t.stamps)
		line(w, "new date format", t.old, t.new)
	}
	print("records", &ds.recs)
	print("index keys", &ds.keys)
}
