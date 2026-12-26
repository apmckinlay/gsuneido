// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

//go:build !amd64 && !arm64

package tsc

// Read always returns 0 because there is no counter for this architecture.
// i.e. timing only works on amd64 and arm64
func Read() uint64 {
	return 0
}
