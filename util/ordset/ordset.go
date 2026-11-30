// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package ordset

import (
	"github.com/apmckinlay/gsuneido/util/str"
)

// Set is an ordered set of strings.
// A Set must not be copied after first use.
// It uses a specialized in-memory btree with a max size and number of levels.
// Nodes are fixed size to reduce allocation and bounds checks.
// ranges uses a variation of this code.
type Set struct {
	_ noCopy
	// tree is nil until leaf overflows
	tree *treeNode
	// leaf is nil until small overflows
	leaf *leafNode
	// small avoids allocating a full leaf since most Sets are tiny
	small  [smallSize]string
	nsmall int
}

// noCopy implements sync.Locker so go vet flags value copies.
type noCopy struct{}

func (*noCopy) Lock()   {}
func (*noCopy) Unlock() {}

// smallSize is based on measurements of transaction outputs and deletes
// where 80-85% have 1 key and 97% have 4 or fewer
const smallSize = 4

// nodeSize of 128 means capacity of 128 * 128 = 16k
// with splitting giving an average of 3/4 full, that gives average max of 12k
// which is comparable to jSuneido's 10,000 update limit
const nodeSize = 128

type leafNode struct {
	slots [nodeSize]string
	size  int
}

type treeNode struct {
	slots [nodeSize + 1]treeSlot
	size  int
}

type treeSlot struct {
	leaf *leafNode
	key  string
}

//-------------------------------------------------------------------

func (set *Set) Insert(key string) bool {
	if set.leaf == nil {
		if set.insertSmall(key) {
			return true
		}
		set.promote()
	}
	leaf := set.leaf
	if set.tree != nil {
		i := set.tree.searchBinary(key)
		leaf = set.tree.slots[i-1].leaf
	}
	if leaf.size >= nodeSize {
		if !set.split(leaf, key) {
			return false
		}
		i := set.tree.searchBinary(key)
		leaf = set.tree.slots[i-1].leaf
	}
	return leaf.insert(key)
}

// insertSmall returns false if small is full (and key is not already in it)
func (set *Set) insertSmall(key string) bool {
	i := 0
	for ; i < set.nsmall; i++ {
		if set.small[i] >= key {
			if set.small[i] == key {
				return true // already exists
			}
			break
		}
	}
	if set.nsmall >= smallSize {
		return false
	}
	copy(set.small[i+1:], set.small[i:set.nsmall])
	set.small[i] = key
	set.nsmall++
	return true
}

// searchSmall returns the index of the first item >= key, or nsmall
func (set *Set) searchSmall(key string) int {
	i := 0
	for i < set.nsmall && set.small[i] < key {
		i++
	}
	return i
}

func (set *Set) promote() {
	set.leaf = &leafNode{size: set.nsmall}
	copy(set.leaf.slots[:], set.small[:set.nsmall])
	set.small = [smallSize]string{}
	set.nsmall = 0
}

func (leaf *leafNode) insert(key string) bool {
	if leaf.size >= nodeSize {
		return false
	}
	i := leaf.searchBinary(key)
	if i < leaf.size && leaf.slots[i] == key {
		return true // already exists
	}
	copy(leaf.slots[i+1:], leaf.slots[i:])
	leaf.slots[i] = key
	leaf.size++
	return true
}

func (set *Set) split(leaf *leafNode, key string) bool {
	if set.tree == nil && set.leaf.size == nodeSize {
		set.tree = &treeNode{size: 1}
		set.tree.slots[0].leaf = set.leaf
	} else if set.tree.size >= nodeSize {
		return false
	}
	var left int
	if key > leaf.slots[nodeSize-1] {
		left = (nodeSize * 3) / 4
	} else if key < leaf.slots[0] {
		left = nodeSize / 4
	} else {
		left = nodeSize / 2
	}
	right := nodeSize - left
	leaf2 := &leafNode{size: right}
	copy(leaf2.slots[:], leaf.slots[left:])
	leaf.size = left
	set.tree.insert(leaf2.slots[0], leaf2)
	return true
}

func (tree *treeNode) insert(key string, leaf *leafNode) {
	i := tree.searchBinary(key)
	copy(tree.slots[i+1:], tree.slots[i:])
	tree.slots[i].key, tree.slots[i].leaf = key, leaf
	tree.size++
}

//-------------------------------------------------------------------

func (set *Set) AnyInRange(from, to string) bool {
	if set == nil {
		return false
	}
	if set.leaf == nil {
		for _, key := range set.small[:set.nsmall] {
			if key >= from {
				return key <= to
			}
		}
		return false
	}
	ti, leaf, li := set.search(from)
	if li >= leaf.size {
		if set.tree == nil || ti+1 >= set.tree.size {
			return false
		}
		// advance to next leaf
		leaf = set.tree.slots[ti+1].leaf
		li = 0
	}
	return leaf.slots[li] <= to
}

//-------------------------------------------------------------------

func (set *Set) Contains(key string) bool {
	if set == nil {
		return false
	}
	if set.leaf == nil {
		for _, candidate := range set.small[:set.nsmall] {
			if candidate >= key {
				return candidate == key
			}
		}
		return false
	}
	_, leaf, li := set.search(key)
	return li < leaf.size && leaf.slots[li] == key
}

func (set *Set) search(key string) (int, *leafNode, int) {
	if set.tree != nil {
		return set.tree.search(key)
	}
	li := set.leaf.searchBinary(key)
	return 0, set.leaf, li
}

func (tree *treeNode) search(key string) (int, *leafNode, int) {
	ti := tree.searchBinary(key) - 1
	leaf := tree.slots[ti].leaf
	li := leaf.searchBinary(key)
	return ti, leaf, li
}

func (tree *treeNode) searchBinary(key string) int {
	i, j := 0, tree.size
	for i < j {
		h := int(uint(i+j) >> 1) // i ≤ h < j
		if key >= tree.slots[h].key {
			i = h + 1
		} else {
			j = h
		}
	}
	return i
}

// searchBinary returns the index of the first item >= val, or leaf.size
func (leaf *leafNode) searchBinary(key string) int {
	i, j := 0, leaf.size
	for i < j {
		h := int(uint(i+j) >> 1) // i ≤ h < j
		if key > leaf.slots[h] {
			i = h + 1
		} else {
			j = h
		}
	}
	return i
}

//-------------------------------------------------------------------

func (set *Set) Count() int {
	if set == nil {
		return 0
	}
	if set.leaf == nil {
		return set.nsmall
	}
	if set.tree == nil {
		return set.leaf.size
	}
	n := 0
	for i := range set.tree.size {
		n += set.tree.slots[i].leaf.size
	}
	return n
}

//-------------------------------------------------------------------

func (set *Set) String() string {
	if set.leaf == nil {
		return str.Join(",", set.small[:set.nsmall])
	}
	if set.tree != nil {
		return "Set too big"
	}
	return str.Join(",", set.leaf.slots[:set.leaf.size])
}
