// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package btree

// Node is a btree node as passed to Walk.
// It is used to gather statistics (e.g. by cmd/dbstats).
type Node struct {
	leaf leafNode
	tree treeNode
	// Depth is 0 for the root
	Depth int
}

// IsLeaf returns whether the node is a leaf
func (n Node) IsLeaf() bool {
	return n.leaf != nil
}

// Size returns the bytes in the node
func (n Node) Size() int {
	if n.leaf != nil {
		return len(n.leaf)
	}
	return len(n.tree)
}

// Nkeys returns the number of keys in the node
func (n Node) Nkeys() int {
	if n.leaf != nil {
		return n.leaf.nkeys()
	}
	return n.tree.nkeys()
}

// PrefixLen returns the length of the common prefix of a leaf node
func (n Node) PrefixLen() int {
	return len(n.leaf.prefix())
}

// Offset returns the i'th record offset of a leaf node
func (n Node) Offset(i int) uint64 {
	return n.leaf.offset(i)
}

// AppendKey appends the i'th key to dst,
// the prefix and suffix for a leaf node, the separator for a tree node
func (n Node) AppendKey(dst []byte, i int) []byte {
	if n.leaf == nil {
		return append(dst, n.tree.key(i)...)
	}
	return append(append(dst, n.leaf.prefix()...), n.leaf.suffix(i)...)
}

// Walk calls fn for each node, tree nodes before their children,
// leaves in key order. Unlike Check, it does not verify the nodes.
func (bt *btree) Walk(fn func(nd Node)) {
	var walk func(depth int, offset uint64)
	walk = func(depth int, offset uint64) {
		if depth < bt.treeLevels {
			nd := bt.readTree(offset)
			fn(Node{tree: nd, Depth: depth})
			for it := nd.iter(); it.next(); {
				walk(depth+1, it.offset()) // RECURSE
			}
			return
		}
		fn(Node{leaf: bt.readLeaf(offset), Depth: depth})
	}
	walk(0, bt.root)
}
