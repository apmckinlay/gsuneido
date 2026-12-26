// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package tsc

// Read returns the current value of the virtual counter (CNTVCT_EL0).
// Its frequency is fixed but varies by machine, e.g. 1 GHz on an Apple M4.
// Where it is lower, very short intervals may read as zero.
func Read() uint64
