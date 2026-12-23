// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package main

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/apmckinlay/gsuneido/db19/index/ixkey"
)

// appendedStat measures the key that non-key indexes append to make
// their entries unique (and unique indexes append to empty values)
type appendedStat struct {
	Base
	n       int
	bytes   int
	indexes map[*Index]*ixTally
}

// ixTally accumulates the appended key bytes for one index
type ixTally struct {
	name  string
	n     int
	bytes int
}

func init() {
	Register("appended", 60, &appendedStat{indexes: map[*Index]*ixTally{}})
}

func (as *appendedStat) VisitIndexKey(t *Table, ix *Index, key string, _ uint64) {
	if ix.Mode == 'k' || !ix.Encodes {
		return
	}
	a := appendedSize(key, len(ix.Columns))
	as.n++
	as.bytes += a
	it := as.indexes[ix]
	if it == nil {
		it = &ixTally{name: t.Table + " (" + strings.Join(ix.Columns, ",") + ")"}
		as.indexes[ix] = it
	}
	it.n++
	it.bytes += a
}

// appendedSize returns the bytes of a composite key after its first ncols
// fields, i.e. what non-key and unique indexes append to make it unique.
// It is the same as len(key) - len(ixkey.CompKey(parts[:ncols]...))
// but without decoding.
func appendedSize(key string, ncols int) int {
	sep := len(ixkey.Sep())
	i := 0
	for range ncols {
		j := ixkey.NextSep(key, i)
		if j == -1 {
			return 0
		}
		i = j + sep
	}
	return len(key) - len(ixkey.TrimSeps(key[:i-sep]))
}

func (as *appendedStat) Results(w io.Writer, _ *Db) {
	section(w, "Key appended to non-key and unique index entries")
	fmt.Fprintf(w, "  entries %d, appended bytes %s, %.1f bytes per entry\n",
		as.n, mb(as.bytes), avg(as.bytes, as.n))
	fmt.Fprintln(w, "  (before prefix compression, so an upper bound on the saving)")
	list := make([]*ixTally, 0, len(as.indexes))
	for _, t := range as.indexes {
		list = append(list, t)
	}
	slices.SortFunc(list, func(a, b *ixTally) int {
		return cmp.Compare(b.bytes, a.bytes)
	})
	fmt.Fprintln(w, "  Indexes with the most appended key bytes")
	fmt.Fprintf(w, "    %-50s %12s %10s %8s\n", "index", "entries", "appended", "per")
	for _, t := range list[:min(20, len(list))] {
		if t.bytes == 0 {
			break
		}
		fmt.Fprintf(w, "    %-50s %12d %10s %8.1f\n", t.name, t.n, mb(t.bytes), avg(t.bytes, t.n))
	}
}
