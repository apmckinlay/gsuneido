// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package main

import (
	"bytes"
	"cmp"
	"compress/flate"
	"flag"
	"fmt"
	"io"
	"slices"

	"github.com/apmckinlay/gsuneido/util/varint"
)

var floor = flag.Int("floor", 1024, "minimum packed size of a field to compress")

// compressStat estimates compressing large non-indexed fields.
// Compression is estimated with compress/flate at its fastest level,
// whose ratio is close to zstd's fastest level.
// A field is compressed if that saves at least an eighth of it.
type compressStat struct {
	Base
	t *compressTally // current table
	compressTally
	tables []*compressTally
	cols   map[string]*colTally

	ncomp   int // fields compressed
	compIn  int // their packed size
	compOut int // their compressed size, including the header

	cbuf bytes.Buffer
	fw   *flate.Writer
}

type compressTally struct {
	table    string
	base     int // record bytes after compaction, current format
	compress int // with large fields compressed
	both     int // also with the new pack format
}

type colTally struct {
	name   string
	n      int
	in     int
	out    int
	nTried int // fields over the floor, including ones not worth compressing
}

func init() {
	Register("compress", 20, &compressStat{cols: map[string]*colTally{}})
}

func (cs *compressStat) VisitTable(t *Table) {
	cs.t = &compressTally{table: t.Table}
	cs.tables = append(cs.tables, cs.t)
}

func (cs *compressStat) VisitRecord(t *Table, r *Record) {
	compress, both := 0, 0
	for i, p := range r.Fields {
		c := len(p)
		col := r.Cols[i]
		if col != "" && len(p) >= *floor && !t.IsIndexed(col) {
			ct := cs.cols[t.Table+"."+col]
			if ct == nil {
				ct = &colTally{name: t.Table + "." + col}
				cs.cols[ct.name] = ct
			}
			ct.nTried++
			if out := cs.compressedSize(p); out <= len(p)-len(p)/8 {
				c = out
				cs.ncomp++
				cs.compIn += len(p)
				cs.compOut += out
				ct.n++
				ct.in += len(p)
				ct.out += out
			}
		}
		compress += c
		if c < len(p) {
			both += c
		} else {
			_, n := packSizes(p)
			both += n
		}
	}
	cs.t.base += r.Size()
	cs.t.compress += recSize(len(r.Fields), compress)
	cs.t.both += recSize(len(r.Fields), both)
}

// compressedSize returns the stored size of a compressed field:
// tag, codec, uvarint length, compressed bytes
func (cs *compressStat) compressedSize(p string) int {
	if cs.fw == nil {
		cs.fw, _ = flate.NewWriter(&cs.cbuf, flate.BestSpeed)
	}
	cs.cbuf.Reset()
	cs.fw.Reset(&cs.cbuf)
	io.WriteString(cs.fw, p)
	cs.fw.Close()
	return 2 + varint.Len(uint64(len(p))) + cs.cbuf.Len()
}

func (cs *compressStat) Results(w io.Writer, db *Db) {
	for _, t := range cs.tables {
		cs.base += t.base
		cs.compress += t.compress
		cs.both += t.both
	}
	section(w, "Compression of large non-indexed fields")
	fmt.Fprintln(w, "  Records (after compaction, current format)")
	line(w, "compression", cs.base, cs.compress)
	if !db.NewFormat {
		line(w, "with new pack format", cs.base, cs.both)
	}
	fmt.Fprintf(w, "  compressed fields %d (floor %d bytes): %s to %s (%.2fx)\n",
		cs.ncomp, *floor, mb(cs.compIn), mb(cs.compOut), ratio(cs.compIn, cs.compOut))
	all := db.Scale(cs.base) + db.BtreeBytes
	fmt.Fprintln(w, "  Overall (records after compaction plus index btrees)")
	fmt.Fprintf(w, "  size %s\n", mb(all))
	line(w, "compression", all, all-db.Scale(cs.base-cs.compress))
	if !db.NewFormat && thePackStat.ran {
		line(w, "with new pack format", all,
			all-db.Scale(cs.base-cs.both+thePackStat.keySaved()))
	}

	slices.SortFunc(cs.tables, func(a, b *compressTally) int {
		return cmp.Compare(b.base-b.compress, a.base-a.compress)
	})
	fmt.Fprintln(w, "  Tables saving most (records after compaction)")
	fmt.Fprintf(w, "    %-30s %10s %10s %7s\n", "table", "records", "saves", "")
	for _, t := range cs.tables[:min(20, len(cs.tables))] {
		if t.base == t.compress {
			break
		}
		fmt.Fprintf(w, "    %-30s %10s %10s %7s\n", t.table, mb(t.base),
			mb(t.base-t.compress), pct(t.base-t.compress, t.base))
	}

	list := make([]*colTally, 0, len(cs.cols))
	for _, c := range cs.cols {
		list = append(list, c)
	}
	slices.SortFunc(list, func(a, b *colTally) int {
		return cmp.Compare(b.in-b.out, a.in-a.out)
	})
	fmt.Fprintln(w, "  Columns saving most")
	fmt.Fprintf(w, "    %-40s %8s %8s %10s %10s %6s\n",
		"column", "over", "comp", "size", "saves", "ratio")
	for _, c := range list[:min(25, len(list))] {
		fmt.Fprintf(w, "    %-40s %8d %8d %10s %10s %5.2fx\n", c.name, c.nTried, c.n,
			mb(c.in), mb(c.in-c.out), ratio(c.in, c.out))
	}
}
