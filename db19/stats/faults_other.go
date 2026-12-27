// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

//go:build !linux

package stats

// majorFaults is only implemented for Linux
func majorFaults() (int64, bool) {
	return 0, false
}
