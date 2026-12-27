// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

// Package sortlist implements a sorted list that is built incrementally.
// The list is in blocks of blockSize.
// Blocks are individually sorted once they are full.
// Blocks are two-way merged.
// A background goroutine is used to do the sorting and merging concurrently.
// It is not started until the first block is full.
//
// The first block starts small and grows, so small lists are cheap.
//
// Blocks are recycled by merges so we use at most two extra blocks.
//
// Note: Zero is used as a terminator, it must not be added as a value.
package sortlist

import (
	"sort"

	"slices"

	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/bit"
)

const blockSize = 4096

// initialSize is the starting capacity of the first block.
const initialSize = 16

// List blocks are blockSize except that the last one may be shorter,
// in which case it ends with a zero terminator.
type List[T any] struct {
	blocks [][]T
	size   int
}

type void struct{}

type Builder[T any] struct {
	zero func(x T) bool
	less func(x, y T) bool
	// BeforeWorker is optional. If it is set, it is called by Add
	// just before the worker goroutine is started, if it is started.
	// i.e. until then less is only called by the caller's goroutine.
	BeforeWorker func()
	// BeforeSort is optional. If it is set, it is called once for each block
	// just before the block is sorted, and may modify the values.
	// Like less, it is called by the worker for full blocks
	// and by the caller's goroutine (in Finish) for a partial last block,
	// but never by both at the same time.
	BeforeSort func(block []T)
	block      []T       // current block
	work       chan void // send to tell worker there is something to do
	done       chan any  // worker sends nil or error when finished
	zeroBlock  []T
	blocks     [][]T
	free       [][]T
	sorting    bool // sort incrementally
	stopped    bool // work has been closed (by Finish or Abort)
}

// NewSorting returns a new list Builder with incremental sorting.
// WARNING: Add may start a goroutine which must be ended by Finish or Abort.
// Use defer b.Abort() so the worker is ended if there is a panic.
func NewSorting[T any](zero func(x T) bool, less func(x, y T) bool) *Builder[T] {
	return &Builder[T]{less: less, zero: zero, blocks: make([][]T, 0, 4),
		sorting: true}
}

func (b *Builder[T]) startWorker() {
	if b.BeforeWorker != nil {
		b.BeforeWorker()
	}
	b.work = make(chan void)
	// done is buffered so the worker never blocks sending to it,
	// which lets Abort end it regardless of where the builder stopped
	b.done = make(chan any, 1)
	go b.worker()
}

// Abort ends the worker goroutine (if it is still running)
// and waits for it to exit so it no longer references the blocks
// or calls less. It does nothing after Finish so it can be deferred.
func (b *Builder[T]) Abort() {
	if b.done == nil || b.stopped { // not started or already ended
		return
	}
	b.stopped = true
	close(b.work)
	for range b.done { // wait for worker to exit, ignoring any error
	}
	b.blocks = nil
	b.block = nil
	b.free = nil
}

// NewUnsorted returns a new list Builder without sorting.
func NewUnsorted[T any](zero func(x T) bool) *Builder[T] {
	return &Builder[T]{blocks: make([][]T, 0, 4), zero: zero}
}

// Add adds a value to the list.
func (b *Builder[T]) Add(x T) {
	assert.That(!b.zero(x))
	b.push(x)
	if len(b.block) >= blockSize { // block full
		if b.done != nil {
			b.waitWorker()
		} else if b.sorting {
			b.startWorker()
		}
		b.blocks = append(b.blocks, b.block)
		b.block = nil
		if b.sorting {
			b.work <- void{} // signal worker to process this block
		}
	}
}

// push adds to the current block, allocating or growing it if necessary.
// append is not used to grow because it would go past blockSize.
func (b *Builder[T]) push(x T) {
	if len(b.block) >= cap(b.block) {
		n := blockSize
		if len(b.blocks) == 0 { // first block
			n = min(max(initialSize, 4*cap(b.block)), blockSize)
		}
		block := make([]T, len(b.block), n)
		copy(block, b.block)
		b.block = block
	}
	b.block = append(b.block, x)
}

// endBlock terminates the current block and adds it to the list.
func (b *Builder[T]) endBlock() {
	var zero T
	b.push(zero) // terminator
	b.blocks = append(b.blocks, b.block)
	b.block = nil
}

// Finish completes sorting and merging and returns the ordered List.
// No more values should be added after this.
func (b *Builder[T]) Finish() List[T] {
	size := len(b.blocks)*blockSize + len(b.block)
	if !b.sorting {
		if b.block != nil { // partial last block
			b.endBlock()
		}
		return List[T]{blocks: b.blocks, size: size}
	}
	if b.done != nil {
		b.waitWorker()
		b.stopped = true
		close(b.work) // end worker
	}
	if b.block != nil { // partial last block
		if b.less != nil {
			b.sortBlock(b.block)
		}
		b.endBlock()
		b.merges(len(b.blocks))
	}
	b.finishMerges()
	return List[T]{blocks: b.blocks, size: size}
}

// Sort sorts the list by the given compare function.
// It is used to re-sort by a different compare function.
func (b *Builder[T]) Sort(less func(x, y T) bool) {
	b.less = less
	if b.block != nil { // partial last block
		b.endBlock()
	}
	for bi, block := range b.blocks {
		n := blockSize
		if bi == len(b.blocks)-1 {
			if i := slices.IndexFunc(block, b.zero); i >= 0 {
				n = i
			}
		}
		sort.Sort(ablock[T]{block: block, n: n, less: less})
		b.merges(bi + 1) // merge as we sort for better cache use
	}
	b.finishMerges()
}

func (b *Builder[T]) finishMerges() {
	nb := len(b.blocks)
	nb2 := bit.NextPow2(uint(nb))
	for len(b.blocks) < nb2 {
		b.blocks = append(b.blocks, b.getZeroBlock())
		b.merges(len(b.blocks))
	}
	b.blocks = b.blocks[:nb]
}

// waitWorker waits for the worker to finish its previous work.
// It panics if the worker failed or exited (e.g. runtime.Goexit)
// because then the blocks are not completely sorted.
func (b *Builder[T]) waitWorker() {
	err, ok := <-b.done
	if !ok {
		panic("sortlist: worker exited unexpectedly")
	}
	if err != nil {
		panic(err)
	}
}

func (b *Builder[T]) worker() {
	// close lets Abort wait for exit, and lets waitWorker detect an exit
	// that sends nothing (e.g. runtime.Goexit, which recover doesn't catch)
	defer close(b.done)
	defer func() {
		if e := recover(); e != nil {
			b.done <- e
		}
	}()
	for range b.work {
		nb := len(b.blocks)
		b.sortBlock(b.blocks[nb-1])
		b.merges(nb)
		b.done <- nil
	}
}

func (b *Builder[T]) sortBlock(block []T) {
	if b.BeforeSort != nil {
		b.BeforeSort(block)
	}
	sort.Sort(ablock[T]{block: block, n: len(block), less: b.less})
}

func (b *Builder[T]) merges(nb int) {
	bi := nb - 1
	for mergeSize := 1; bi&mergeSize == mergeSize; mergeSize <<= 1 {
		b.merge(nb, mergeSize)
	}
}

func (b *Builder[T]) merge(nb, size int) {
	rightFirst := b.blocks[nb-size][0]
	if b.zero(rightFirst) {
		return // nothing to do
	}
	// the right is not empty so the left blocks are full
	leftLast := b.blocks[nb-size-1][blockSize-1]
	if b.less(leftLast, rightFirst) {
		return // nothing to do
	}
	out := newMergeOutput(b)
	aiter := b.iter(nb-2*size, size)
	biter := b.iter(nb-size, size)
	aval, aok := aiter()
	bval, bok := biter()
	for aok && bok {
		if b.less(aval, bval) {
			out.add(aval)
			aval, aok = aiter()
		} else {
			out.add(bval)
			bval, bok = biter()
		}
	}
	for aok {
		out.add(aval)
		aval, aok = aiter()
	}
	for bok {
		out.add(bval)
		bval, bok = biter()
	}
	if out.i < blockSize {
		// add terminator since recycled blocks aren't zeroed
		var zero T
		out.blocks[len(out.blocks)-1][out.i] = zero
	}
	copy(b.blocks[nb-2*size:], out.blocks)
}

func (b *Builder[T]) iter(startBlock, nBlocks int) func() (T, bool) {
	var zero T
	blocks := b.blocks[startBlock : startBlock+nBlocks]
	bi := 0
	i := -1
	return func() (T, bool) {
		if i+1 < blockSize {
			i++
		} else {
			assert.That(b.zeroBlock == nil || &blocks[bi][0] != &b.zeroBlock[0])
			b.free = append(b.free, blocks[bi]) // recycle block
			if bi+1 < len(blocks) {
				bi++
				i = 0
			} else {
				return zero, false // finished
			}
		}
		if b.zero(blocks[bi][i]) {
			return zero, false
		}
		return blocks[bi][i], true
	}
}

// alloc is used by mergeOutput to recycle blocks
func (b *Builder[T]) alloc() []T {
	nf := len(b.free)
	if nf > 0 {
		block := b.free[nf-1]
		b.free = b.free[:nf-1]
		return block
	}
	return make([]T, blockSize)
}

// getZeroBlock returns an all-zero block used to pad the block list
// to a power of two for merging. It is created lazily.
func (b *Builder[T]) getZeroBlock() []T {
	if b.zeroBlock == nil {
		if len(b.free) == 0 {
			b.zeroBlock = make([]T, blockSize) // already zeroed
		} else {
			b.zeroBlock = b.alloc()
			clear(b.zeroBlock) // recycled blocks aren't zeroed
		}
	}
	return b.zeroBlock
}

// mergeOutput is used to accumulate the result of a merge.
type mergeOutput[T any] struct {
	parent *Builder[T]
	blocks [][]T
	i      int // index in current/last block
}

func newMergeOutput[T any](parent *Builder[T]) *mergeOutput[T] {
	return &mergeOutput[T]{blocks: make([][]T, 0, 4), i: blockSize,
		parent: parent}
}

func (mo *mergeOutput[T]) add(x T) {
	if mo.i >= blockSize {
		mo.blocks = append(mo.blocks, mo.parent.alloc())
		mo.i = 0
	}
	mo.blocks[len(mo.blocks)-1][mo.i] = x
	mo.i++
}

// ablock handles sorting a possibly partial block
type ablock[T any] struct {
	block []T
	less  func(x, y T) bool
	n     int
}

func (ab ablock[T]) Len() int {
	return ab.n
}

func (ab ablock[T]) Swap(i, j int) {
	b := ab.block
	b[i], b[j] = b[j], b[i]
}

func (ab ablock[T]) Less(i, j int) bool {
	b := ab.block
	return ab.less(b[i], b[j])
}

// Iter from Builder returns a function that returns 0 when finished,
// and continues to return 0 if it is called again.
func (b *Builder[T]) Iter() func() T {
	var zero T
	blocks := b.blocks
	if len(blocks) == 0 {
		return func() T { return zero }
	}
	bi := 0
	i := -1
	return func() T {
		if i+1 < blockSize {
			if b.zero(blocks[bi][i+1]) {
				return zero // finished, don't advance so it stays finished
			}
			i++
		} else {
			if bi+1 < len(blocks) {
				bi++
				i = 0
			} else {
				return zero // finished
			}
		}
		return blocks[bi][i]
	}
}

// Iter is used by tempindex
type Iter[T any] struct {
	less   iterLess[T]
	blocks [][]T
	size   int
	i      int
	state
}

type iterLess[T any] func(x T, key []string) bool

type state int

const (
	rewound state = iota
	within
	eof
)

// Iter returns an iterator for the list.
// Warning: The less function (used by seek)
// must be consistent with the sort function.
func (li List[T]) Iter(less iterLess[T]) *Iter[T] {
	return &Iter[T]{blocks: li.blocks, size: li.size, state: rewound, less: less}
}

func (it *Iter[T]) Rewind() {
	it.state = rewound
	it.i = -1
}

func (it *Iter[T]) Next() {
	switch it.state {
	case rewound:
		it.i = 0
		it.state = within
	case eof:
		// do nothing
	default:
		it.i++
	}
	if it.i >= it.size {
		it.state = eof
	}
}

func (it *Iter[T]) Prev() {
	switch it.state {
	case rewound:
		it.i = it.size - 1
		it.state = within
	case eof:
		// do nothing
	default:
		it.i--
	}
	if it.i < 0 {
		it.state = eof
	}
}

func (it *Iter[T]) Eof() bool {
	return it.state == eof
}

func (it *Iter[T]) Cur() T {
	assert.That(it.state == within)
	return it.blocks[it.i/blockSize][it.i%blockSize]
}

// Seek does a binary search to find the first element greater than or equal
func (it *Iter[T]) Seek(key []string) {
	first := 0
	n := it.size
	for n > 0 {
		half := n >> 1
		middle := first + half
		if it.less(it.get(middle), key) {
			first = middle + 1
			n -= half + 1
		} else {
			n = half
		}
	}
	if first >= it.size {
		it.state = eof
		it.i = -1
	} else {
		it.i = first
		it.state = within
	}
}

func (it *Iter[T]) get(i int) T {
	return it.blocks[i/blockSize][i%blockSize]
}
