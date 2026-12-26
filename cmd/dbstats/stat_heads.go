// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package main

import (
	"cmp"
	"fmt"
	"io"
	"math/bits"
	"slices"

	"github.com/apmckinlay/gsuneido/db19/index/btree"
	"github.com/apmckinlay/gsuneido/util/str"
)

// headStat is for research on btree key heads,
// i.e. storing the first few bytes of each key in the node's entry array
// so that searching a node mostly doesn't have to look at the key data.
//
// It measures the sizes of keys, and how well heads of different sizes
// differentiate the keys within a node, for full keys and for tails
// (without the node's prefix).
//
// Leaf tails are as stored. Tree nodes don't currently have a prefix,
// so their tails are what they would be if they did.
type headStat struct {
	Base
	leafFull, leafTail headKeys
	treeFull, treeTail headKeys
	key                []byte
	full, tail         []uint64 // the heads for the current node
	indexes            []*indexHeads
}

const (
	maxKeySize  = 16 // larger sizes are combined
	maxHeadSize = 8
	maxWorst    = 30 // the number of indexes to list
)

// worstSizes are the head sizes to report for individual indexes
var worstSizes = [...]int{4, 8}

// headKeys is the results for one kind of key
type headKeys struct {
	nkeys int
	sizes [maxKeySize + 2]int // number of keys by size, last is larger
	// the following exclude nodes with a single key,
	// since there is nothing to differentiate
	nodes  int
	hkeys  int
	bySize [maxHeadSize + 1]headCounts // indexed by head size, 0 is no head
	// compares is the number of key data compares, by head size,
	// to search for each of the keys once (see addCompares)
	compares [maxHeadSize + 1]int
}

type headCounts struct {
	unique  int // keys with a head that no other key in the node has
	nodes   int // nodes where every head is unique
	matches int // for each key, the number of keys in the node with its head
}

// indexHeads is the results for the leaf tails of one index,
// or the total for several
type indexHeads struct {
	name     string
	kind     int
	keys     int                  // excluding nodes with a single key
	shared   [len(worstSizes)]int // keys that do not have a unique head
	compares [len(worstSizes)]int
}

// kinds of indexes
const (
	singleField = iota // keys are a single field, not encoded
	keyAppended        // one index column, plus key fields to make it unique
	composite          // multiple index columns (may also have key fields)
	nkinds
)

var kindNames = [nkinds]string{"single field", "one column + key", "composite"}

func indexKind(ix *Index) int {
	switch {
	case len(ix.Columns) > 1:
		return composite
	case ix.Encodes:
		return keyAppended
	}
	return singleField
}

func (ih *indexHeads) add(x *indexHeads) {
	ih.keys += x.keys
	for i := range worstSizes {
		ih.shared[i] += x.shared[i]
		ih.compares[i] += x.compares[i]
	}
}

func init() {
	Register("heads", 20, &headStat{})
}

func (hs *headStat) VisitNode(t *Table, ix *Index, nd btree.Node) {
	if nd.Depth == 0 { // the root, so the start of an index
		hs.indexes = append(hs.indexes, &indexHeads{
			name: t.Table + " (" + ix.ColStr() + ")", kind: indexKind(ix)})
	}
	n := nd.Nkeys()
	if n == 0 {
		return
	}
	full, tail := &hs.treeFull, &hs.treeTail
	prelen := 0
	if nd.IsLeaf() {
		full, tail = &hs.leafFull, &hs.leafTail
		prelen = nd.PrefixLen()
	} else if n > 1 {
		// keys are sorted so this is the common prefix of all of them
		prelen = str.CommonPrefixLen(string(nd.AppendKey(nil, 0)),
			string(nd.AppendKey(nil, n-1)))
	}
	hs.full = hs.full[:0]
	hs.tail = hs.tail[:0]
	for i := range n {
		hs.key = nd.AppendKey(hs.key[:0], i)
		full.addSize(len(hs.key))
		tail.addSize(len(hs.key) - prelen)
		hs.full = append(hs.full, keyHead(hs.key))
		hs.tail = append(hs.tail, keyHead(hs.key[prelen:]))
	}
	before := *tail
	full.addHeads(hs.full, nd.IsLeaf())
	tail.addHeads(hs.tail, nd.IsLeaf())
	if nd.IsLeaf() {
		ih := hs.indexes[len(hs.indexes)-1]
		keys := tail.hkeys - before.hkeys
		ih.keys += keys
		for i, size := range worstSizes {
			ih.shared[i] += keys -
				(tail.bySize[size].unique - before.bySize[size].unique)
			ih.compares[i] += tail.compares[size] - before.compares[size]
		}
	}
}

// keyHead returns the first maxHeadSize bytes of a key as an integer
// that compares the same as the bytes. Short keys are padded with zeros,
// so a key is not differentiated from the same key plus zero bytes.
func keyHead[T string | []byte](key T) uint64 {
	var buf [maxHeadSize]byte
	copy(buf[:], key)
	h := uint64(0)
	for _, b := range buf {
		h = h<<8 | uint64(b)
	}
	return h
}

func (hk *headKeys) addSize(size int) {
	hk.nkeys++
	hk.sizes[min(size, maxKeySize+1)]++
}

// addHeads tallies the heads of the keys in one node, in order
func (hk *headKeys) addHeads(heads []uint64, leaf bool) {
	n := len(heads)
	if n < 2 {
		return
	}
	hk.nodes++
	hk.hkeys += n
	hk.addCompares(heads, leaf)
	for size := 0; size <= maxHeadSize; size++ {
		shift := 8 * (maxHeadSize - size)
		hc := &hk.bySize[size]
		unique := 0
		for i := 0; i < n; {
			// equal heads are adjacent because the keys are sorted
			j := i + 1
			for j < n && heads[j]>>shift == heads[i]>>shift {
				j++
			}
			run := j - i
			if run == 1 {
				unique++
			}
			hc.matches += run * run
			i = j
		}
		hc.unique += unique
		if unique == n {
			hc.nodes++
		}
	}
}

// addCompares does the same binary search as btree leafNode or treeNode
// for each of the keys in a node, and counts how many of the probes
// have to compare the key data because the heads are the same.
// This includes the compare that finds the key itself.
func (hk *headKeys) addCompares(heads []uint64, leaf bool) {
	var probes [maxHeadSize + 1]int // by number of leading bytes that match
	for target, h := range heads {
		lo, hi := 0, len(heads)-1
		for lo <= hi {
			mid := (lo + hi) / 2
			probes[bits.LeadingZeros64(h^heads[mid])/8]++
			if mid == target && leaf {
				break // tree node search doesn't stop when it finds the key
			}
			if mid <= target {
				lo = mid + 1
			} else {
				hi = mid - 1
			}
		}
	}
	// heads of a given size are the same if at least that many bytes match
	n := 0
	for size := maxHeadSize; size >= 0; size-- {
		n += probes[size]
		hk.compares[size] += n
	}
}

func (hs *headStat) Results(w io.Writer, _ *Db) {
	section(w, "Btree key heads (all indexes, not sampled)")
	fmt.Fprintln(w, "  Full is the whole key, tail is without the node prefix")
	fmt.Fprintln(w, "  (tree nodes don't have a prefix, their tails are hypothetical)")
	fmt.Fprintln(w, "  Number of keys by size in bytes, with cumulative percent")
	hs.printSizes(w, "leaf", &hs.leafFull, &hs.leafTail)
	hs.printSizes(w, "tree", &hs.treeFull, &hs.treeTail)
	fmt.Fprintln(w, "  How well heads differentiate the keys within a node")
	fmt.Fprintln(w, "  (excluding nodes with only one key)")
	fmt.Fprintln(w, "    unique  - keys with a head that no other key in the node has")
	fmt.Fprintln(w, "    nodes   - nodes where all the heads are unique")
	fmt.Fprintln(w, "    matches - average keys in the node with the same head as a key")
	fmt.Fprintln(w, "              (including itself, so 1 is ideal)")
	fmt.Fprintln(w, "    cmps    - average key data compares to search a node for one of its keys")
	fmt.Fprintln(w, "              (including finding the key itself, so 1 is ideal)")
	fmt.Fprintln(w, "              For tree nodes this is searching for the separators.")
	hs.printHeads(w, "leaf", &hs.leafFull, &hs.leafTail)
	hs.printHeads(w, "tree", &hs.treeFull, &hs.treeTail)
	hs.printIndexes(w)
}

func (*headStat) printSizes(w io.Writer, name string, full, tail *headKeys) {
	fmt.Fprintf(w, "    %-10s %12s %7s %12s %7s\n",
		name+" size", "full", "", "tail", "")
	nfull, ntail := 0, 0
	for i := range full.sizes {
		size := fmt.Sprint(i)
		if i > maxKeySize {
			size = fmt.Sprintf("> %d", maxKeySize)
		}
		nfull += full.sizes[i]
		ntail += tail.sizes[i]
		fmt.Fprintf(w, "    %-10s %12d %7s %12d %7s\n", size,
			full.sizes[i], Pct(nfull, full.nkeys),
			tail.sizes[i], Pct(ntail, tail.nkeys))
	}
}

func (*headStat) printHeads(w io.Writer, name string, full, tail *headKeys) {
	fmt.Fprintf(w, "    %s nodes %d, keys %d\n", name, full.nodes, full.hkeys)
	fmt.Fprintf(w, "    %-10s %8s %26s   %8s\n", "", "full", "", "tail")
	fmt.Fprintf(w, "    %-10s %8s %8s %8s %8s   %8s %8s %8s %8s\n", "head size",
		"unique", "nodes", "matches", "cmps", "unique", "nodes", "matches", "cmps")
	for size := range maxHeadSize + 1 {
		label := fmt.Sprint(size)
		if size == 0 {
			label = "no head"
		}
		fmt.Fprintf(w, "    %-10s", label)
		for i, hk := range []*headKeys{full, tail} {
			if i > 0 {
				fmt.Fprint(w, "  ")
			}
			hc := hk.bySize[size]
			fmt.Fprintf(w, " %8s %8s %8.2f %8.2f",
				Pct(hc.unique, hk.hkeys), Pct(hc.nodes, hk.nodes),
				Avg(hc.matches, hk.hkeys), Avg(hk.compares[size], hk.hkeys))
		}
		fmt.Fprintln(w)
	}
}

// printIndexes prints where the keys that heads don't differentiate are,
// by kind of index and for the indexes that have the most of them
func (hs *headStat) printIndexes(w io.Writer) {
	var total indexHeads
	var kinds [nkinds]indexHeads
	for _, ih := range hs.indexes {
		total.add(ih)
		kinds[ih.kind].add(ih)
	}
	const small, large = 0, len(worstSizes) - 1
	fmt.Fprintln(w, "  Leaf keys that do not have a unique tail head, by index")
	fmt.Fprintln(w, "    shared - keys without a unique head, as a percent of the index's keys")
	fmt.Fprintln(w, "    of all - the index's part of all the shared keys")
	fmt.Fprintln(w, "    cmps   - as above")
	fmt.Fprintf(w, "    %12s", "")
	for _, size := range worstSizes {
		fmt.Fprintf(w, "   %-26s", fmt.Sprintf("  %d byte heads", size))
	}
	fmt.Fprintf(w, "\n    %12s", "keys")
	for range worstSizes {
		fmt.Fprintf(w, "   %8s %8s %8s", "shared", "of all", "cmps")
	}
	fmt.Fprintln(w)
	row := func(name string, ih *indexHeads) {
		fmt.Fprintf(w, "    %12d", ih.keys)
		for i := range worstSizes {
			fmt.Fprintf(w, "   %8s %8s %8.2f", Pct(ih.shared[i], ih.keys),
				Pct(ih.shared[i], total.shared[i]), Avg(ih.compares[i], ih.keys))
		}
		fmt.Fprintf(w, "  %s\n", name)
	}
	row("all", &total)
	for k := range kinds {
		row(kindNames[k], &kinds[k])
	}
	worst := slices.Clone(hs.indexes)
	slices.SortStableFunc(worst, func(a, b *indexHeads) int {
		return cmp.Or(cmp.Compare(b.shared[small], a.shared[small]),
			cmp.Compare(b.shared[large], a.shared[large]))
	})
	fmt.Fprintf(w, "    The %d indexes with the most shared %d byte heads\n",
		min(maxWorst, len(worst)), worstSizes[small])
	for _, ih := range worst[:min(maxWorst, len(worst))] {
		row(ih.name, ih)
	}
}
