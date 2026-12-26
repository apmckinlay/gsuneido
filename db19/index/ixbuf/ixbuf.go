// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

// Package ixbuf defines an ordered list ixbuf.T
// with a mutating Insert and a immutable persistent Merge.
// It is designed for intermediate numbers of values, e.g. up to 16k or so.
// It is used mutably for per transaction index buffers
// and immutably for global index buffers.
package ixbuf

import (
	"cmp"
	"fmt"
	"log"
	"strings"

	"github.com/apmckinlay/gsuneido/core/trace"
	"github.com/apmckinlay/gsuneido/db19/index/iface"
	"github.com/apmckinlay/gsuneido/db19/index/ixkey"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/dbg"
)

const Update = 1 << 62
const Delete = 1 << 63
const Insert = 0

const Mask = 0xffffffffff

type T = ixbuf

type ixbuf struct {
	chunks []chunk
	size   int32
	// modCount is used by Iterator to detect modifications.
	// No locking since ixbuf is thread contained when mutable.
	// Incremented by Insert and Clear.
	modCount int32
}

type chunk []slot

type slot struct {
	key string
	off uint64
}

func (ib *ixbuf) Len() int {
	return int(ib.size)
}

func (ib *ixbuf) Clear() {
	ib.size = 0
	ib.chunks = nil
	ib.modCount++
}

// goal is the desired chunk size for a given item count.
// It is chosen so the size of the chunk list is roughly the chunk size.
func goal(n int32) int {
	// add 50% because average size is 2/3 full
	switch {
	case n < 256:
		return 16 + 16/2
	case n < 1024:
		return 32 + 32/2
	case n < 4*1024:
		return 64 + 64/2
	case n < 16*1024:
		return 128 + 128/2
	case n < 64*1024:
		return 256 + 256/2
	default:
		return 512 + 512/2
	}
}

// Insert adds an element. It mutates and is NOT thread-safe.
// off can have the update or delete bit set.
func (ib *ixbuf) Insert(key string, off uint64) (oldoff uint64) {
	if off == 0 {
		panic("ixbuf Insert: offset cannot be zero")
	}
	ib.modCount++
	if len(ib.chunks) == 0 {
		ib.size++
		ib.chunks = make([]chunk, 1, 4)   // ???
		ib.chunks[0] = make([]slot, 1, 8) // ???
		ib.chunks[0][0] = slot{key: key, off: off}
		return
	}
	ci := ib.searchChunks(key)
	c := ib.chunks[ci]
	i := search(ib.chunks[ci], key)

	if i < len(c) && c[i].key == key {
		// already exists, combine
		slot := &c[i]
		slot.off, oldoff = Combine(slot.off, off) // handles update/delete
		if slot.off == 0 {
			ib.remove(ci, i)
		}
		return
	}

	// insert in place
	ib.size++
	c = append(c, slot{})
	ib.chunks[ci] = c
	copy(c[i+1:], c[i:])
	c[i] = slot{key: key, off: off}

	if len(c) > goal(ib.size) {
		// split
		n := len(c)
		at := n / 2
		if i == 0 {
			at = n / 4
		} else if i == len(c)-1 {
			at += n / 4
		}
		left := c[:at] // re-use
		right := make([]slot, n-at)
		copy(right, c[at:])
		ib.chunks[ci] = left
		ib.chunks = append(ib.chunks, nil)
		ci++
		copy(ib.chunks[ci+1:], ib.chunks[ci:])
		ib.chunks[ci] = right
	}
	return
}

func (ib *ixbuf) remove(ci int, i int) {
	c := ib.chunks[ci]
	if len(c) == 1 {
		ib.chunks = append(ib.chunks[:ci], ib.chunks[ci+1:]...)
	} else {
		ib.chunks[ci] = append(c[:i], c[i+1:]...)
	}
	ib.size--
}

func (ib *ixbuf) search(key string) (int, chunk, int) {
	ci := ib.searchChunks(key)
	c := ib.chunks[ci]
	i := search(ib.chunks[ci], key)
	return ci, c, i
}

// searchChunks does a binary search of the first key in each chunk.
// It returns len-1 if the key is greater than all keys.
func (ib *ixbuf) searchChunks(key string) int {
	i, j := 0, len(ib.chunks)
	for i < j {
		h := int(uint(i+j) >> 1) // i ≤ h < j
		c := ib.chunks[h]
		if key > c.lastKey() {
			i = h + 1
		} else {
			j = h
		}
	}
	return min(i, len(ib.chunks)-1)
}

// search does a binary search of one chunk for a key.
// It returns len if the key is greater than all keys in the chunk.
func search(c chunk, key string) int {
	i, j := 0, len(c)
	for i < j {
		h := int(uint(i+j) >> 1) // i ≤ h < j
		if key > c[h].key {
			i = h + 1
		} else {
			j = h
		}
	}
	return i
}

// Update combines if the key exists, otherwise it adds an update entry
func (ib *ixbuf) Update(key string, off uint64) uint64 {
	return ib.Insert(key, off|Update)
}

// Delete combines if the key exists, otherwise it adds a delete tombstone.
func (ib *ixbuf) Delete(key string, off uint64) uint64 {
	return ib.Insert(key, off|Delete)
}

//-------------------------------------------------------------------

const (
	add_update    = 0b_00_01
	add_delete    = 0b_00_10
	update_update = 0b_01_01
	update_delete = 0b_01_10
	delete_add    = 0b_10_00
	// INVALID:
	delete_delete = 0b10_10
	delete_update = 0b10_01
	// add_add    = 0b00_00
	// update_add = 0b01_00
)

func Combine(off1, off2 uint64) (result uint64, oldoff uint64) {
	ops := off1>>60 | off2>>62
	switch ops {
	case add_update: // => add
		result = off2 & Mask
	case add_delete: // => <nil>
		result = 0 // => should be removed
	case update_update: // => update
		result = off2
		oldoff = off1 & Mask
		// oldoff is so tran.Update can detect update,update of same record
	case update_delete: // => delete
		// update_delete needs to keep delete (not return 0)
		// because the add is in another layer
		result = off2
		oldoff = off1 & Mask
		// oldoff is so tran.Delete can detect update,delete of same record
	case delete_add: // => update
		result = off2 | Update
	case delete_delete:
		panic("delete & delete on same record")
	case delete_update:
		panic("delete & update on same record")
	default:
		log.Println("ERROR: ixbuf invalid Combine", OffString(off1), OffString(off2))
		dbg.PrintStack()
		panic("ixbuf invalid Combine")
	}
	return
}

//-------------------------------------------------------------------

// Merge combines several ixbuf's into a new one.
// It does not modify its inputs so it is thread-safe
// as long as the inputs don't change.
// It is immutable persistent and the result may share chunks of the inputs
// so again, the inputs cannot change.
func Merge(ibs ...*ixbuf) *ixbuf {
	assert.That(len(ibs) > 1)
	inputs := make([]input, len(ibs))
	in := make([]*input, 0, len(ibs)) // pointers so sorting is faster
	size, largest := int32(0), int32(0)
	nc := 0
	var single *ixbuf
	for i, ib := range ibs {
		if ib.size == 0 {
			continue
		}
		inputs[i] = input{cur: ib.chunks[0], rest: ib.chunks[1:], layer: i}
		in = append(in, &inputs[i])
		size += ib.size
		largest = max(largest, ib.size)
		nc += len(ib.chunks)
		single = ib
	}
	if len(in) == 0 {
		return &ixbuf{}
	} else if len(in) == 1 {
		return single
	}
	goal := goal(size)
	maxExtra := goal / 2
	if largest <= size/2 {
		// no layer dominates, so assume they are interleaved
		// and most of the slots will be copied
		maxExtra = 2 * goal
	}
	m := merge{goal: goal, minSize: goal / 2, in: in, out: make([]chunk, 0, nc+1),
		extra: min(int(size-largest), maxExtra), total: int(size)}
	return m.merge()
}

type merge struct {
	in      []*input // sorted by first key, then layer
	buf     chunk    // pending output, always our own copy so it can be modified
	out     []chunk
	goal    int // desired maximum chunk size
	minSize int // chunks smaller than this are combined with their neighbors
	extra   int // extra space in buf for keys from the smaller ixbuf's
	total   int // total size of the inputs
	size    int // number of slots in out
}

// input is the remaining part of one of the ixbuf's being merged
type input struct {
	cur     chunk // never empty
	rest    []chunk
	partial bool // true if some of cur has already been output
	layer   int  // the position in the Merge arguments, oldest first
}

// advance skips n chunks of rest and makes the next one current.
// It returns false if there are no more chunks.
func (in *input) advance(n int) bool {
	if n >= len(in.rest) {
		return false
	}
	in.cur, in.rest, in.partial = in.rest[n], in.rest[n+1:], false
	return true
}

// merge repeatedly outputs the run of slots from one input
// that are less than the first keys of all the other inputs.
// The end of the run is found by searching, so when a small ixbuf
// is merged into a large one, most chunks are passed through
// without looking at their keys.
//
// This is similar to a zigzag join, in that the key from one input
// is used to skip ahead in another, except that this is a union,
// so what we skip over is output rather than discarded.
func (m *merge) merge() *ixbuf {
	for i := len(m.in) - 2; i >= 0; i-- {
		reposition(m.in[i:])
	}
	for len(m.in) > 1 {
		if m.run(m.in[0], m.in[1].cur.firstKey()) {
			reposition(m.in)
		} else {
			m.in = m.in[1:] // remove empty input
		}
	}
	in := m.in[0]
	m.addChunk(in.cur, in.partial)
	for _, c := range in.rest {
		m.addChunk(c, false)
	}
	m.flush()
	return &ixbuf{chunks: m.out, size: int32(m.size)}
}

// reposition moves the first input to its correct position.
// The rest must already be sorted.
// Equal keys are ordered by layer so that Combine is done oldest to newest.
func reposition(in []*input) {
	x := in[0]
	key := x.cur.firstKey()
	i := 1
	for ; i < len(in); i++ {
		c := strings.Compare(key, in[i].cur.firstKey())
		if c < 0 || (c == 0 && x.layer < in[i].layer) {
			break
		}
		in[i-1] = in[i]
	}
	in[i-1] = x
}

// run outputs the slots from in that are less than limit.
// If the first key equals limit (a tie) it just outputs the first slot.
// It returns false if the input is now empty.
func (m *merge) run(in *input, limit string) bool {
	if len(in.cur) > 1 && in.cur[1].key >= limit {
		// fast path for when inputs are interleaved, also handles most ties
		return m.addPart(in, 1)
	}
	if in.cur.lastKey() < limit {
		m.addChunk(in.cur, in.partial)
		n := searchLastKeys(in.rest, limit)
		for _, c := range in.rest[:n] {
			m.addChunk(c, false)
		}
		if !in.advance(n) {
			return false
		}
		if in.cur.firstKey() >= limit {
			return true
		}
	}
	// gallop returns 0 if there is a tie
	return m.addPart(in, max(1, gallop(in.cur, limit)))
}

// addPart outputs the first n slots of the current chunk and advances past them.
// It returns false if the input is now empty.
func (m *merge) addPart(in *input, n int) bool {
	if m.buf == nil { // not len 0, reuse buf if its slots were all canceled
		// the rest of cur will probably also end up in buf
		size := len(in.cur)
		m.buf = make(chunk, 0, max(size, min(size+m.extra, 2*m.goal)))
	}
	m.addSlots(in.cur[:n])
	if n == len(in.cur) {
		return in.advance(0)
	}
	in.cur, in.partial = in.cur[n:], true
	return true
}

// gallop is equivalent to search
// but faster when the result is near the beginning
func gallop(c chunk, key string) int {
	i, j := 0, 1
	for j <= len(c) && c[j-1].key < key {
		i = j
		j *= 2
	}
	return i + search(c[i:min(j-1, len(c))], key)
}

// searchLastKeys returns the index of the first chunk with lastKey >= key,
// or len if there is none.
// It gallops so it is fast when the result is near the beginning.
func searchLastKeys(chunks []chunk, key string) int {
	i, j := 0, 1
	for j <= len(chunks) && chunks[j-1].lastKey() < key {
		i = j
		j *= 2
	}
	j = min(j-1, len(chunks))
	for i < j {
		h := int(uint(i+j) >> 1) // i <= h < j
		if chunks[h].lastKey() < key {
			i = h + 1
		} else {
			j = h
		}
	}
	return i
}

// addChunk outputs an entire chunk, sharing it if possible, otherwise copying
func (m *merge) addChunk(c chunk, partial bool) {
	if partial || !m.canShare(c) {
		m.addSlots(c)
		return
	}
	m.flush()
	m.out = append(m.out, c)
	m.size += len(c)
}

// canShare returns whether c can be output as is, after flushing buf
func (m *merge) canShare(c chunk) bool {
	if len(c) < m.minSize {
		return false
	}
	n := len(m.buf)
	if n == 0 {
		return true
	}
	return n >= m.minSize && // else flush would output a small chunk
		m.buf[n-1].key != c[0].key // else we need to combine
}

// addSlots copies slots to buf, combining the first one if necessary
func (m *merge) addSlots(c chunk) {
	if last := len(m.buf) - 1; last >= 0 && m.buf[last].key == c[0].key {
		s := &m.buf[last]
		s.off, _ = Combine(s.off, c[0].off)
		if s.off == 0 {
			m.buf = m.buf[:last]
		}
		c = c[1:]
	}
	// We can only flush here, once we have a larger key.
	// Until then the last slot in buf may need to be combined.
	if len(m.buf)+len(c) > 2*m.goal {
		m.flush()
		// we filled one buffer so assume we will fill another
		m.buf = make(chunk, 0, max(len(c), min(2*m.goal, m.total-m.size)))
	}
	m.buf = append(m.buf, c...)
}

// flush outputs buf, split evenly if it is larger than the goal.
// The output takes over the memory, it is not copied.
func (m *merge) flush() {
	for n := (len(m.buf) + m.goal - 1) / m.goal; n > 0; n-- {
		size := len(m.buf) / n
		m.out = append(m.out, m.buf[:size:size])
		m.size += size
		m.buf = m.buf[size:]
	}
	m.buf = nil
}

func (c chunk) firstKey() string {
	return c[0].key
}

func (c chunk) lastKey() string {
	return c[len(c)-1].key
}

//-------------------------------------------------------------------

// Lookup searches for a key returns its associated offset or 0 if not found.
// Note: It may return offsets with the Delete or Update bits set.
func (ib *ixbuf) Lookup(key string) uint64 {
	if ib.size == 0 {
		return 0
	}
	_, c, i := ib.search(key)
	if i >= len(c) || c[i].key != key {
		return 0
	}
	return c[i].off
}

// RangeCount returns the number of entries with org <= key < end.
func (ib *ixbuf) RangeActivity(org, end string) int {
	if ib.size == 0 || org >= end {
		return 0
	}
	chunks := ib.chunks
	if org <= chunks[0].firstKey() && end > chunks[len(chunks)-1].lastKey() {
		return int(ib.size)
	}
	startChunk := ib.searchChunks(org)
	endChunk := ib.searchChunks(end)
	start := search(chunks[startChunk], org)
	if startChunk == endChunk {
		endPos := search(chunks[startChunk], end)
		if endPos <= start {
			return 0
		}
		return endPos - start
	}
	count := len(chunks[startChunk]) - start
	for ci := startChunk + 1; ci < endChunk; ci++ {
		count += len(chunks[ci])
	}
	count += search(chunks[endChunk], end)
	return count
}

func (ib *ixbuf) RangeApproxDelta(rng iface.Range) int {
	if ib.Len() == 0 {
		return 0
	}
	it := ib.Iterator()
	it.Range(rng)
	delta := 0
	for it.Next(); !it.Eof(); it.Next() {
		off := it.Offset()
		if off&Delete != 0 {
			delta--
		} else if off&Update == 0 {
			delta++
		}
	}
	return delta
}

//-------------------------------------------------------------------

// Iter is used with btree.MergeAndSave
func (ib *ixbuf) Iter() iface.IterFn {
	if ib.size == 0 {
		return func() (string, uint64, bool) {
			return "", 0, false
		}
	}
	ti := 0
	c := ib.chunks[0]
	i := -1
	return func() (string, uint64, bool) {
		i++
		if i >= len(c) {
			if ti+1 >= len(ib.chunks) {
				return "", 0, false
			}
			ti++
			c = ib.chunks[ti]
			i = 0
		}
		slot := c[i]
		return slot.key, slot.off, true
	}
}

//-------------------------------------------------------------------

type Range = iface.Range

// Iterator is a Suneido style iterator for an ixbuf.
type Iterator struct {
	ib *ixbuf
	// rng is the Range of the iterator
	rng       Range
	skipRng   Range // suffix range used by skip-scan mode
	skipStart int   // number of prefix fields
	c         chunk
	// cur is the current key and offset.
	// We need to keep a copy of it because the ixbuf could change.
	cur slot
	// ci, i, and c point to the current slot = ib.chunks[ci][i]
	ci        int
	i         int
	modCount  int32  // gets updated by Seek(All)
	skipGroup string // current prefix group in skip-scan traversal
	state     iface.State
}

var _ iface.Iter = (*Iterator)(nil)

func (ib *ixbuf) Iterator() iface.Iter {
	return &Iterator{ib: ib, modCount: ib.modCount, state: iface.Rewound,
		rng: iface.All}
}

func (it *Iterator) Range(rng Range) {
	it.rng = rng
	it.skipStart = 0
	it.Rewind()
}

// SkipScan enables skip-scan mode (and rewinds).
// prefixRng restricts visited prefix groups; iface.All means unrestricted.
// suffixRng applies to suffix fields (excluding prefix fields).
func (it *Iterator) SkipScan(prefixRng Range, suffixRng Range, skipStart int) {
	assert.That(skipStart > 0)
	it.rng = prefixRng
	it.skipRng = suffixRng
	it.skipStart = skipStart
	it.skipGroup = ""
	it.Rewind()
}

func (it *Iterator) Eof() bool {
	return it.state.Eof()
}

func (it *Iterator) Modified() bool {
	return it.modCount != it.ib.modCount
}

func (it *Iterator) setEof() {
	it.state = iface.Eof
	it.cur = slot{key: ixkey.Max}
}

func (it *Iterator) Cur() (string, uint64) {
	return it.cur.key, it.cur.off
}

func (it *Iterator) Key() string {
	return it.cur.key
}

func (it *Iterator) CompareKey(key string) int {
	return strings.Compare(it.cur.key, key)
}

func (it *Iterator) Offset() uint64 {
	return it.cur.off
}

func (it *Iterator) HasCur() bool {
	return it.state.Within()
}

func (it *Iterator) Next() {
	if it.skipStart != 0 {
		it.skipNext()
		return
	}
	if it.state.Eof() {
		return // stick at eof
	}
	if it.state.Rewound() {
		it.Seek(it.rng.Org)
		return
	}
	it.i++
	if it.i >= len(it.c) {
		if it.ci+1 >= len(it.ib.chunks) {
			it.setEof()
			return
		}
		it.ci++
		it.c = it.ib.chunks[it.ci]
		it.i = 0
	}
	it.cur = it.c[it.i]
	if it.cur.key >= it.rng.End {
		it.setEof()
	}
}

func (it *Iterator) Prev() {
	if it.skipStart != 0 {
		it.skipPrev()
		return
	}
	if it.state.Eof() {
		return // stick at eof
	}
	if it.state.Rewound() {
		it.SeekAll(it.rng.End)
		if it.Eof() || (it.rng.Org <= it.cur.key && it.cur.key < it.rng.End) {
			return
		}
		// Seek goes to >= so fallthrough to do previous
	}
	it.i--
	if it.i < 0 {
		if it.ci <= 0 {
			it.setEof()
			return
		}
		it.ci--
		it.c = it.ib.chunks[it.ci]
		it.i = len(it.c) - 1
	}
	it.cur = it.c[it.i]
	if it.cur.key < it.rng.Org || it.rng.End <= it.cur.key {
		it.setEof()
	}
}

func (it *Iterator) Rewind() {
	it.state = iface.Rewound
	it.skipGroup = ""
}

func (it *Iterator) Seek(key string) {
	if it.skipStart != 0 {
		it.skipSeek(key)
		return
	}
	it.SeekAll(key)
	if it.cur.key < it.rng.Org || it.rng.End <= it.cur.key {
		it.setEof()
	}
}

// skipSeek positions the iterator at the first visible key >= key in skip-scan mode,
// or at the last visible key if no visible key >= key exists.
func (it *Iterator) skipSeek(key string) {
	seekPrefix, seekSuffix := ixkey.SplitPrefixSuffix(key, it.skipStart)
	it.skipGroup = seekPrefix // pre-set group so skipAdvanceToMatch skips re-seeking it
	switch {
	case seekSuffix < it.skipRng.Org:
		it.skipSeekOrg(seekPrefix)
	case seekSuffix >= it.skipRng.End:
		it.skipSeekNext(seekPrefix)
	default:
		it.seekRaw(key)
		if it.state.Within() && it.cur.key < key {
			it.setEof()
		}
	}
	it.skipAdvanceToMatch()
	if !it.state.Within() {
		// No visible key >= key; position at the last visible key
		it.seekRaw(ixkey.Max)
		it.skipGroup = ""
		it.skipRetreatToMatch()
	}
}

func (it *Iterator) SeekAll(key string) {
	if len(it.ib.chunks) == 0 {
		it.setEof()
		return
	}
	it.ci, it.c, it.i = it.ib.search(key)
	it.modCount = it.ib.modCount
	if it.i >= len(it.c) {
		it.i--
	}
	it.cur = it.c[it.i]
	it.state = iface.Within
}

func (it *Iterator) skipNext() {
	switch it.state {
	case iface.Rewound:
		it.seekRaw(it.rng.Org)
	case iface.Within:
		it.advance()
	case iface.Eof:
		return
	}
	it.skipAdvanceToMatch()
}

func (it *Iterator) skipAdvanceToMatch() {
	for it.state.Within() {
		prefix, suffix := ixkey.SplitPrefixSuffix(it.cur.key, it.skipStart)
		if prefix >= it.rng.End {
			it.setEof()
			return
		}
		if prefix != it.skipGroup {
			it.skipGroup = prefix
			if prefix < it.rng.Org {
				it.skipSeekNext(prefix)
				continue
			}
			it.skipSeekOrg(prefix)
			if !it.state.Within() {
				return
			}
			continue
		}
		// prefix == skipGroup
		if prefix < it.rng.Org {
			// handles the initial skipGroup="" colliding with an out-of-range empty prefix
			it.skipSeekNext(prefix)
			continue
		}
		if suffix >= it.skipRng.End {
			it.skipSeekNext(prefix)
			continue
		}
		if suffix >= it.skipRng.Org {
			return
		}
		// suffix < skipRng.Org: seekOrg to skip past keys below the suffix range.
		// This handles the initial skipGroup="" colliding with a valid empty prefix.
		it.skipSeekOrg(prefix)
		if !it.state.Within() {
			return
		}
		continue
	}
}

// skipSeekOrg seeks to the first visible key in group prefix.
func (it *Iterator) skipSeekOrg(prefix string) {
	target := prefix
	if it.skipRng.Org != ixkey.Min {
		target = ixkey.JoinPrefixSuffix(prefix, it.skipStart, it.skipRng.Org)
	}
	it.seekRaw(target)
	if it.cur.key < target { // eof if group has no keys >= Org
		it.setEof()
	}
}

// skipSeekNext seeks past group prefix to the first key of the next group.
// Sets eof if no keys beyond this group exist.
func (it *Iterator) skipSeekNext(prefix string) {
	target := ixkey.JoinPrefixSuffix(prefix, it.skipStart, ixkey.Max)
	it.seekRaw(target)
	if it.cur.key < target { // seekRaw can clamp to the last key
		it.setEof()
	}
}

func (it *Iterator) skipPrev() {
	switch it.state {
	case iface.Rewound:
		it.seekRaw(it.rng.End)
	case iface.Within:
		it.retreat()
	case iface.Eof:
		return
	}
	it.skipRetreatToMatch()
}

func (it *Iterator) skipRetreatToMatch() {
	for it.state.Within() {
		prefix, suffix := ixkey.SplitPrefixSuffix(it.cur.key, it.skipStart)
		if prefix < it.rng.Org {
			it.setEof()
			return
		}
		if prefix != it.skipGroup {
			it.skipGroup = prefix
			if prefix >= it.rng.End {
				it.skipSeekPrevGroup(prefix)
				continue
			}
			it.skipSeekGroupEnd(prefix)
			if !it.state.Within() {
				return
			}
			continue
		}
		if suffix < it.skipRng.Org {
			it.skipSeekPrevGroup(prefix)
			continue
		}
		if suffix < it.skipRng.End {
			return
		}
		// suffix >= skipRng.End: seekGroupEnd to skip past keys above the suffix range.
		// This handles the initial skipGroup="" colliding with a valid empty prefix.
		it.skipSeekGroupEnd(prefix)
		if !it.state.Within() {
			return
		}
		continue
	}
}

// skipSeekGroupEnd seeks to the last visible key in group prefix.
func (it *Iterator) skipSeekGroupEnd(prefix string) {
	target := ixkey.JoinPrefixSuffix(prefix, it.skipStart, it.skipRng.End)
	it.seekRaw(target)
	// seekRaw positions at >= End; back up until inside this group's range
	for it.state.Within() {
		p2, s2 := ixkey.SplitPrefixSuffix(it.cur.key, it.skipStart)
		if p2 > prefix || (p2 == prefix && s2 >= it.skipRng.End) {
			it.retreat()
			continue
		}
		return
	}
}

// skipSeekPrevGroup seeks to the last key of the group before prefix.
func (it *Iterator) skipSeekPrevGroup(prefix string) {
	it.seekRaw(prefix)
	if it.cur.key >= prefix { // position before the start of group prefix
		it.retreat()
	}
}

// seekRaw positions the iterator at the first key >= target without range checks.
func (it *Iterator) seekRaw(key string) {
	it.SeekAll(key)
}

// advance moves to the next slot without range checks.
func (it *Iterator) advance() {
	it.i++
	if it.i >= len(it.c) {
		if it.ci+1 >= len(it.ib.chunks) {
			it.setEof()
			return
		}
		it.ci++
		it.c = it.ib.chunks[it.ci]
		it.i = 0
	}
	it.cur = it.c[it.i]
}

// retreat moves to the previous slot without range checks.
func (it *Iterator) retreat() {
	it.i--
	if it.i < 0 {
		if it.ci <= 0 {
			it.setEof()
			return
		}
		it.ci--
		it.c = it.ib.chunks[it.ci]
		it.i = len(it.c) - 1
	}
	it.cur = it.c[it.i]
}

//-------------------------------------------------------------------

func (ib *ixbuf) String() string {
	var sb strings.Builder
	sep := ""
	for _, c := range ib.chunks {
		for _, s := range c {
			sb.WriteString(sep)
			sep = " "
			sb.WriteString(s.String())
		}
	}
	return sb.String()
}

func (ib *ixbuf) Print() {
	fmt.Println("<<<------------------------")
	for i, c := range ib.chunks {
		if i > 0 {
			fmt.Println("+++")
		}
		c.print()
	}
	fmt.Println("------------------------>>>")
}

func (c chunk) print() {
	for _, s := range c {
		fmt.Print(" " + s.String())
	}
}

// OffString is for debugging
func OffString(off uint64) string {
	var s string
	switch off &^ Mask {
	case 0:
		s = "+"
	case Update:
		s = "="
	case Delete:
		s = "-"
	default:
		s += fmt.Sprintf("BAD BITS %b", off>>60)
	}
	return s + trace.Number(off&Mask)
}

func (s slot) String() string {
	return s.key + OffString(s.off)
}

// Check verifies that the keys are in order and there are no duplicates
func (ib *ixbuf) Check() {
	n := 0
	prev := ""
	for _, c := range ib.chunks {
		assert.That(len(c) > 0)
		for _, s := range c {
			switch cmp.Compare(prev, s.key) {
			case 0:
				panic("ixbuf: invalid duplicate key: " + prev)
			case 1:
				panic("ixbuf: out of order " + prev + " " + s.key)
			}
			prev = s.key
			n++
		}
	}
	assert.That(int(ib.size) == n)
}
