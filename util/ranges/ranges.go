// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package ranges

import (
	"math"
	"strings"

	"github.com/apmckinlay/gsuneido/util/assert"
)

// Ranges is an ordered set of non-overlapping ranges of strings.
// Ranges are inclusive e.g. Insert(from, to) means: from <= x <= to.
// The zero value is ready to use.
// A Ranges must not be copied after first use.
// It uses a specialized in-memory btree with a max size and number of levels.
// Nodes are fixed size to reduce allocation and bounds checks.
// ordset uses a variation of this code.
type Ranges struct {
	_ noCopy
	// tree is nil until leaf overflows
	tree *treeNode
	// leaf is nil until small overflows
	leaf *leafNode
	// small avoids allocating a full leaf since most Ranges are tiny
	small  [smallSize]leafSlot
	nsmall int
}

// noCopy implements sync.Locker so go vet flags value copies.
type noCopy struct{}

func (*noCopy) Lock()   {}
func (*noCopy) Unlock() {}

// smallSize is based on measurements of transaction reads
// where 94% have 1 range and 98% have 2 or fewer
const smallSize = 2

// nodeSize of 128 means capacity of 128 * 128 = 16k
// with splitting giving an average of 3/4 full, that gives average max of 12k
// which is comparable to jSuneido's 10,000 update limit
const nodeSize = 128

type leafNode struct {
	slots [nodeSize]leafSlot
	size  int
}

type leafSlot struct {
	from string
	to   string
}

type treeNode struct {
	slots [nodeSize + 1]treeSlot
	size  int
}

type treeSlot struct {
	leaf *leafNode
	val  string
}

const existing = -1
const overflow = -2

const (
	Added   = +1
	Existed = 0
	Full    = math.MaxInt / 2 // half so increment won't overflow
)

//-------------------------------------------------------------------

func (rs *Ranges) Insert(from, to string) int {
	if rs.leaf == nil {
		if inc, ok := rs.insertSmall(from, to); ok {
			return inc
		}
		rs.promote()
	}
	var ti int
	leaf := rs.leaf
	if rs.tree != nil {
		ti = rs.tree.searchBinary(from) - 1
		leaf = rs.tree.slots[ti].leaf
	}
	if leaf.size >= nodeSize {
		if !rs.split(leaf, from) {
			return Full
		}
		ti = rs.tree.searchBinary(from) - 1
		leaf = rs.tree.slots[ti].leaf
	}

	li := leaf.insert(from, to)
	inc := 1
	switch li {
	case existing:
		return Existed // from,to is already contained in an existing range
	case overflow:
		return Full
	}

	// coalesce / merge
	it := rs.iter(ti, leaf, li)
	it.prev()
	if it.eof() || it.cur().to < from {
		it = rs.iter(ti, leaf, li)
	}
	prev := it.cur()
	it.next()
	for !it.eof() {
		next := it.cur()
		if !merge(prev, next) {
			break
		}
		it.remove()
		inc--
	}
	return inc
}

// insertSmall returns false (without changing anything)
// if the result would not fit in small
func (rs *Ranges) insertSmall(from, to string) (int, bool) {
	small := rs.small[:rs.nsmall]
	for i := range small {
		if small[i].contains(from, to) {
			return Existed, true
		}
	}
	r := leafSlot{from: from, to: to}
	nover := 0
	for i := range small {
		if overlap(&small[i], &r) {
			nover++
		}
	}
	if len(small)-nover+1 > smallSize {
		return 0, false
	}
	// remove the overlapping slots, merging them into r
	n := 0
	for i := range small {
		if merge(&r, &small[i]) {
			continue
		}
		small[n] = small[i]
		n++
	}
	// insert r in order
	i := n
	for i > 0 && rs.small[i-1].from > r.from {
		rs.small[i] = rs.small[i-1]
		i--
	}
	rs.small[i] = r
	n++
	if n < rs.nsmall {
		clear(rs.small[n:rs.nsmall]) // release strings
	}
	rs.nsmall = n
	return 1 - nover, true
}

func (rs *Ranges) promote() {
	rs.leaf = &leafNode{size: rs.nsmall}
	copy(rs.leaf.slots[:], rs.small[:rs.nsmall])
	rs.small = [smallSize]leafSlot{}
	rs.nsmall = 0
}

type iter struct {
	tree *treeNode
	leaf *leafNode // == tree.slots[ti].leaf
	ti   int
	li   int
}

func (rs *Ranges) iter(ti int, leaf *leafNode, li int) *iter {
	assert.That(rs.tree == nil || leaf == rs.tree.slots[ti].leaf)
	return &iter{tree: rs.tree, ti: ti, leaf: leaf, li: li}
}

func (it *iter) cur() *leafSlot {
	return &it.leaf.slots[it.li]
}

func (it *iter) remove() {
	copy(it.leaf.slots[it.li:], it.leaf.slots[it.li+1:])
	it.leaf.size--
	if it.tree != nil {
		if it.leaf.size == 0 {
			// leaf empty, remove from tree
			copy(it.tree.slots[it.ti:], it.tree.slots[it.ti+1:])
			it.tree.size--
			if it.ti < it.tree.size {
				it.leaf = it.tree.slots[it.ti].leaf
				it.li = 0
			}
			return
		}
		if it.li == 0 {
			// first slot, update separator
			assert.That(it.leaf == it.tree.slots[it.ti].leaf)
			it.tree.slots[it.ti].val = it.leaf.slots[0].from
		}
	}
	it.next2()
}

func (it *iter) eof() bool {
	return it.li < 0 || it.leaf.size <= it.li
}

func (it *iter) next() {
	it.li++
	it.next2()
}

func (it *iter) next2() {
	if it.li < it.leaf.size || it.tree == nil {
		return
	}
	it.ti++
	if it.ti >= it.tree.size {
		return
	}
	it.leaf = it.tree.slots[it.ti].leaf
	it.li = 0
}

func (it *iter) prev() {
	it.li--
	if it.li >= 0 || it.tree == nil {
		return
	}
	it.ti--
	if it.ti < 0 {
		return
	}
	it.leaf = it.tree.slots[it.ti].leaf
	it.li = it.leaf.size - 1
}

func merge(ls1 *leafSlot, ls2 *leafSlot) bool {
	if overlap(ls1, ls2) {
		ls1.from = min(ls1.from, ls2.from)
		ls1.to = max(ls1.to, ls2.to)
		return true
	}
	return false
}

func overlap(ls1, ls2 *leafSlot) bool {
	return ls1.to >= ls2.from && ls2.to >= ls1.from
}

func (ls *leafSlot) contains(from, to string) bool {
	return ls.from <= from && to <= ls.to
}

//-------------------------------------------------------------------

func (leaf *leafNode) insert(from, to string) int {
	i := leaf.searchBinary(from)
	if (i < leaf.size && leaf.slots[i].contains(from, to)) ||
		//if (leaf.slots[i].contains(from, to)) ||
		(i > 0 && leaf.slots[i-1].contains(from, to)) {
		return existing
	}
	if leaf.size >= nodeSize {
		return overflow
	}
	copy(leaf.slots[i+1:], leaf.slots[i:])
	leaf.slots[i] = leafSlot{from: from, to: to}
	leaf.size++
	return i
}

func (rs *Ranges) split(leaf *leafNode, val string) bool {
	if rs.tree == nil {
		rs.tree = &treeNode{size: 1}
		rs.tree.slots[0].leaf = rs.leaf
	} else if rs.tree.size >= nodeSize {
		return false
	}
	var left int
	if val > leaf.slots[nodeSize-1].from {
		left = (nodeSize * 3) / 4
	} else if val < leaf.slots[0].to {
		left = nodeSize / 4
	} else {
		left = nodeSize / 2
	}
	right := nodeSize - left
	leaf2 := &leafNode{size: right}
	copy(leaf2.slots[:], leaf.slots[left:])
	leaf.size = left
	rs.tree.insert(leaf2.slots[0].from, leaf2)
	return true
}

func (tree *treeNode) insert(val string, leaf *leafNode) {
	i := tree.searchBinary(val)
	copy(tree.slots[i+1:], tree.slots[i:])
	tree.slots[i].val, tree.slots[i].leaf = val, leaf
	tree.size++
}

//-------------------------------------------------------------------

func (rs *Ranges) Contains(val string) bool {
	if rs == nil {
		return false
	}
	if rs.leaf == nil {
		for i := range rs.nsmall {
			if rs.small[i].from <= val && val <= rs.small[i].to {
				return true
			}
		}
		return false
	}
	_, leaf, li := rs.search(val)
	if li < leaf.size && leaf.slots[li].from == val {
		return true
	}
	if li > 0 {
		li--
		ls := leaf.slots[li]
		return ls.from <= val && val <= ls.to
	}
	return false
}

func (rs *Ranges) search(val string) (int, *leafNode, int) {
	if rs.tree != nil {
		return rs.tree.search(val)
	}
	li := rs.leaf.searchBinary(val)
	return 0, rs.leaf, li
}

func (tree *treeNode) search(val string) (int, *leafNode, int) {
	ti := tree.searchBinary(val) - 1
	leaf := tree.slots[ti].leaf
	li := leaf.searchBinary(val)
	return ti, leaf, li
}

func (tree *treeNode) searchBinary(val string) int {
	i, j := 0, tree.size
	for i < j {
		h := int(uint(i+j) >> 1) // i ≤ h < j
		if val >= tree.slots[h].val {
			i = h + 1
		} else {
			j = h
		}
	}
	return i
}

// searchBinary returns the index of the first item >= val, or leaf.size
func (leaf *leafNode) searchBinary(val string) int {
	i, j := 0, leaf.size
	for i < j {
		h := int(uint(i+j) >> 1) // i ≤ h < j
		if val > leaf.slots[h].from {
			i = h + 1
		} else {
			j = h
		}
	}
	return i
}

//-------------------------------------------------------------------

func (rs *Ranges) String() string {
	if rs.leaf == nil {
		var sb strings.Builder
		for i := range rs.nsmall {
			sb.WriteString(rs.small[i].String())
			sb.WriteString(" ")
		}
		return strings.TrimSpace(sb.String())
	}
	if rs.tree == nil {
		return rs.leaf.String()
	}
	var sb strings.Builder
	for i := range rs.tree.size {
		sb.WriteString(rs.tree.slots[i].val)
		sb.WriteString(" =>\n")
		sb.WriteString(rs.tree.slots[i].leaf.String())
		sb.WriteString("\n")
	}
	return strings.TrimSpace(sb.String())
}

func (leaf *leafNode) String() string {
	var sb strings.Builder
	for i := range leaf.size {
		ls := leaf.slots[i]
		sb.WriteString(ls.from)
		sb.WriteString("->")
		sb.WriteString(ls.to)
		sb.WriteString(" ")
	}
	return strings.TrimSpace(sb.String())
}

func (ls *leafSlot) String() string {
	return ls.from + "->" + ls.to
}

func (rs *Ranges) Count() int {
	if rs == nil {
		return 0
	}
	if rs.leaf == nil {
		return rs.nsmall
	}
	if rs.tree == nil {
		return rs.leaf.size
	}
	n := 0
	for i := range rs.tree.size {
		n += rs.tree.slots[i].leaf.size
	}
	return n
}
