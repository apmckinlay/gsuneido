// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package main

import (
	"fmt"
	"io"

	"github.com/apmckinlay/gsuneido/db19/index/btree"
)

// leafStat measures the entry arrays of btree leaf nodes (all indexes)
// and how much per-node widths would save
type leafStat struct {
	Base
	offs       []uint64
	entryBytes int // the 7 byte entries plus the 2 byte end offset
	entryNew   int // with per-node widths
	entry0     int // entryBytes for the first index
	entryNew0  int // entryNew for the first index
}

func init() {
	Register("leaves", 50, &leafStat{})
}

func (ls *leafStat) VisitNode(_ *Table, ix *Index, nd btree.Node) {
	if !nd.IsLeaf() {
		return
	}
	ls.offs = ls.offs[:0]
	for i := range nd.Nkeys() {
		ls.offs = append(ls.offs, nd.Offset(i))
	}
	old, new := leafEntries(nd.Size(), nd.Nkeys(), nd.PrefixLen(), ls.offs)
	ls.entryBytes += old
	ls.entryNew += new
	if ix.Num == 0 {
		ls.entry0 += old
		ls.entryNew0 += new
	}
}

// leafEntries returns the bytes a leaf node spends on its entry array
// (2 byte position + 5 byte record offset per key, plus the 2 byte end),
// and what that would be if each node chose its own widths:
// a 1 byte width header and 5 byte base offset, 1 byte positions when
// the prefix and key data fit in 255 bytes, and record offsets stored
// as the smallest whole number of bytes that covers their range.
// A node keeps the current layout if the new one isn't smaller.
func leafEntries(size, nkeys, _ int, offs []uint64) (old, new int) {
	if nkeys == 0 {
		return 0, 0
	}
	old = 7*nkeys + 2
	data := size - 4 - 7*nkeys // prefix plus key data
	posw := 2
	if data < 0x100 {
		posw = 1
	}
	lo, hi := offs[0], offs[0]
	for _, o := range offs {
		lo = min(lo, o)
		hi = max(hi, o)
	}
	offw := 0
	for r := hi - lo; r > 0; r >>= 8 {
		offw++
	}
	new = 1 + 5 + nkeys*(posw+offw) + posw
	return old, min(old, new)
}

func (ls *leafStat) Results(w io.Writer, db *Db) {
	section(w, "Btree leaf nodes (all indexes, not sampled)")
	fmt.Fprintf(w, "  leaf nodes %d, leaf bytes %s, tree node bytes %s\n",
		db.Nleaves, mb(db.LeafBytes), mb(db.BtreeBytes-db.LeafBytes))
	fmt.Fprintf(w, "  entry arrays %s, %s of leaf bytes\n",
		mb(ls.entryBytes), pct(ls.entryBytes, db.LeafBytes))
	line(w, "per-node widths", ls.entryBytes, ls.entryNew)
	line(w, "  first index", ls.entry0, ls.entryNew0)
	line(w, "  other indexes", ls.entryBytes-ls.entry0, ls.entryNew-ls.entryNew0)
}
