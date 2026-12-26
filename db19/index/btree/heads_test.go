// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package btree

import (
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19/index/ixkey"
	"github.com/apmckinlay/gsuneido/db19/stor"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/hacks"
	"github.com/apmckinlay/gsuneido/util/str"
)

// This is an experiment to see if key heads make btree lookups faster.
// Nodes are the current format preceded by the count and an array of heads.
// It is build and lookup only, and it duplicates the heads in the key data.

const (
	leafHead = 4 // of the tail i.e. after the prefix
	treeHead = 8 // of the whole separator
)

type headTree struct {
	stor       *stor.Stor
	root       uint64
	treeLevels int
}

// head8 returns the first 8 bytes, zero padded, so it compares like the string
func head8[T string | []byte](s T) uint64 {
	if len(s) >= 8 {
		return uint64(s[7]) | uint64(s[6])<<8 | uint64(s[5])<<16 | uint64(s[4])<<24 |
			uint64(s[3])<<32 | uint64(s[2])<<40 | uint64(s[1])<<48 | uint64(s[0])<<56
	}
	h := uint64(0)
	for i := range len(s) {
		h |= uint64(s[i]) << (56 - 8*i)
	}
	return h
}

// addHeads converts a btree
func addHeads(bt *btree, st *stor.Stor) *headTree {
	var convert func(depth int, off uint64) uint64
	convert = func(depth int, off uint64) uint64 {
		if depth < bt.treeLevels {
			nd := treeNode(slices.Clone(bt.readTree(off)))
			for i := range nd.noffs() {
				nd.update(i, convert(depth+1, nd.offset(i))) // RECURSE
			}
			n := nd.nkeys()
			off, buf := st.Alloc(1 + n*treeHead + len(nd))
			buf[0] = byte(n)
			for i := range n {
				binary.BigEndian.PutUint64(buf[1+i*treeHead:], head8(nd.key(i)))
			}
			copy(buf[1+n*treeHead:], nd)
			return off
		}
		nd := bt.readLeaf(off)
		n := nd.nkeys()
		off, buf := st.Alloc(1 + n*leafHead + len(nd))
		buf[0] = byte(n)
		for i := range n {
			binary.BigEndian.PutUint32(buf[1+i*leafHead:],
				uint32(head8(nd.suffix(i))>>32))
		}
		copy(buf[1+n*leafHead:], nd)
		return off
	}
	return &headTree{stor: st, treeLevels: bt.treeLevels, root: convert(0, bt.root)}
}

// Lookup is equivalent to btree.Lookup
func (ht *headTree) Lookup(key string) uint64 {
	off := ht.root
	h := head8(key)
	for range ht.treeLevels {
		off = searchTreeHeads(ht.stor.Data(off), key, h)
	}
	return searchLeafHeads(ht.stor.Data(off), key)
}

func searchTreeHeads(buf []byte, key string, h uint64) uint64 {
	n := int(buf[0])
	heads := buf[1 : 1+n*treeHead]
	nd := treeNode(buf[1+n*treeHead:])
	lo, hi := 0, n-1
	for lo <= hi {
		mid := int(uint(lo+hi) / 2)
		mh := binary.BigEndian.Uint64(heads[mid*treeHead:])
		if mh < h || (mh == h && string(nd.key(mid)) <= key) {
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return nd.offset(lo)
}

func searchLeafHeads(buf []byte, key string) uint64 {
	n := int(buf[0])
	heads := buf[1 : 1+n*leafHead]
	nd := leafNode(buf[1+n*leafHead:])
	prefix := nd.prefix()
	if !str.HasPrefix(key, prefix) {
		return 0
	}
	key = key[len(prefix):]
	h := uint32(head8(key) >> 32)
	lo, hi := 0, n-1
	for lo <= hi {
		mid := int(uint(lo+hi) / 2)
		mh := binary.BigEndian.Uint32(heads[mid*leafHead:])
		if mh == h {
			tail := string(nd.suffix(mid))
			if tail == key {
				return nd.offset(mid)
			}
			if tail < key {
				lo = mid + 1
			} else {
				hi = mid - 1
			}
		} else if mh < h {
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return 0
}

// ------------------------------------------------------------------
// The alternative is to put the heads in the entries, so a node is:
// - 1 byte count
// - count + 1 entries of head, 2 byte position, 5 byte offset
// - for leaf nodes, 1 byte prefix length, and prefix
// - key data

const (
	leafEntry = leafHead + 7
	treeEntry = treeHead + 7
)

type entryTree struct {
	stor       *stor.Stor
	root       uint64
	treeLevels int
}

func addEntryHeads(bt *btree, st *stor.Stor) *entryTree {
	build := func(n, headSize int, prefix []byte, key func(int) []byte,
		offset func(int) uint64) uint64 {
		entry := headSize + 7
		size := 1 + (n+1)*entry + len(prefix)
		for i := range n {
			size += len(key(i))
		}
		off, buf := st.Alloc(size)
		buf[0] = byte(n)
		pos := 1 + (n+1)*entry
		pos += copy(buf[pos:], prefix)
		for i := range n + 1 {
			e := buf[1+i*entry:]
			if i < n {
				var h [8]byte
				binary.BigEndian.PutUint64(h[:], head8(key(i)))
				copy(e, h[:headSize])
			}
			binary.BigEndian.PutUint16(e[headSize:], uint16(pos))
			o := offset(i)
			e[headSize+2] = byte(o >> 32)
			binary.BigEndian.PutUint32(e[headSize+3:], uint32(o))
			if i < n {
				pos += copy(buf[pos:], key(i))
			}
		}
		return off
	}
	var convert func(depth int, off uint64) uint64
	convert = func(depth int, off uint64) uint64 {
		if depth < bt.treeLevels {
			nd := bt.readTree(off)
			offs := make([]uint64, nd.noffs())
			for i := range offs {
				offs[i] = convert(depth+1, nd.offset(i)) // RECURSE
			}
			return build(nd.nkeys(), treeHead, nil, nd.key,
				func(i int) uint64 { return offs[i] })
		}
		nd := bt.readLeaf(off)
		prefix := append([]byte{byte(len(nd.prefix()))}, nd.prefix()...)
		return build(nd.nkeys(), leafHead, prefix, nd.suffix,
			func(i int) uint64 {
				if i == nd.nkeys() {
					return 0
				}
				return nd.offset(i)
			})
	}
	return &entryTree{stor: st, treeLevels: bt.treeLevels, root: convert(0, bt.root)}
}

func (et *entryTree) Lookup(key string) uint64 {
	off := et.root
	h := head8(key)
	for range et.treeLevels {
		off = searchTreeEntries(et.stor.Data(off), key, h)
	}
	return searchLeafEntries(et.stor.Data(off), key)
}

func entryOffset(e []byte) uint64 { // e is after the head
	return uint64(e[2])<<32 | uint64(binary.BigEndian.Uint32(e[3:7]))
}

func searchTreeEntries(buf []byte, key string, h uint64) uint64 {
	lo, hi := 0, int(buf[0])-1
	for lo <= hi {
		mid := int(uint(lo+hi) / 2)
		e := buf[1+mid*treeEntry:]
		mh := binary.BigEndian.Uint64(e)
		if mh < h || (mh == h && string(buf[binary.BigEndian.Uint16(e[treeHead:]):binary.BigEndian.Uint16(e[treeEntry+treeHead:])]) <= key) {
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return entryOffset(buf[1+lo*treeEntry+treeHead:])
}

func searchLeafEntries(buf []byte, key string) uint64 {
	n := int(buf[0])
	pre := buf[1+(n+1)*leafEntry:]
	prefix := pre[1 : 1+int(pre[0])]
	if !str.HasPrefix(key, prefix) {
		return 0
	}
	key = key[len(prefix):]
	h := uint32(head8(key) >> 32)
	lo, hi := 0, n-1
	for lo <= hi {
		mid := int(uint(lo+hi) / 2)
		e := buf[1+mid*leafEntry:]
		mh := binary.BigEndian.Uint32(e)
		if mh == h {
			tail := string(buf[binary.BigEndian.Uint16(e[leafHead:]):binary.BigEndian.Uint16(e[leafEntry+leafHead:])])
			if tail == key {
				return entryOffset(e[leafHead:])
			}
			if tail < key {
				lo = mid + 1
			} else {
				hi = mid - 1
			}
		} else if mh < h {
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return 0
}

// ------------------------------------------------------------------

// ------------------------------------------------------------------
// splitTree has the heads in the entries, and does not duplicate them,
// the key data is just the rest of the tail.
// Leaf nodes are buildScanEntries. Tree nodes are similar
// but with the length in the head minus one (separators are never empty)

type splitTree struct {
	stor       *stor.Stor
	root       uint64
	treeLevels int
}

func addSplitHeads(bt *btree, st *stor.Stor) *splitTree {
	alloc := func(node []byte) uint64 {
		assert.That(len(node) < 1<<13)
		off, buf := st.Alloc(len(node))
		copy(buf, node)
		return off
	}
	var convert func(depth int, off uint64) uint64
	convert = func(depth int, off uint64) uint64 {
		if depth == bt.treeLevels {
			return alloc(buildScanEntries(bt.readLeaf(off), false))
		}
		nd := bt.readTree(off)
		n := nd.nkeys()
		buf := make([]byte, 1+(n+1)*treeEntry, 2*len(nd)+100)
		buf[0] = byte(n)
		for i := range n + 1 {
			child := convert(depth+1, nd.offset(i)) // RECURSE
			e := buf[1+i*treeEntry:]
			e[treeHead+2] = byte(child >> 32)
			binary.BigEndian.PutUint32(e[treeHead+3:], uint32(child))
			pos := len(buf)
			if i < n {
				sep := nd.key(i)
				nh := copy(e[:treeHead], sep)
				pos |= (nh - 1) << 13
				buf = append(buf, sep[nh:]...)
			}
			binary.BigEndian.PutUint16(buf[1+i*treeEntry+treeHead:], uint16(pos))
		}
		return alloc(buf)
	}
	return &splitTree{stor: st, treeLevels: bt.treeLevels, root: convert(0, bt.root)}
}

func (st *splitTree) Lookup(key string) uint64 {
	off := st.root
	h := head8(key)
	for range st.treeLevels {
		off = searchTreeSplit(st.stor.Data(off), key, h)
	}
	return searchLeafSplit(st.stor.Data(off), key)
}

// cmpRest compares two keys that have the same zero padded head.
// If the lengths in the heads are different then the shorter one is less.
func cmpRest(nh int, rest []byte, key string, headSize int) int {
	kh := min(headSize, len(key))
	if nh != kh {
		return nh - kh
	}
	key = key[kh:]
	if string(rest) < key {
		return -1
	} else if string(rest) > key {
		return +1
	}
	return 0
}

func searchTreeSplit(buf []byte, key string, h uint64) uint64 {
	lo, hi := 0, int(buf[0])-1
	for lo <= hi {
		mid := int(uint(lo+hi) / 2)
		e := buf[1+mid*treeEntry:]
		mh := binary.BigEndian.Uint64(e)
		less := mh < h
		if mh == h {
			pos := binary.BigEndian.Uint16(e[treeHead:])
			end := binary.BigEndian.Uint16(e[treeEntry+treeHead:])
			less = cmpRest(int(pos>>13)+1, buf[pos&0x1fff:end&0x1fff],
				key, treeHead) <= 0
		}
		if less {
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return entryOffset(buf[1+lo*treeEntry+treeHead:])
}

func searchLeafSplit(buf []byte, key string) uint64 {
	n := int(buf[0])
	pre := buf[1+(n+1)*leafEntry:]
	prefix := pre[1 : 1+int(pre[0])]
	if !str.HasPrefix(key, prefix) {
		return 0
	}
	key = key[len(prefix):]
	h := uint32(head8(key) >> 32)
	lo, hi := 0, n-1
	for lo <= hi {
		mid := int(uint(lo+hi) / 2)
		e := buf[1+mid*leafEntry:]
		mh := binary.BigEndian.Uint32(e)
		less := mh < h
		if mh == h {
			pos := binary.BigEndian.Uint16(e[leafHead:])
			end := binary.BigEndian.Uint16(e[leafEntry+leafHead:])
			c := cmpRest(int(pos>>13), buf[pos&0x1fff:end&0x1fff], key, leafHead)
			if c == 0 {
				return entryOffset(e[leafHead:])
			}
			less = c < 0
		}
		if less {
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return 0
}

// ------------------------------------------------------------------

func buildHeads(keys []string) (*btree, *headTree, *entryTree, *splitTree) {
	const chunk = 64 * 1024 * 1024
	b := NewBuilder(stor.HeapStor(chunk))
	for i, key := range keys {
		b.Add(key, uint64(i+1))
	}
	bt := b.Finish()
	return bt, addHeads(bt, stor.HeapStor(chunk)),
		addEntryHeads(bt, stor.HeapStor(chunk)),
		addSplitHeads(bt, stor.HeapStor(chunk))
}

func TestHeadTree(t *testing.T) {
	rnd := rand.New(rand.NewPCG(1, 2))
	randKey := func() string {
		// few distinct bytes, including zero, so there are lots of equal heads
		b := make([]byte, rnd.IntN(14))
		for i := range b {
			b[i] = "\x00\x01a\xff"[rnd.IntN(4)]
		}
		return string(b)
	}
	keys := []string{""}
	for range 50000 {
		keys = append(keys, randKey())
	}
	slices.Sort(keys)
	keys = slices.Compact(keys)
	bt, ht, et, st := buildHeads(keys)
	assert.T(t).That(bt.treeLevels >= 2)
	for i, key := range keys {
		assert.T(t).This(ht.Lookup(key)).Is(uint64(i + 1))
		assert.T(t).This(et.Lookup(key)).Is(uint64(i + 1))
		assert.T(t).This(st.Lookup(key)).Is(uint64(i + 1))
	}
	for range 50000 {
		key := randKey()
		assert.T(t).This(ht.Lookup(key)).Is(bt.Lookup(key))
		assert.T(t).This(et.Lookup(key)).Is(bt.Lookup(key))
		assert.T(t).This(st.Lookup(key)).Is(bt.Lookup(key))
	}
}

type headShape struct {
	name string
	key  func(i, n int) string
}

// headShapes generate keys similar to the kinds of production indexes
func headShapes() []headShape {
	rnd := rand.New(rand.NewPCG(1, 2))
	num := func(n int) string {
		return core.Pack(core.IntVal(1000 + rnd.IntN(n)).(core.Packable))
	}
	timestamp := func(i int) string { // one every 20 to 40 seconds
		sec := i*30 + rnd.IntN(10)
		return core.Pack(core.NewDate(2020, 1, 1, 0, 0, 0, 0).
			Plus(0, 0, sec/86400, 0, 0, sec%86400, rnd.IntN(1000)))
	}
	day := func(i int) string {
		return core.Pack(core.NewDate(2020, 1, 1+i*30/86400, 0, 0, 0, 0))
	}
	return []headShape{
		{"single", func(i, _ int) string { return timestamp(i) }},
		{"column+key", func(i, n int) string {
			return ixkey.CompKey(num(n/20), timestamp(i))
		}},
		{"composite", func(i, _ int) string {
			return ixkey.CompKey(num(200), day(i), timestamp(i))
		}},
	}
}

// BenchmarkHeads does lookups of random existing keys
func BenchmarkHeads(b *testing.B) {
	rnd := rand.New(rand.NewPCG(1, 2))
	shapes := headShapes()
	for _, shape := range shapes {
		for _, n := range []int{10_000, 5_000_000} {
			keys := make([]string, n)
			for i := range keys {
				keys[i] = shape.key(i, n)
			}
			slices.Sort(keys)
			keys = slices.Compact(keys)
			bt, ht, et, st := buildHeads(keys)
			lookups := make([]string, 1<<20)
			for i := range lookups {
				// clone so reading the keys is sequential
				lookups[i] = string([]byte(keys[rnd.IntN(len(keys))]))
			}
			keys = nil
			name := fmt.Sprintf("%s/%d/", shape.name, n)
			run := func(which string, lookup func(string) uint64) {
				b.Run(name+which, func(b *testing.B) {
					i := 0
					for b.Loop() {
						if lookup(lookups[i&(len(lookups)-1)]) == 0 {
							b.Fatal("not found")
						}
						i++
					}
				})
			}
			run("now", bt.Lookup)
			run("heads", ht.Lookup)
			run("entries", et.Lookup)
			run("split", st.Lookup)
			b.Logf("%s size now %d heads %d entries %d split %d", name,
				bt.stor.Size(), ht.stor.Size(), et.stor.Size(), st.stor.Size())
		}
	}
}

// ------------------------------------------------------------------
// Iteration

// scan formats, for leaf nodes
type scanFormat struct {
	name string
	// build converts a leaf node
	build func(nd leafNode) []byte
	// scan calls fn for each key, like Iterator with a range,
	// i.e. it compares each key to end, without allocating.
	// If keys is true it also builds each key, which allocates.
	scan func(buf []byte, end string, keys bool) (sum uint64)
}

var scanSink string

// before returns whether prefix + a + b < end, without allocating
func before(prefix, a, b []byte, end string) bool {
	for _, part := range [][]byte{prefix, a, b} {
		n := min(len(part), len(end))
		if string(part[:n]) != end[:n] {
			return string(part[:n]) < end[:n]
		}
		if n < len(part) {
			return false
		}
		end = end[n:]
	}
	return end != ""
}

func cat3(x, y, z []byte) string {
	buf := make([]byte, len(x)+len(y)+len(z))
	n := copy(buf, x)
	n += copy(buf[n:], y)
	copy(buf[n:], z)
	return hacks.BStoS(buf)
}

func scanLeaf(nd leafNode, end string, keys bool) (sum uint64) {
	for it := nd.iter(); it.next(); {
		if !before(it.prefix(), it.suffix(), nil, end) {
			break
		}
		sum += it.offset()
		if keys {
			scanSink = it.key()
		}
	}
	return sum
}

var scanFormats = []scanFormat{
	{"now", func(nd leafNode) []byte { return nd },
		func(buf []byte, end string, keys bool) uint64 {
			return scanLeaf(leafNode(buf), end, keys)
		}},
	{"separate", // heads in a separate array, duplicated in the key data
		func(nd leafNode) []byte {
			n := nd.nkeys()
			buf := make([]byte, 1+n*leafHead, 1+n*leafHead+len(nd))
			buf[0] = byte(n)
			for i := range n {
				binary.BigEndian.PutUint32(buf[1+i*leafHead:],
					uint32(head8(nd.suffix(i))>>32))
			}
			return append(buf, nd...)
		},
		func(buf []byte, end string, keys bool) uint64 {
			return scanLeaf(leafNode(buf[1+int(buf[0])*leafHead:]), end, keys)
		}},
	{"entries", // heads in the entries, duplicated in the key data
		func(nd leafNode) []byte { return buildScanEntries(nd, true) },
		func(buf []byte, end string, keys bool) uint64 {
			return scanEntries(buf, end, keys, true)
		}},
	{"split", // heads in the entries, only the rest of the tail in the key data
		func(nd leafNode) []byte { return buildScanEntries(nd, false) },
		func(buf []byte, end string, keys bool) uint64 {
			return scanEntries(buf, end, keys, false)
		}},
}

// buildScanEntries is the entryTree leaf format,
// except that the number of tail bytes that are in the head (0 to 4)
// is in the high 3 bits of the position, which only needs 13 bits.
func buildScanEntries(nd leafNode, dup bool) []byte {
	n := nd.nkeys()
	buf := make([]byte, 1+(n+1)*leafEntry, 2*len(nd)+100)
	buf[0] = byte(n)
	buf = append(append(buf, byte(len(nd.prefix()))), nd.prefix()...)
	for i := range n + 1 {
		e := buf[1+i*leafEntry:]
		if i == n {
			binary.BigEndian.PutUint16(e[leafHead:], uint16(len(buf)))
			break
		}
		tail := nd.suffix(i)
		off := nd.offset(i)
		nh := min(leafHead, len(tail))
		copy(e[:leafHead], tail)
		binary.BigEndian.PutUint16(e[leafHead:], uint16(len(buf)|nh<<13))
		e[leafHead+2] = byte(off >> 32)
		binary.BigEndian.PutUint32(e[leafHead+3:], uint32(off))
		if !dup {
			tail = tail[nh:]
		}
		buf = append(buf, tail...)
	}
	return slices.Clip(slices.Clone(buf))
}

func scanEntries(buf []byte, end string, keys, dup bool) (sum uint64) {
	n := int(buf[0])
	pre := buf[1+(n+1)*leafEntry:]
	prefix := pre[1 : 1+int(pre[0])]
	for i := range n {
		e := buf[1+i*leafEntry : 1+(i+2)*leafEntry]
		p := binary.BigEndian.Uint16(e[leafHead:])
		head := e[:p>>13]
		if dup {
			head = nil
		}
		rest := buf[p&0x1fff : binary.BigEndian.Uint16(e[leafEntry+leafHead:])&0x1fff]
		if !before(prefix, head, rest, end) {
			break
		}
		sum += entryOffset(e[leafHead:])
		if keys {
			if dup {
				scanSink = cat(prefix, rest)
			} else {
				scanSink = cat3(prefix, head, rest)
			}
		}
	}
	return sum
}

// scanLeaves converts the leaves of a btree, contiguous like after a load
func scanLeaves(bt *btree, sf scanFormat) (leaves [][]byte, size int) {
	bt.Walk(func(nd Node) {
		if nd.IsLeaf() {
			b := sf.build(nd.leaf)
			leaves = append(leaves, b)
			size += len(b)
		}
	})
	all := make([]byte, 0, size)
	for i, b := range leaves {
		n := len(all)
		all = append(all, b...)
		leaves[i] = all[n:len(all):len(all)]
	}
	return leaves, size
}

func TestScanFormats(t *testing.T) {
	keys := []string{"", "a", "a\x00", "a\x00\x00\x00\x00", "ab", "abcd", "abcde"}
	for _, prefix := range []string{"", "pre"} {
		var b leafBuilder
		for i, key := range keys {
			b.add(prefix+key, uint64(i+1)<<30)
		}
		nd := b.finish()
		for _, sf := range scanFormats {
			buf := sf.build(nd)
			for i, key := range keys {
				// the range excludes end
				sum := uint64(i*(i+1)/2) << 30
				assert.T(t).Msg(sf.name, i).
					This(sf.scan(buf, prefix+key, true)).Is(sum)
				if i > 0 {
					assert.T(t).This(scanSink).Is(prefix + keys[i-1])
				}
			}
		}
	}
}

// BenchmarkScan is the time per key to iterate through all the keys
func BenchmarkScan(b *testing.B) {
	shapes := headShapes()
	for _, shape := range shapes {
		for _, n := range []int{10_000, 5_000_000} {
			var bt *btree
			{
				keys := make([]string, n)
				for i := range keys {
					keys[i] = shape.key(i, n)
				}
				slices.Sort(keys)
				bldr := NewBuilder(stor.HeapStor(64 * 1024 * 1024))
				for i, key := range slices.Compact(keys) {
					bldr.Add(key, uint64(i+1))
				}
				bt = bldr.Finish()
			}
			for _, sf := range scanFormats {
				leaves, size := scanLeaves(bt, sf)
				for _, keys := range []bool{false, true} {
					what := "offsets"
					if keys {
						what = "keys"
					}
					b.Run(fmt.Sprintf("%s/%d/%s/%s", shape.name, n, what, sf.name),
						func(b *testing.B) {
							b.ReportAllocs()
							li := 0
							for i := 0; i < b.N; {
								sf.scan(leaves[li], "\xff\xff", keys)
								i += int(leaves[li][0])
								if li++; li >= len(leaves) {
									li = 0
								}
							}
							b.ReportMetric(float64(size)/float64(bt.count), "B/key")
						})
				}
			}
		}
	}
}
