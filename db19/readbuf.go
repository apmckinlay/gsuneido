// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package db19

import (
	"github.com/apmckinlay/gsuneido/db19/index/iface"
)

// readBuf buffers and combines the reads for a transaction,
// because sending the checker a message for every row is slow.
//
// Buffered reads are sent when readBuf is full,
// or along with the transaction's next write, commit, or ReadCount.
// So the checker still gets each transaction's actions in order.
//
// Delaying reads does not miss conflicts because the checker keeps
// committed writes until all the overlapping transactions have ended.
type readBuf struct {
	reads []ckRead
	// nadds is the number of add's since the last take
	nadds int
	// wrote is true if the transaction has done any writes
	wrote bool
}

const (
	// readBufSize is the maximum number of separate ranges to buffer
	readBufSize = 32
	// readBufAdds limits how long a scan can go without sending its reads,
	// so conflicts are still detected reasonably soon.
	readBufAdds = 1000
	// readBufBack is how many ranges back to look for one to extend.
	// More than one handles interleaved iterators e.g. joins.
	// Larger handles more iterators, but makes separate lookups slower.
	readBufBack = 8
)

// add returns true if the buffer should be sent
func (rb *readBuf) add(table string, iIndex int, from, to iface.Key) bool {
	rb.nadds++
	if !rb.extend(table, iIndex, from, to) {
		rb.reads = append(rb.reads,
			ckRead{table: table, index: iIndex, from: from, to: to})
	}
	return len(rb.reads) >= readBufSize || rb.nadds >= readBufAdds
}

// extend adds to an existing range if they share an end point
// i.e. consecutive Next's or Prev's.
// It moves the range to the end so that active scans stay within readBufBack
// e.g. the outer table of a join, when the inner reads are separate ranges.
// It only moves ranges that are getting too far back, to avoid constant moving
// when a few scans are advancing together.
// The other ranges are kept in order (not swapped) because the checker
// needs less memory for sequential reads, and that affects "too many reads".
func (rb *readBuf) extend(table string, iIndex int, from, to iface.Key) bool {
	n := len(rb.reads)
	for i := n - 1; i >= max(0, n-readBufBack); i-- {
		r := &rb.reads[i]
		if r.index != iIndex || r.table != table {
			continue
		}
		if r.to == from {
			r.to = to
		} else if r.from == to {
			r.from = from
		} else {
			continue
		}
		if i < n-readBufBack/2 {
			moved := *r
			copy(rb.reads[i:], rb.reads[i+1:])
			rb.reads[n-1] = moved
		}
		return true
	}
	return false
}

// take removes and returns the buffered reads.
// It joins split keys so that isn't done by the (single threaded) checker.
func (rb *readBuf) take() []ckRead {
	reads := rb.reads
	for i := range reads {
		r := &reads[i]
		r.from = iface.WholeKey(r.from.String())
		r.to = iface.WholeKey(r.to.String())
	}
	rb.reads = nil
	if len(reads) >= readBufSize {
		rb.reads = make([]ckRead, 0, readBufSize) // expect more
	}
	rb.nadds = 0
	return reads
}
