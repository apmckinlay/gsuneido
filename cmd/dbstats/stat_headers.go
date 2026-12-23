// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package main

import (
	"fmt"
	"io"
)

// headerStat measures record headers (type/count, length, field offsets)
// after compaction, in the current format,
// and how much a bitmap of non-empty fields
// and a 12-bit offset width for records under 4 KB would save.
type headerStat struct {
	Base
	sizes []int
	headerTally
}

type headerTally struct {
	hdr        int // header bytes
	hdrBitmap  int // with a bitmap of non-empty fields, where smaller
	hdr12      int // with a 12-bit offset width for records under 4 KB
	hdrBoth    int // both
	nempty     int // empty fields before the last non-empty field
	ntrailing  int // empty fields after the last non-empty field
	nrec8      int // records with 1-byte offsets
	nrec16     int // records with 2-byte offsets
	nrec16u4k  int // records with 2-byte offsets that are under 4 KB
	nrec32     int // records with 4-byte offsets
	nbitmapRec int // records where a bitmap would be smaller
}

func init() {
	Register("headers", 30, &headerStat{})
}

func (hs *headerStat) VisitRecord(_ *Table, r *Record) {
	hs.sizes = fieldSizes(hs.sizes[:0], r)
	hs.add(hs.sizes, r.Data)
}

// fieldSizes appends the size of each field of the record to sizes
func fieldSizes(sizes []int, r *Record) []int {
	for _, f := range r.Fields {
		sizes = append(sizes, len(f))
	}
	return sizes
}

// add tallies the header of a record with fields of these sizes
func (t *headerTally) add(sizes []int, data int) {
	nf := len(sizes)
	hdr := recSize(nf, data) - data
	t.hdr += hdr
	switch {
	case nf == 0 || hdr < 2+2*(1+nf):
		t.nrec8++
	case hdr < 2+4*(1+nf):
		t.nrec16++
		if data+hdr < 0x1000 {
			t.nrec16u4k++
		}
	default:
		t.nrec32++
	}
	last := -1 // last non-empty field
	nonempty := 0
	for i, n := range sizes {
		if n > 0 {
			last = i
			nonempty++
		}
	}
	t.nempty += last + 1 - nonempty
	t.ntrailing += nf - (last + 1)

	bitmap := hdr
	if nf > 0 {
		// bitmap covers fields up to the last non-empty one,
		// offsets only for non-empty fields
		bitmap = recHdr(nonempty, data, (last+1+7)/8, false)
	}
	t12 := recHdr(nf, data, 0, true)
	both := t12
	if nf > 0 {
		both = recHdr(nonempty, data, (last+1+7)/8, true)
	}
	if bitmap < hdr {
		t.nbitmapRec++
	}
	t.hdrBitmap += min(hdr, bitmap)
	t.hdr12 += min(hdr, t12)
	t.hdrBoth += min(hdr, t12, both)
}

// recHdr returns the header size of a record with noffs field offsets,
// datasize bytes of data, and extra header bytes (the bitmap).
// If tier12 it allows a 12-bit offset width for records under 4 KB.
func recHdr(noffs, datasize, extra int, tier12 bool) int {
	n := 1 + noffs // offsets include the end
	fixed := 2 + extra + datasize
	if fixed+n < 0x100 {
		return 2 + extra + n
	}
	if tier12 {
		if h := 2 + extra + (3*n+1)/2; datasize+h < 0x1000 {
			return h
		}
	}
	if fixed+2*n < 0x10000 {
		return 2 + extra + 2*n
	}
	return 2 + extra + 4*n
}

func (hs *headerStat) Results(w io.Writer, db *Db) {
	t := &hs.headerTally
	section(w, "Record headers (after compaction, current format)")
	fmt.Fprintf(w, "  header bytes %s, %s of records, %.1f bytes per record\n",
		mb(t.hdr), pct(t.hdr, db.Compacted), avg(t.hdr, db.Nrecs))
	fmt.Fprintf(w, "  records with 1-byte offsets %d, 2-byte %d (%d under 4 KB), 4-byte %d\n",
		t.nrec8, t.nrec16, t.nrec16u4k, t.nrec32)
	fmt.Fprintf(w, "  empty fields before the last non-empty one %d (%s of fields), after it %d\n",
		t.nempty, pct(t.nempty, db.Nfields), t.ntrailing)
	line(w, "bitmap of non-empty", t.hdr, t.hdrBitmap)
	fmt.Fprintf(w, "    (smaller for %d records, %s)\n",
		t.nbitmapRec, pct(t.nbitmapRec, db.Nrecs))
	line(w, "12-bit offsets", t.hdr, t.hdr12)
	line(w, "both", t.hdr, t.hdrBoth)
}
