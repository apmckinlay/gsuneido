// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package main

import (
	"fmt"
	"io"

	"github.com/apmckinlay/gsuneido/db19/index/btree"
	"github.com/apmckinlay/gsuneido/util/str"
)

// splitStat is for research on where the btree builder ends leaf nodes.
//
// The builder fills each leaf. Instead, it could end a leaf at the best place
// in a range near the end, where adjacent keys have the least in common.
// That should give longer leaf prefixes (so key heads differentiate better)
// and shorter separators in the tree nodes.
//
// This redoes the building of each index with different ranges.
// It uses the keys in order so it doesn't matter how the database was built.
type splitStat struct {
	Base
	kind int // of the current index
	sims [len(splitMins)]splitSim
	key  []byte
	prev string
	any  bool // whether there is a prev
}

// splitMins are the smallest sizes for a leaf to be ended at,
// as a percent of the keys that fit. 100 is what the builder currently does.
var splitMins = [...]int{100, 90, 80, 70, 50}

// these must match the btree package
const (
	btreeSplitCount  = 100
	btreeMaxNodeSize = 8192
)

// splitSim simulates the btree builder for one of splitMins
type splitSim struct {
	min     int
	keys    []string // the pending keys
	common  []int    // the common prefix length of each key with the previous one
	keysLen int      // total length of keys
	heads   []uint64
	seps    []uint64 // separator heads for the current lowest level tree node
	counts  [nkinds]splitCounts
}

// splitCounts is the results
type splitCounts struct {
	keys      int
	leaves    int
	full      int // leaves with the maximum number of keys
	leafBytes int
	prefixes  int // total length of leaf prefixes
	nseps     int
	sepBytes  int
	leaf      headKeys // tails, only hkeys and compares are used
	tree      headKeys // separators, only hkeys and compares are used
}

func (sc *splitCounts) add(x *splitCounts) {
	sc.keys += x.keys
	sc.leaves += x.leaves
	sc.full += x.full
	sc.leafBytes += x.leafBytes
	sc.prefixes += x.prefixes
	sc.nseps += x.nseps
	sc.sepBytes += x.sepBytes
	sc.leaf.hkeys += x.leaf.hkeys
	sc.tree.hkeys += x.tree.hkeys
	for i := range sc.leaf.compares {
		sc.leaf.compares[i] += x.leaf.compares[i]
		sc.tree.compares[i] += x.tree.compares[i]
	}
}

func init() {
	ss := &splitStat{}
	for i, m := range splitMins {
		ss.sims[i].min = m
	}
	Register("splits", 30, ss)
}

func (ss *splitStat) VisitNode(_ *Table, ix *Index, nd btree.Node) {
	if nd.Depth == 0 { // the root, so the start of an index
		ss.finish()
		ss.kind = indexKind(ix)
	}
	if !nd.IsLeaf() {
		return
	}
	for i := range nd.Nkeys() {
		ss.key = nd.AppendKey(ss.key[:0], i)
		key := string(ss.key)
		common := 0
		if ss.any {
			common = str.CommonPrefixLen(ss.prev, key)
		}
		for j := range ss.sims {
			ss.sims[j].add(ss.kind, key, common)
		}
		ss.prev = key
		ss.any = true
	}
}

// finish ends the current index, if there is one
func (ss *splitStat) finish() {
	for i := range ss.sims {
		ss.sims[i].finish(ss.kind)
	}
	ss.any = false
}

func (sim *splitSim) add(kind int, key string, common int) {
	for len(sim.keys) > 0 && !sim.fits(key, common) {
		n := sim.leafEnd(common)
		sep := common + 1
		if n < len(sim.keys) {
			sep = sim.common[n] + 1
			sim.sep(kind, sim.keys[n][:sep])
		} else {
			sim.sep(kind, key[:sep])
		}
		sim.leaf(kind, n)
	}
	sim.keys = append(sim.keys, key)
	sim.common = append(sim.common, common)
	sim.keysLen += len(key)
}

// fits returns whether another key fits in the leaf, like leafBuilder.tryAdd
func (sim *splitSim) fits(key string, common int) bool {
	n := len(sim.keys) + 1
	if n > btreeSplitCount {
		return false
	}
	if 4+7*n+sim.keysLen+len(key) <= btreeMaxNodeSize {
		return true // fits even without a prefix
	}
	prelen := min(255, common, sim.prefixLen(n-1))
	return leafSize(n, prelen, sim.keysLen+len(key)) <= btreeMaxNodeSize
}

// prefixLen returns the length of the common prefix of the first n keys.
// For a single key it is the whole key.
func (sim *splitSim) prefixLen(n int) int {
	prelen := len(sim.keys[0])
	for _, c := range sim.common[1:n] {
		prelen = min(prelen, c)
	}
	return prelen
}

func leafSize(n, prelen, keysLen int) int {
	return 4 + 7*n + prelen + keysLen - n*prelen
}

// leafEnd returns the number of pending keys to put in the leaf.
// It is where adjacent keys have the least in common, the fullest if tied.
// next is what the last pending key has in common with the key after it.
func (sim *splitSim) leafEnd(next int) int {
	n := len(sim.keys)
	best, least := n, next
	for i := n - 1; i >= max(1, (n*sim.min+99)/100); i-- {
		if sim.common[i] < least {
			best, least = i, sim.common[i]
		}
	}
	return best
}

// leaf outputs a leaf with the first n pending keys
func (sim *splitSim) leaf(kind, n int) {
	prelen := 0
	if n > 1 {
		prelen = min(255, sim.prefixLen(n))
	}
	sim.heads = sim.heads[:0]
	keysLen := 0
	for _, key := range sim.keys[:n] {
		keysLen += len(key)
		sim.heads = append(sim.heads, keyHead(key[prelen:]))
	}
	sc := &sim.counts[kind]
	sc.keys += n
	sc.leaves++
	if n == btreeSplitCount {
		sc.full++
	}
	sc.leafBytes += leafSize(n, prelen, keysLen)
	sc.prefixes += prelen
	if n > 1 { // the same as headKeys.addHeads
		sc.leaf.hkeys += n
		sc.leaf.addCompares(sim.heads, true)
	}
	sim.keys = append(sim.keys[:0], sim.keys[n:]...)
	sim.common = append(sim.common[:0], sim.common[n:]...)
	sim.keysLen -= keysLen
}

// sep adds a separator to the lowest level of tree nodes, like Builder.addTree
// (but ignoring the size limit)
func (sim *splitSim) sep(kind int, sep string) {
	sc := &sim.counts[kind]
	sc.nseps++
	sc.sepBytes += len(sep)
	if len(sim.seps)+1 >= btreeSplitCount {
		sim.tree(kind) // and this separator goes in the next level up
		return
	}
	sim.seps = append(sim.seps, keyHead(sep))
}

func (sim *splitSim) tree(kind int) {
	if len(sim.seps) > 1 {
		tree := &sim.counts[kind].tree
		tree.hkeys += len(sim.seps)
		tree.addCompares(sim.seps, false)
	}
	sim.seps = sim.seps[:0]
}

func (sim *splitSim) finish(kind int) {
	if len(sim.keys) > 0 {
		sim.leaf(kind, len(sim.keys))
	}
	sim.tree(kind)
}

func (ss *splitStat) Results(w io.Writer, _ *Db) {
	ss.finish()
	section(w, "Where the btree builder ends leaf nodes (all indexes, not sampled)")
	fmt.Fprintln(w, "  Instead of filling leaves, end them where adjacent keys have the least")
	fmt.Fprintln(w, "  in common, within a range (percent of the keys that fit)")
	fmt.Fprintln(w, "    full   - leaves with the maximum keys, so the first insert will split them")
	fmt.Fprintln(w, "    prefix - average length of leaf prefixes")
	fmt.Fprintln(w, "    sep    - average length of separators")
	fmt.Fprintln(w, "    cmps   - average key data compares to search a node, by head size")
	fmt.Fprintln(w, "             (leaf heads are of tails, tree is the lowest level, no prefix)")
	fmt.Fprintf(w, "    %-10s %10s %8s %7s %10s %7s %7s   %6s %6s   %6s %6s\n", "",
		"", "keys", "", "leaf", "", "", "leaf", "cmps", "tree", "cmps")
	fmt.Fprintf(w, "    %-10s %10s %8s %7s %10s %7s %7s   %6s %6s   %6s %6s\n", "range",
		"leaves", "per leaf", "full", "bytes", "prefix", "sep", "4", "8", "4", "8")
	row := func(name string, sc *splitCounts) {
		fmt.Fprintf(w, "    %-10s %10d %8.1f %7s %10s %7.2f %7.2f"+
			"   %6.2f %6.2f   %6.2f %6.2f\n", name,
			sc.leaves, Avg(sc.keys, sc.leaves), Pct(sc.full, sc.leaves),
			Mb(sc.leafBytes), Avg(sc.prefixes, sc.leaves), Avg(sc.sepBytes, sc.nseps),
			Avg(sc.leaf.compares[4], sc.leaf.hkeys),
			Avg(sc.leaf.compares[8], sc.leaf.hkeys),
			Avg(sc.tree.compares[4], sc.tree.hkeys),
			Avg(sc.tree.compares[8], sc.tree.hkeys))
	}
	rangeName := func(m int) string {
		if m == 100 {
			return "100 (now)"
		}
		return fmt.Sprintf("%d-100", m)
	}
	for i := range ss.sims {
		sim := &ss.sims[i]
		var total splitCounts
		for k := range sim.counts {
			total.add(&sim.counts[k])
		}
		row(rangeName(sim.min), &total)
	}
	for k, name := range kindNames {
		fmt.Fprintf(w, "    %s indexes, keys %d\n", name, ss.sims[0].counts[k].keys)
		for i := range ss.sims {
			row(rangeName(ss.sims[i].min), &ss.sims[i].counts[k])
		}
	}
}
