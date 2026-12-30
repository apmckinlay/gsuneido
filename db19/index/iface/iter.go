// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package iface

import (
	"fmt"

	"github.com/apmckinlay/gsuneido/db19/index/ixkey"
)

// IterFn is the function type for iterating over ixbuf entries.
type IterFn = func() (key string, off uint64, ok bool)

// Iter is the interface for a Suneido style iterator
// implemented by btree and ixbuf
type Iter interface {
	// Eof returns true if Next hit the end, or Prev hit the beginning.
	// Returns false when rewound, even if the index is empty.
	Eof() bool

	// Modified returns true if the index has been modified.
	// Seek resets modified.
	Modified() bool

	// Cur returns the current key & offset
	// as of the most recent Next, Prev, or Seek
	Cur() (key string, off uint64)

	// Key returns the current key.
	// Returns ixkey.Max when eof (regardless of direction).
	Key() string

	// CompareKey compares the current key to the given key (-1, 0, +1)
	// without allocating. There must be a current key (HasCur).
	CompareKey(key string) int

	Offset() uint64

	HasCur() bool

	// Next advances to the first key > cur
	Next()

	// Prev moves backwards to the first key < cur
	Prev()

	// Rewind resets the iterator
	// so Next gives the first and Prev gives the last
	Rewind()

	// Seek leaves Cur at the first item >= the given key.
	// After Seek, Modified returns false.
	Seek(key string)

	// SeekAll is the same as Seek
	// except it does NOT use the range to set eof
	SeekAll(key string)

	// Range sets the range for the iterator.
	// It also does Rewind.
	Range(Range)

	// SkipScan enables skip-scan mode.
	// prefixRng restricts visited prefix groups; iface.All means unrestricted.
	// suffixRng applies to suffix fields (excluding prefix fields).
	// skipStart must be >= 1
	SkipScan(prefixRng Range, suffixRng Range, skipStart int)
}

// Range specifies (key >= org && key < end)
// For key > org, increment org.
// For key <= end, increment end
type Range struct {
	Org string
	End string
}

var All = Range{Org: ixkey.Min, End: ixkey.Max}

func (r Range) String() string {
	if r.Org == ixkey.Min && r.End == ixkey.Max {
		return "{all}"
	}
	return fmt.Sprintf("%s=>%s", r.Org, r.End)
}

// Key is a key that may be split into a prefix and a suffix,
// so btree keys can be passed around without allocating.
// The parts may alias btree nodes, which is safe because they are immutable.
// Use == only to detect the same key from the same source,
// since equal keys can be split differently.
type Key struct {
	Prefix string
	Suffix string
}

// WholeKey returns a Key that is not split
func WholeKey(key string) Key {
	return Key{Suffix: key}
}

// String returns the complete key. It allocates if the key is split.
func (k Key) String() string {
	return k.Prefix + k.Suffix
}

// State represents the state of an iterator.
type State byte

const (
	Rewound State = iota
	Within
	Eof
)

func (s State) Rewound() bool { return s == Rewound }
func (s State) Within() bool  { return s == Within }
func (s State) Eof() bool     { return s == Eof }

func (s State) String() string {
	switch s {
	case Rewound:
		return "rewound"
	case Within:
		return "within"
	case Eof:
		return "eof"
	default:
		panic("unknown state")
	}
}
