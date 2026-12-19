// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package core

import (
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/apmckinlay/gsuneido/util/pack"
	"github.com/apmckinlay/gsuneido/util/str"
)

// Packable is the interface to packable values
// PackSize should be called prior to Pack
// since Pack methods assume capacity is sufficient
// and because PackSize does nesting limit check
type Packable interface {
	// PackSize returns the size (in bytes) of the packed value.
	// object/record set hash to detect nested changes.
	PackSize(hash *uint64) int
	// PackSize2 is used by object/record to handle nesting
	PackSize2(hash *uint64, stack PackStack) int
	// Pack appends the value to the Encoder
	Pack(hash *uint64, buf *pack.Encoder)
}

// newPackFormat selects the new pack format (database version gsndo005).
// It is set once at startup to match the database
// (by OpenDatabase users, or from the server for a client).
// Packed values are compared as raw bytes in indexes,
// so everything written to one database must use the same format.
var newPackFormat atomic.Bool

// SetNewPackFormat sets whether values are packed in the new format
func SetNewPackFormat(b bool) {
	newPackFormat.Store(b)
}

// NewPackFormat returns whether values are packed in the new format
func NewPackFormat() bool {
	return newPackFormat.Load()
}

// Packed values start with one of the following type tags,
// except for the special case of a zero length string
// which is encoded as a zero length buffer.
// NOTE: this order is significant, it determines sorting
const (
	PackFalse = iota
	PackTrue
	PackMinus
	PackPlus
	PackString
	PackDate
	PackObject
	PackRecord
	PackForward // lazy forward reference, used by query extend:
	// an extend col = ident where ident is not a stored field is stored
	// as this tag followed by the target name; GetVal/GetRawVal follow
	// it on read to resolve the referenced column.
)

// PackStack is passed down through nested PackSize2 calls
type PackStack struct {
	vals []Value
	// oldVersion forces the old pack format.
	// TODO remove after everyone is running the new version
	oldVersion bool
}

func newPackStack() PackStack {
	// initialSize should handle almost all cases without further allocation
	const initialSize = 16
	return PackStack{vals: make([]Value, 0, initialSize)}
}

const nestingLimit = 16

func (ps *PackStack) push(x Value) {
	if len(ps.vals) >= nestingLimit {
		panic("object nesting overflow")
	}
	for _, v := range ps.vals {
		if x == v { // NOTE: == not Equals
			panic("can't pack object/record containing itself")
		}
	}
	ps.vals = append(ps.vals, x)
}

// Note: no pop required because of passing PackStack by value

var PackedTrue = string([]byte{PackTrue})
var PackedFalse = string([]byte{PackFalse})
var packedZero = string([]byte{PackPlus})

// Pack is a convenience function that packs a single Packable.
//
// WARNING: It's possible to get a buffer overflow if a mutable value
// (e.g. object) is modified between/during PackSize and Pack.
func Pack(x Packable) string {
	return packWith(x, false)
}

// PackOld is like PackValue but always uses the old pack format,
// regardless of the database. The result must not be stored as a field value.
//
// TODO remove once everything that reads the output of the Pack builtin
// (older versions, JavaScript client, etc.) accepts the new pack format:
//   - change the Pack and PackSize builtins to use PackValue and PackSize
//   - remove PackOld, PackSizeOldVersion, and packSizeOldVersion
//   - merge packWith back into Pack
//   - remove PackStack.oldVersion (PackStack can go back to being a slice)
//   - remove pack.Encoder.OldVersion
//   - remove any oldVersion checks in PackSize2 and Pack methods
//   - remove TestPackOldVersion
//
// This does not depend on databases being converted,
// the old format must still be supported for them.
func PackOld(v Value) string {
	if p, ok := v.(Packable); ok {
		return packWith(p, true)
	}
	panic("can't pack " + ErrType(v))
}

// PackSizeOld returns the size of the result of PackOldVersion
func PackSizeOld(v Value) int {
	if p, ok := v.(Packable); ok {
		hash := uint64(17)
		return packSizeOld(p, &hash)
	}
	panic("can't pack " + ErrType(v))
}

func packSizeOld(x Packable, hash *uint64) int {
	stack := newPackStack()
	stack.oldVersion = true
	return x.PackSize2(hash, stack)
}

func packWith(x Packable, oldVersion bool) string {
	switch x {
	case EmptyStr:
		return ""
	case True:
		return PackedTrue
	case False:
		return PackedFalse
	case Zero:
		return packedZero
	}
	hash1 := uint64(17)
	var size int
	if oldVersion {
		size = packSizeOld(x, &hash1)
	} else {
		size = x.PackSize(&hash1)
	}
	CheckStringSize("Pack", size)
	buf := pack.NewEncoder(size)
	buf.OldVersion = oldVersion
	hash2 := uint64(17)
	x.Pack(&hash2, buf)
	if hash1 != hash2 || len(buf.Buffer()) != size {
		panic("object modified during packing")
	}
	return buf.String()
}

// Unpack returns the decoded value
func Unpack(s string) Value {
	if len(s) == 0 {
		return EmptyStr
	}
	switch s[0] {
	case PackFalse:
		return False
	case PackTrue:
		return True
	case PackString:
		return StrVal(s[1:])
	case PackDate:
		return UnpackDate(s)
	case PackPlus, PackMinus:
		return UnpackNumber(s)
	case PackObject:
		return UnpackObject(s)
	case PackRecord:
		return UnpackRecord(s)
	default:
		panic("invalid pack tag " + strconv.Itoa(int(s[0])))
	}
}

// PackedToLower applies str.ToLower to packed strings.
// Other types of values are unchanged.
func PackedToLower(s string) string {
	if len(s) == 0 || s[0] != PackString {
		return s
	}
	return str.ToLower(s) // ToLower shouldn't change PackString (4)
}

// PackedCmpLower compares strings with str.CmpLower
// and other values with strings.Compare
func PackedCmpLower(s1, s2 string) int {
	if len(s1) == 0 || s1[0] != PackString || len(s2) == 0 || s2[0] != PackString {
		return strings.Compare(s1, s2)
	}
	return str.CmpLower(s1, s2)
}

func PackedOrd(s string) Ord {
	if s == "" {
		return ordStr
	}
	switch s[0] {
	case PackFalse:
		return ordBool
	case PackTrue:
		return ordBool
	case PackMinus:
		return ordNum
	case PackPlus:
		return ordNum
	case PackString:
		return ordStr
	case PackDate:
		return ordDate
	case PackObject:
		return ordObject
	case PackRecord:
		return ordObject
	}
	panic("unknown")
}

func PackBool(b bool) string {
	if b {
		return PackedTrue
	}
	return PackedFalse
}

func UnpackBool(s string) Value {
	if s == PackedTrue {
		return True
	}
	if s == PackedFalse {
		return False
	}
	panic("can't convert to boolean")
}
