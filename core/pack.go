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

var packedTrue = string([]byte{PackTrue})
var packedFalse = string([]byte{PackFalse})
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
		return packedTrue
	case False:
		return packedFalse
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
	// not PackedIsStr because its extra empty check prevents inlining
	if len(s) == 0 || s[0] != PackString {
		return s
	}
	return str.ToLower(s) // ToLower doesn't change the (non-letter) tag
}

// PackedCmpLower compares strings with str.CmpLower
// and other values with strings.Compare
func PackedCmpLower(s1, s2 string) int {
	if len(s1) == 0 || !PackedIsStr(s1) || len(s2) == 0 || !PackedIsStr(s2) {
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

// PackBool returns the packed form of a boolean
func PackBool(b bool) string {
	if b {
		return packedTrue
	}
	return packedFalse
}

// UnpackBool returns True or False for a packed boolean,
// and panics for any other packed value
func UnpackBool(s string) Value {
	if s == packedTrue {
		return True
	}
	if s == packedFalse {
		return False
	}
	panic("can't convert to boolean")
}

// Packed format helpers --------------------------------------------
//
// Code outside this package should use these helpers rather than
// the Pack tags directly, so the packed format is defined in one place.

// PackedIsStr reports whether p is a packed string, including "".
func PackedIsStr(p string) bool {
	return p == "" || p[0] == PackString
}

// PackedStr returns the contents of a packed string.
// p must be a packed string (see PackedIsStr).
func PackedStr(p string) string {
	if p == "" {
		return ""
	}
	return p[1:]
}

// PackStr returns the packed form of a string,
// the same as Pack(SuStr(s)) but without going through an Encoder.
func PackStr(s string) string {
	if s == "" {
		return ""
	}
	return string([]byte{PackString}) + s
}

// PackStrSize returns the packed size of a string or byte slice.
func PackStrSize[S ~string | ~[]byte](s S) int {
	if len(s) == 0 {
		return 0
	}
	return 1 + len(s)
}

// PutPackedStr appends the packed form of a string to buf.
func PutPackedStr(buf *pack.Encoder, s string) {
	if s != "" {
		buf.Put1(PackString).PutStr(s)
	}
}

// PutPackedBytes appends the packed form of a byte slice to buf.
func PutPackedBytes(buf *pack.Encoder, b []byte) {
	if len(b) > 0 {
		buf.Put1(PackString).Put(b)
	}
}

// PackedStrHeaderSize and PutPackedStrHeader are for a caller that writes
// the contents of a packed string itself, directly after the header,
// without knowing its first byte in advance (e.g. stats).
// The contents are read back with PackedStr (e.g. via Record.GetStr).
const PackedStrHeaderSize = 1

func PutPackedStrHeader(buf *pack.Encoder) {
	buf.Put1(PackString)
}

// PackedCmpStr compares the packed value p with the packed form of s,
// without packing s.
func PackedCmpStr(p, s string) int {
	if s == "" {
		if p == "" {
			return 0
		}
		return +1
	}
	if p == "" {
		return -1
	}
	if p[0] != PackString {
		if p[0] < PackString {
			return -1
		}
		return +1
	}
	return strings.Compare(p[1:], s)
}

// PackedIsNum reports whether p is a packed number.
func PackedIsNum(p string) bool {
	return p != "" && (p[0] == PackMinus || p[0] == PackPlus)
}

// PackedIsDate reports whether p is a packed date.
func PackedIsDate(p string) bool {
	return p != "" && p[0] == PackDate
}

// PackedIsObject reports whether p is a packed object or record.
func PackedIsObject(p string) bool {
	return p != "" && (p[0] == PackObject || p[0] == PackRecord)
}

// PackedIsNegInf reports whether p is a packed negative infinity
func PackedIsNegInf(p string) bool {
	return p == string([]byte{PackMinus, 0, 0})
}

// Ranges of packed values by type, as [org, end).
// The string range excludes "", which callers must handle separately.

func PackedNumRange() (org, end string) {
	return string([]byte{PackMinus}), string([]byte{PackPlus + 1})
}

func PackedDateRange() (org, end string) {
	return string([]byte{PackDate}), string([]byte{PackDate + 1})
}

func PackedStrRange() (org, end string) {
	return string([]byte{PackString}), string([]byte{PackString + 1})
}

// PackForwardTo returns a lazy forward reference to the named column,
// used by query extend (see PackForward).
func PackForwardTo(name string) string {
	return string([]byte{PackForward}) + name
}

// PackedIsForward reports whether p is a forward reference (see PackForward).
func PackedIsForward(p string) bool {
	return p != "" && p[0] == PackForward
}

// PackedForward returns the column name of a forward reference
// and whether p is a forward reference.
func PackedForward(p string) (string, bool) {
	if !PackedIsForward(p) {
		return "", false
	}
	return p[1:], true
}

// Tag helpers for the Packable implementations in this package.
// The PackStack and Encoder arguments carry the format (see PackOld).

// packStrSize2 is PackStrSize for PackSize2
func packStrSize2[S ~string | ~[]byte](s S, _ PackStack) int {
	return PackStrSize(s)
}

// packStrSizeEnc is PackStrSize for a string packed into buf
func packStrSizeEnc(s string, _ *pack.Encoder) int {
	return PackStrSize(s)
}

// putBoolTag appends a packed boolean
func putBoolTag(buf *pack.Encoder, b bool) {
	if b {
		buf.Put1(PackTrue)
	} else {
		buf.Put1(PackFalse)
	}
}

// putNumTag appends the tag of a packed number
func putNumTag(buf *pack.Encoder, negative bool) {
	if negative {
		buf.Put1(PackMinus)
	} else {
		buf.Put1(PackPlus)
	}
}

// packedNumNeg reports whether a packed number is negative
func packedNumNeg(p string) bool {
	return p[0] == PackMinus
}

// putDateTag appends the tag of a packed date
func putDateTag(buf *pack.Encoder) {
	buf.Put1(PackDate)
}

// putObjectTag appends the tag of a packed object or record
func putObjectTag(buf *pack.Encoder, record bool) {
	if record {
		buf.Put1(PackRecord)
	} else {
		buf.Put1(PackObject)
	}
}
