// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package main

import (
	"fmt"
	"io"

	"github.com/apmckinlay/gsuneido/util/varint"
)

// lengthStat measures the lengths of non-empty fields (after compaction,
// current format) and the header bytes of record layouts that store
// field lengths instead of offsets, each used only where smaller than now.
type lengthStat struct {
	Base
	sizes    []int
	nonempty []int
	hdr      int                      // current header bytes
	flen     [len(flenBounds) + 1]int // non-empty fields by packed length
	hdrAlt   [nalt]int
}

func init() {
	Register("lengths", 40, &lengthStat{})
}

func (t *lengthStat) VisitRecord(_ *Table, r *Record) {
	t.sizes = fieldSizes(t.sizes[:0], r)
	hdr := r.Size() - r.Data
	t.hdr += hdr
	t.add(t.sizes, r.Data, hdr)
}

func (t *lengthStat) Results(w io.Writer, _ *Db) {
	section(w, "Lengths of non-empty fields (after compaction, packed bytes)")
	nonempty := 0
	for _, n := range t.flen {
		nonempty += n
	}
	lo := 1
	for i, n := range t.flen {
		name := fmt.Sprintf("%d+", lo)
		if i < len(flenBounds) {
			name = fmt.Sprintf("%d-%d", lo, flenBounds[i])
			lo = flenBounds[i] + 1
		}
		fmt.Fprintf(w, "    %-10s %12d  %6s\n", name, n, pct(n, nonempty))
	}
	fmt.Fprintf(w, "  Other header layouts, each used only where smaller than now (%s)\n", mb(t.hdr))
	for i, name := range altNames {
		line(w, name, t.hdr, t.hdrAlt[i])
	}
}

// flenBounds are the upper bounds of the field length buckets
var flenBounds = [...]int{7, 15, 31, 63, 127, 255, 1023}

// alternative header layouts, each tallied per record where smaller
const (
	altLens     = iota // a length per field, width set by the longest field
	altVarint          // a uvarint length per field, offset of every 8th
	altEF              // Elias-Fano coded field boundaries
	altPFD             // lengths at b bits with exceptions (OptPFD-like)
	altBmLens          // each of the above with a bitmap of non-empty fields,
	altBmVarint        // covering only the non-empty fields
	altBmEF
	altBmPFD
	nalt
)

var altNames = [nalt]string{"lengths", "varint lengths", "Elias-Fano",
	"PFD lengths", "bitmap + lengths", "bitmap + varint",
	"bitmap + Elias-Fano", "bitmap + PFD"}

// add tallies field lengths, and the header bytes of a record
// with other layouts that store lengths instead of offsets.
// All keep the 2-byte header and the total length, so RecLen still works.
func (t *lengthStat) add(sizes []int, data, hdr int) {
	nf := len(sizes)
	nonempty := t.nonempty[:0]
	last := -1
	for i, n := range sizes {
		if n > 0 {
			nonempty = append(nonempty, n)
			last = i
			j := 0
			for j < len(flenBounds) && n > flenBounds[j] {
				j++
			}
			t.flen[j]++
		}
	}
	t.nonempty = nonempty
	bitmap := (last + 1 + 7) / 8
	alts := [nalt]int{
		altLens:     lensHdr(sizes),
		altVarint:   varintHdr(sizes),
		altEF:       efHdr(sizes),
		altPFD:      pfdHdr(sizes),
		altBmLens:   bitmap + lensHdr(nonempty),
		altBmVarint: bitmap + varintHdr(nonempty),
		altBmEF:     bitmap + efHdr(nonempty),
		altBmPFD:    bitmap + pfdHdr(nonempty),
	}
	for i := range alts {
		if nf == 0 {
			alts[i] = hdr
		} else {
			alts[i] = min(hdr, withLen(2+alts[i], data))
		}
	}
	// a record only uses the bitmap where that is smaller
	for i := altBmLens; i < nalt; i++ {
		alts[i] = min(alts[i], alts[i-altBmLens])
	}
	for i, a := range alts {
		t.hdrAlt[i] += a
	}
}

// withLen adds the total length to a header of hx bytes,
// in the smallest width that covers the whole record (as now)
func withLen(hx, data int) int {
	switch {
	case hx+1+data < 0x100:
		return hx + 1
	case hx+2+data < 0x10000:
		return hx + 2
	}
	return hx + 4
}

// lensHdr is a length per field, 1, 2 or 4 bytes as the longest needs
func lensHdr(lens []int) int {
	w := 1
	for _, n := range lens {
		w = max(w, width(n))
	}
	return w * len(lens)
}

func width(n int) int {
	switch {
	case n < 0x100:
		return 1
	case n < 0x10000:
		return 2
	}
	return 4
}

// varintHdr is a uvarint length per field (kept beside the data or in the
// header, the size is the same) plus the offset of every 8th field,
// so finding a field walks at most 7 lengths
func varintHdr(lens []int) int {
	size, total := 0, 0
	for _, n := range lens {
		size += varint.Len(uint64(n))
		total += n
	}
	if len(lens) > 0 {
		size += (len(lens) - 1) / 8 * width(total)
	}
	return size
}

// efHdr is the Elias-Fano coding of the boundaries between fields
// (field 0 starts at 0 and the last ends at the total, so neither is stored)
// plus a byte for the number of low bits
func efHdr(lens []int) int {
	m := len(lens) - 1
	if m <= 0 {
		return 0
	}
	u := 0
	for _, n := range lens {
		u += n
	}
	l := 0
	for u>>(l+1) >= m {
		l++
	}
	bits := m*l + m + u>>l + 1
	return 1 + (bits+7)/8
}

// pfdHdr is each length in b bits, with b chosen per record, and the
// lengths that don't fit stored as exceptions (position and value),
// plus a byte for b and the exception count, like OptPFD on one block
func pfdHdr(lens []int) int {
	if len(lens) == 0 {
		return 0
	}
	posw := 1
	if len(lens) > 256 {
		posw = 2
	}
	best := -1
	for b := 0; b <= 16; b++ {
		size := 1 + (len(lens)*b+7)/8
		for _, n := range lens {
			if n >= 1<<b {
				size += posw + min(3, width(n))
			}
		}
		if best < 0 || size < best {
			best = size
		}
	}
	return best
}
