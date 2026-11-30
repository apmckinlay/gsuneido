// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package nocopy

// Marker implements sync.Locker so `go vet` flags value copies.
// Embed it as `_ nocopy.Marker` in structs that must not be copied.
type Marker struct{}

func (*Marker) Lock()   {}
func (*Marker) Unlock() {}
