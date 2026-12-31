// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package core

import (
	"cmp"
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

// Packed values start with a type tag,
// except for the special case of a zero length string
// which is encoded as a zero length buffer,
// and strings in the new format, which are usually packed as themselves.
// NOTE: the order is significant, it determines sorting.
//
// There are two formats (see SetNewPackFormat).
// Values are packed in one format, but both are always read.
// The new format tags don't overlap the old ones,
// so a packed value's first byte identifies its format.
// The old tags must stay reserved until support for the old format is dropped
// (once all databases are converted and the Pack builtin uses the new format).
// Note: converting a database does not convert the output of the Pack builtin
// that is stored inside strings.

// The old format tags (database version gsndo004, and the Pack builtin)
const (
	packOldFalse = iota
	packOldTrue
	packOldMinus
	packOldPlus
	packOldString
	packOldDate
	packOldObject
	packOldRecord
	PackForward // lazy forward reference, used by query extend:
)

// an extend col = ident where ident is not a stored field is stored
// as this tag followed by the target name; GetVal/GetRawVal follow
// it on read to resolve the referenced column.
// It is not stored in the database, and is the same in both formats.

// The new format tags (database version gsndo005).
// A string whose first byte is from packStrMin to packStrMax
// is packed as itself.
// Other strings are prefixed with packStrLo or packStrHi.
// Dates are shorter than in the old format, see SuDate.Pack
// 255 is never the first byte (see ixkey.Max).
// The old tags are at the beginning, so reusing them would mean shifting
// the new tags down, and then the first byte would not identify the format.
const (
	packFalse = PackForward + 1 + iota
	packTrue
	packMinus
	packPlus
	packStrLo // for first bytes <= 13
	packStrMin
)

const (
	packStrMax = 242
	packStrHi  = 243 // for first bytes >= 243
	packDate   = 244
	packObject = 245
	packRecord = 246
	// 247 to 254 are reserved for future types (after Record).
	// They are unlikely as the first byte of a string
	// (in UTF-8, 245 and up are never used and 243 and 244 are rare).
	// 255 is reserved for ixkey.Max
)

// encNewFormat returns whether values are packed into buf in the new format
func encNewFormat(buf *pack.Encoder) bool {
	return !buf.OldVersion && newPackFormat.Load()
}

// PackStack is passed down through nested PackSize2 calls
type PackStack struct {
	vals []Value
	// oldVersion forces the old pack format.
	// TODO remove after everyone is running the new version
	oldVersion bool
}

// newFormat returns whether the values are being packed in the new format
func (ps *PackStack) newFormat() bool {
	return !ps.oldVersion && newPackFormat.Load()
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

var packedTrueOld = string([]byte{packOldTrue})
var packedFalseOld = string([]byte{packOldFalse})
var packedZeroOld = string([]byte{packOldPlus})
var packedTrueNew = string([]byte{packTrue})
var packedFalseNew = string([]byte{packFalse})
var packedZeroNew = string([]byte{packPlus})

func packBool(b, newFormat bool) string {
	switch {
	case b && newFormat:
		return packedTrueNew
	case b:
		return packedTrueOld
	case newFormat:
		return packedFalseNew
	}
	return packedFalseOld
}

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
	newFormat := !oldVersion && NewPackFormat()
	switch x {
	case EmptyStr:
		return ""
	case True:
		return packBool(true, newFormat)
	case False:
		return packBool(false, newFormat)
	case Zero:
		if newFormat {
			return packedZeroNew
		}
		return packedZeroOld
	}
	if !oldVersion {
		// avoid the Encoder allocations
		switch s := x.(type) {
		case *SuStrP: // most short strings (see StrVal)
			return PackStr(s.toStr())
		case SuStr:
			CheckStringSize("Pack", PackStrSize(s))
			return PackStr(string(s))
		}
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
	case packOldFalse, packFalse:
		return False
	case packOldTrue, packTrue:
		return True
	case packOldString, packStrLo, packStrHi:
		return StrVal(s[1:])
	case packOldDate, packDate:
		return UnpackDate(s)
	case packOldPlus, packOldMinus, packPlus, packMinus:
		return UnpackNumber(s)
	case packOldObject, packObject:
		return UnpackObject(s)
	case packOldRecord, packRecord:
		return UnpackRecord(s)
	}
	if packStrMin <= s[0] && s[0] <= packStrMax {
		return StrVal(s) // new format string packed as itself
	}
	if name, ok := PackedForward(s); ok {
		// should have been resolved, and should not be in the database
		panic("unexpected PackForward: " + name)
	}
	panic("invalid pack tag " + strconv.Itoa(int(s[0])))
}

// PackedToLower applies str.ToLower to packed strings.
// Other types of values are unchanged.
func PackedToLower(s string) string {
	if !PackedIsStr(s) {
		return s
	}
	// ToLower doesn't change a tag or escape (they aren't letters)
	// or whether a string needs an escape
	return str.ToLower(s)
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
	case packOldFalse, packOldTrue, packFalse, packTrue:
		return ordBool
	case packOldMinus, packOldPlus, packMinus, packPlus:
		return ordNum
	case packOldString:
		return ordStr
	case packOldDate, packDate:
		return ordDate
	case packOldObject, packOldRecord, packObject, packRecord:
		return ordObject
	}
	if packStrLo <= s[0] && s[0] <= packStrHi {
		return ordStr
	}
	panic("unknown")
}

// PackBool returns the packed form of a boolean
func PackBool(b bool) string {
	return packBool(b, NewPackFormat())
}

// UnpackBool returns True or False for a packed boolean,
// and panics for any other packed value
func UnpackBool(s string) Value {
	if len(s) == 1 {
		switch s[0] {
		case packOldTrue, packTrue:
			return True
		case packOldFalse, packFalse:
			return False
		}
	}
	panic("can't convert to boolean")
}

// Packed format helpers --------------------------------------------
//
// Code outside this package should use these helpers rather than
// the Pack tags directly, so the packed format is defined in one place.

// strEscape returns the prefix byte for a (non-empty) string
// in the new format, given its first byte,
// or 0 if the string is packed as itself
func strEscape(first byte) byte {
	if first < packStrMin {
		return packStrLo
	}
	if first > packStrMax {
		return packStrHi
	}
	return 0
}

// PackedIsStr reports whether p is a packed string, including "".
func PackedIsStr(p string) bool {
	return p == "" || p[0] == packOldString ||
		(packStrLo <= p[0] && p[0] <= packStrHi)
}

// PackedStr returns the contents of a packed string.
// p must be a packed string (see PackedIsStr).
func PackedStr(p string) string {
	if p == "" {
		return ""
	}
	switch p[0] {
	case packOldString, packStrLo, packStrHi:
		return p[1:]
	}
	return p // new format string packed as itself
}

// PackStr returns the packed form of a string,
// the same as Pack(SuStr(s)) but without going through an Encoder.
// In the new format it usually returns s itself, without allocating.
func PackStr(s string) string {
	if s == "" {
		return ""
	}
	if !NewPackFormat() {
		return string([]byte{packOldString}) + s
	}
	if e := strEscape(s[0]); e != 0 {
		return string([]byte{e}) + s
	}
	return s
}

// PackStrSize returns the packed size of a string or byte slice.
func PackStrSize[S ~string | ~[]byte](s S) int {
	return packStrSize(s, NewPackFormat())
}

func packStrSize[S ~string | ~[]byte](s S, newFormat bool) int {
	if len(s) == 0 {
		return 0
	}
	if newFormat && strEscape(s[0]) == 0 {
		return len(s)
	}
	return 1 + len(s)
}

// putStrTag appends the tag or escape (if any) for a non-empty string
func putStrTag(buf *pack.Encoder, first byte) {
	if !encNewFormat(buf) {
		buf.Put1(packOldString)
	} else if e := strEscape(first); e != 0 {
		buf.Put1(e)
	}
}

// PutPackedStr appends the packed form of a string to buf.
func PutPackedStr(buf *pack.Encoder, s string) {
	if s != "" {
		putStrTag(buf, s[0])
		buf.PutStr(s)
	}
}

// PutPackedBytes appends the packed form of a byte slice to buf.
func PutPackedBytes(buf *pack.Encoder, b []byte) {
	if len(b) > 0 {
		putStrTag(buf, b[0])
		buf.Put(b)
	}
}

// PackedStrHeaderSize and PutPackedStrHeader are for a caller that writes
// the contents of a packed string itself, directly after the header,
// without knowing its first byte in advance (e.g. stats).
// The contents are read back with PackedStr (e.g. via Record.GetStr).
// In the new format the header is an escape, which is read back
// the same whatever the first byte, but which is not the usual packed form
// for every string, so the result should not be used as an index key.
const PackedStrHeaderSize = 1

func PutPackedStrHeader(buf *pack.Encoder) {
	if encNewFormat(buf) {
		buf.Put1(packStrLo)
	} else {
		buf.Put1(packOldString)
	}
}

// PackedCmpStr compares the packed value p with the packed form of s,
// (in the format of p) without packing s.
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
	if p[0] < PackForward { // old format
		if p[0] != packOldString {
			return cmp.Compare(p[0], packOldString)
		}
		return strings.Compare(p[1:], s)
	}
	if e := strEscape(s[0]); e != 0 {
		if p[0] != e {
			return cmp.Compare(p[0], e)
		}
		return strings.Compare(p[1:], s)
	}
	return strings.Compare(p, s)
}

// PackedIsNum reports whether p is a packed number.
func PackedIsNum(p string) bool {
	if p == "" {
		return false
	}
	switch p[0] {
	case packOldMinus, packOldPlus, packMinus, packPlus:
		return true
	}
	return false
}

// PackedIsDate reports whether p is a packed date.
func PackedIsDate(p string) bool {
	return p != "" && (p[0] == packOldDate || p[0] == packDate)
}

// PackedIsObject reports whether p is a packed object or record.
func PackedIsObject(p string) bool {
	if p == "" {
		return false
	}
	switch p[0] {
	case packOldObject, packOldRecord, packObject, packRecord:
		return true
	}
	return false
}

// PackedIsNegInf reports whether p is a packed negative infinity
func PackedIsNegInf(p string) bool {
	return len(p) == 3 && packedNumNeg(p) && p[1] == 0 && p[2] == 0
}

// Ranges of packed values by type, as [org, end),
// in the current format (see SetNewPackFormat).
// The string range excludes "", which callers must handle separately.

func PackedNumRange() (org, end string) {
	if NewPackFormat() {
		return string([]byte{packMinus}), string([]byte{packPlus + 1})
	}
	return string([]byte{packOldMinus}), string([]byte{packOldPlus + 1})
}

func PackedDateRange() (org, end string) {
	if NewPackFormat() {
		return string([]byte{packDate}), string([]byte{packDate + 1})
	}
	return string([]byte{packOldDate}), string([]byte{packOldDate + 1})
}

func PackedStrRange() (org, end string) {
	if NewPackFormat() {
		return string([]byte{packStrLo}), string([]byte{packStrHi + 1})
	}
	return string([]byte{packOldString}), string([]byte{packOldString + 1})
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
func packStrSize2[S ~string | ~[]byte](s S, stack PackStack) int {
	return packStrSize(s, stack.newFormat())
}

// packStrSizeEnc is PackStrSize for a string packed into buf
func packStrSizeEnc(s string, buf *pack.Encoder) int {
	return packStrSize(s, encNewFormat(buf))
}

// putBoolTag appends a packed boolean
func putBoolTag(buf *pack.Encoder, b bool) {
	newFormat := encNewFormat(buf)
	switch {
	case b && newFormat:
		buf.Put1(packTrue)
	case b:
		buf.Put1(packOldTrue)
	case newFormat:
		buf.Put1(packFalse)
	default:
		buf.Put1(packOldFalse)
	}
}

// putNumTag appends the tag of a packed number
func putNumTag(buf *pack.Encoder, negative bool) {
	newFormat := encNewFormat(buf)
	switch {
	case negative && newFormat:
		buf.Put1(packMinus)
	case negative:
		buf.Put1(packOldMinus)
	case newFormat:
		buf.Put1(packPlus)
	default:
		buf.Put1(packOldPlus)
	}
}

// packedNumNeg reports whether a packed number is negative
func packedNumNeg(p string) bool {
	return p[0] == packOldMinus || p[0] == packMinus
}

// packedNewNeg reports whether a packed number is negative
// and in the new format
func packedNewNeg(p string) bool {
	return p[0] == packMinus
}

// putDateTag appends the tag of a packed date
func putDateTag(buf *pack.Encoder) {
	if encNewFormat(buf) {
		buf.Put1(packDate)
	} else {
		buf.Put1(packOldDate)
	}
}

// putObjectTag appends the tag of a packed object or record
func putObjectTag(buf *pack.Encoder, record bool) {
	newFormat := encNewFormat(buf)
	switch {
	case record && newFormat:
		buf.Put1(packRecord)
	case record:
		buf.Put1(packOldRecord)
	case newFormat:
		buf.Put1(packObject)
	default:
		buf.Put1(packOldObject)
	}
}
