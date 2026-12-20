// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

// Package ixkey handles specifying and encoding index key strings
// that are directly comparable.
// Single field index keys are not encoded.
// But a single value for a multi-field index still needs to be encoded.
//
// There are two formats (see SetNewFormat):
//   - old: fields are separated by 0,0 and zero bytes are encoded as 0,1
//   - new: fields are separated by a single 0 and zero bytes are encoded as 0,ff
//
// The new format depends on no field value starting with 0xff,
// otherwise a separator followed by a value would look like an encoded zero.
// This is true for packed values.
// The exception is Max, see the note there.
//
// Normally the values will be packed,
// but this is not required as long as they compare directly
// and do not start with 0xff.
// If a resulting entry is longer than maxEntry it will panic.
package ixkey

import (
	"fmt"
	"slices"
	"strings"
	"sync/atomic"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/hacks"
	"github.com/apmckinlay/gsuneido/util/slc"
)

const Min = ""

// Max is larger than any key.
// It is only used in memory (e.g. for range ends), it is never stored.
//
// Technically there is no maximum key string.
// However, in practice keys are packed values, encoded when composite.
// Packed values start with a small type byte so 0xff will be larger.
// And 0xff will be larger than any ascii strings.
//
// NOTE: In the new format, a separator followed by Max
// is the same bytes as an encoded zero.
// The ordering is still correct, but it will not decode as a separate field.
const Max = "\xff"

const (
	sepOld = "\x00\x00"
	sepNew = "\x00"
	// esc follows a zero byte that is part of a value
	escOld = 1
	escNew = 0xff
)

// readNew and writeNew select the new key format.
// They match the database, except that compact converts from one to the other.
var readNew, writeNew atomic.Bool

// SetNewFormat sets whether to use the new key format.
// write is for Spec.Key i.e. the keys that are stored in indexes.
// read is for everything else, including building keys to search for.
// It is called when a database is created or opened.
func SetNewFormat(read, write bool) {
	readNew.Store(read)
	writeNew.Store(write)
}

// NewFormat returns the current settings, see SetNewFormat
func NewFormat() (read, write bool) {
	return readNew.Load(), writeNew.Load()
}

// Sep returns the field separator for the read format
func Sep() string {
	return separator(readNew.Load())
}

func separator(newFormat bool) string {
	if newFormat {
		return sepNew
	}
	return sepOld
}

// NextSep returns the index of the next separator at or after i, or -1.
// i must be at the start of a field.
func NextSep(s string, i int) int {
	return nextSep(s, i, readNew.Load())
}

func nextSep(s string, i int, newFormat bool) int {
	if !newFormat {
		j := strings.Index(s[i:], sepOld)
		if j == -1 {
			return -1
		}
		return i + j
	}
	for {
		j := strings.IndexByte(s[i:], 0)
		if j == -1 {
			return -1
		}
		i += j
		if i+1 >= len(s) || s[i+1] != escNew {
			return i
		}
		i += 2 // skip escaped zero
	}
}

// split returns the (still encoded) fields
func split(comp string) []string {
	newFormat := readNew.Load()
	sepLen := len(separator(newFormat))
	var parts []string
	pos := 0
	for {
		i := nextSep(comp, pos, newFormat)
		if i == -1 {
			return append(parts, comp[pos:])
		}
		parts = append(parts, comp[pos:i])
		pos = i + sepLen
	}
}

// unescape decodes a single field
func unescape(s string) string {
	if readNew.Load() {
		return strings.ReplaceAll(s, "\x00\xff", "\x00")
	}
	return strings.ReplaceAll(s, "\x00\x01", "\x00")
}

// trimSeps removes trailing separators (empty fields)
func trimSeps(s string, newFormat bool) string {
	if newFormat {
		// an encoded zero ends in 0xff so trailing zeros must be separators
		return strings.TrimRight(s, sepNew)
	}
	for strings.HasSuffix(s, sepOld) {
		s = s[:len(s)-len(sepOld)]
	}
	return s
}

// TrimSeps removes trailing separators (empty fields)
func TrimSeps(s string) string {
	return trimSeps(s, readNew.Load())
}

const maxEntry = 4096 // ???

// Spec specifies the field(s) in an index key
type Spec struct {
	// Fields specifies the fields in the key.
	Fields []int
	// Fields2 is used for unique indexes (that allow multiple empty keys).
	// It will only be used if all of the Fields value are empty.
	Fields2 []int
}

func (spec *Spec) String() string {
	return fmt.Sprint("ixspec ", spec.Fields, ",", spec.Fields2)
}

// Encoder builds keys incrementally. Zero value is ready to use.
// Note: Do not use this for single field keys - they should not be encoded.
type Encoder struct {
	buf []byte
}

// Add appends a field value
func (e *Encoder) Add(fld string) {
	Cksize(len(e.buf) + len(fld))
	newFormat := readNew.Load()
	if e.buf == nil {
		e.buf = make([]byte, 0, 2*(len(fld)+2))
	} else {
		e.buf = append(e.buf, separator(newFormat)...)
	}
	e.buf = encode(e.buf, fld, newFormat)
}

// String returns the key and resets the Encoder to be empty.
// Trailing field separators (empty fields) are trimmed.
func (e *Encoder) String() string {
	s := hacks.BStoS(e.buf)
	e.buf = nil // reset
	return TrimSeps(s)
}

func (e *Encoder) Dup() *Encoder {
	return &Encoder{buf: slc.Clone(e.buf)}
}

func CompKey(vals ...string) string {
	var enc Encoder
	for _, v := range vals {
		enc.Add(v)
	}
	return enc.String()
}

// Key builds a key from a data Record using a Spec.
func (spec *Spec) Key(rec Record) string {
	assert.That(spec.Fields != nil)
	fields := spec.Fields
	if len(fields) == 0 {
		return ""
	}
	if !spec.Encodes() {
		return Cklen(getRaw(rec, fields[0])) // don't need to encode single field keys
	}
	n := 0
	lastNonEmpty := -1
	for i, field := range fields {
		fldlen := fieldLen(rec, field)
		if fldlen > 0 {
			lastNonEmpty = i
		}
		n += fldlen
	}
	if lastNonEmpty == -1 { // fields all empty
		if len(spec.Fields2) == 0 {
			return ""
		}
		for _, field := range spec.Fields2 {
			n += fieldLen(rec, field)
		}
	} else {
		fields = fields[:lastNonEmpty+1]
	}
	newFormat := writeNew.Load()
	sep := separator(newFormat)
	n += len(sep) * len(fields) // for separators (one extra)
	n += n / 16                 // allow for some escapes
	Cksize(n)
	buf := make([]byte, 0, n)
	if lastNonEmpty == -1 {
		for range fields {
			buf = append(buf, sep...)
		}
		fields = spec.Fields2
	}
	for i, f := range fields {
		if i > 0 {
			buf = append(buf, sep...)
		}
		buf = encode(buf, getRaw(rec, f), newFormat)
	}
	return hacks.BStoS(buf)
}

// HasObject returns whether any of the key's fields are objects or records.
// Their packed form does not compare the same as the values,
// so index lookups and ranges may be incorrect.
//
// Fields2 is not checked because it is the fields of a key,
// which will have its own index.
func (spec *Spec) HasObject(rec Record) bool {
	for _, f := range spec.Fields {
		if f < 0 {
			f = -f - 2 // _lower!
		}
		s := rec.GetRaw(f)
		if s != "" && (s[0] == PackObject || s[0] == PackRecord) {
			return true
		}
	}
	return false
}

func Cklen(s string) string {
	Cksize(len(s))
	return s
}

func Cksize(n int) {
	if n > maxEntry {
		panic(fmt.Sprintf("index entry too large (%d > %d)", n, maxEntry))
	}
}

// Encodes returns whether the Spec requires encoding.
func (spec *Spec) Encodes() bool {
	return len(spec.Fields) > 1 || len(spec.Fields2) > 0
}

// Encode encodes a single field value, using the read format
func Encode(s string) string {
	if found := strings.Contains(s, "\x00"); !found {
		return s
	}
	buf := make([]byte, 0, len(s)+4)
	buf = encode(buf, s, readNew.Load())
	return hacks.BStoS(buf)
}

// encode appends encoded b to buf and returns resulting buf
func encode(buf []byte, b string, newFormat bool) []byte {
	esc := byte(escOld)
	if newFormat {
		esc = escNew
	}
	for len(b) > 0 {
		i := strings.IndexByte(b, 0)
		if i == -1 { // no zero bytes
			buf = append(buf, b...)
			break
		}
		// b[i] == 0
		i++
		buf = append(buf, b[:i]...) // copy up to and including zero
		buf = append(buf, esc)
		b = b[i:]
	}
	return buf
}

func fieldLen(rec Record, field int) int {
	if field < 0 {
		field = -field - 2 // _lower!
	}
	return len(rec.GetRaw(field))
}

// getRaw does Record.GetRaw and truncates and handles _lower! fields
func getRaw(rec Record, field int) string {
	if field >= 0 {
		return rec.GetRaw(field)
	}
	field = -field - 2 // _lower!
	return PackedToLower(rec.GetRaw(field))
}

// Compare compares the specified fields of the two records
// without building keys for them
func (spec *Spec) Compare(r1, r2 Record) int {
	empty := true
	for _, f := range spec.Fields {
		var x1, x2 string
		var cmp int
		if f < 0 { // _lower!
			f = -f - 2
			x1 = r1.GetRaw(f)
			x2 = r2.GetRaw(f)
			cmp = PackedCmpLower(x1, x2)
		} else {
			x1 = r1.GetRaw(f)
			x2 = r2.GetRaw(f)
			cmp = strings.Compare(x1, x2)
		}
		if cmp != 0 {
			return cmp
		}
		if x1 != "" || x2 != "" {
			empty = false
		}
	}
	if empty {
		for _, f := range spec.Fields2 {
			// NOTE: assumes fields2 will not be _lower!
			if cmp := strings.Compare(r1.GetRaw(f), r2.GetRaw(f)); cmp != 0 {
				return cmp
			}
		}
	}
	return 0
}

// Trunc returns a new Spec with Fields shortened to n fields.
// n must be less than len(fields). Fields2 is dropped.
func (spec *Spec) Trunc(n int) *Spec {
	return &Spec{Fields: spec.Fields[:n]}
}

func (spec *Spec) Equal(other *Spec) bool {
	return slices.Equal(spec.Fields, other.Fields) &&
		slices.Equal(spec.Fields2, other.Fields2)
}

// Decode returns the field values.
// NOTE: In the new format, for a range bound that ends in Max
// the last value will have a trailing zero byte instead of a separate Max.
func Decode(comp string) []string {
	if comp == "" {
		return nil
	}
	parts := split(comp)
	for i, p := range parts {
		parts[i] = unescape(p)
	}
	return parts
}

// Decode1 is like Decode but returns only the i'th substring
func Decode1(comp string, i int) string {
	if comp == "" || i < 0 {
		return ""
	}
	// Find the i'th separator without splitting
	newFormat := readNew.Load()
	sepLen := len(separator(newFormat))
	pos := 0
	for range i {
		sepPos := nextSep(comp, pos, newFormat)
		if sepPos == -1 {
			return "" // not enough fields
		}
		pos = sepPos + sepLen
	}
	// Find the end of the i'th field (next separator or end of string)
	end := nextSep(comp, pos, newFormat)
	if end == -1 {
		end = len(comp)
	}
	return unescape(comp[pos:end])
}

func DecodeValues(comp string) []Value {
	if comp == "" {
		return nil
	}
	parts := split(comp)
	result := make([]Value, len(parts))
	for i, p := range parts {
		s := unescape(p)
		if s == Max {
			result[i] = StrVal("<max>")
		} else {
			result[i] = Unpack(s)
		}
	}
	return result
}

// String displays a packed key.
// It assumes if there are no separators that it is not encoded
// which is usually, but not always, correct.
func String(comp string) string {
	var sb strings.Builder
	parts := split(comp)
	if len(parts) == 1 {
		return Unpack(parts[0]).String()
	}
	sep := ""
	for _, s := range parts {
		sb.WriteString(sep)
		sep = ","
		sb.WriteString(Unpack(unescape(s)).String())
	}
	return sb.String()
}

// HasPrefix is prefix by field.
// i.e. the prefix must be followed by a field separator (or at the end)
func HasPrefix(s, prefix string) bool {
	sn := len(s)
	pn := len(prefix)
	if sn < pn || s[0:pn] != prefix { // byte-wise prefix
		return false
	}
	if sn == pn {
		return true
	}
	if readNew.Load() {
		return s[pn] == 0 && (sn == pn+1 || s[pn+1] != escNew)
	}
	return strings.HasPrefix(s[pn:], sepOld)
}

// SplitPrefixSuffix splits a composite key into a prefix of n fields and the rest.
// If the key has fewer than n fields (e.g. trailing empty fields trimmed),
// the entire key is returned as prefix and suffix is "".
// Trailing separators (empty fields) are trimmed from the prefix,
func SplitPrefixSuffix(key string, n int) (prefix, suffix string) {
	assert.That(n > 0)
	newFormat := readNew.Load()
	sepLen := len(separator(newFormat))
	for pos := 0; ; {
		i := nextSep(key, pos, newFormat)
		if i == -1 {
			break
		}
		pos = i + sepLen
		if n--; n == 0 {
			key, suffix = key[:i], key[pos:]
			break
		}
	}
	return trimSeps(key, newFormat), suffix
}

// JoinPrefixSuffix is the inverse of SplitPrefixSuffix.
// It reconstructs a seek target by joining prefix and suffix with the correct
// number of Sep bytes. The prefix may have fewer than n-1 separators
// (trailing empty fields trimmed), so missing separators are added.
// This ensures the target is within the correct group's key namespace.
func JoinPrefixSuffix(prefix string, n int, suffix string) string {
	assert.That(n > 0)
	newFormat := readNew.Load()
	sep := separator(newFormat)
	sepsToAdd := n
	for i := nextSep(prefix, 0, newFormat); i != -1; i = nextSep(prefix, i+len(sep), newFormat) {
		sepsToAdd--
	}
	assert.That(sepsToAdd > 0)
	buf := make([]byte, 0, len(prefix)+sepsToAdd*len(sep)+len(suffix))
	buf = append(buf, prefix...)
	for range sepsToAdd {
		buf = append(buf, sep...)
	}
	buf = append(buf, suffix...)
	return hacks.BStoS(buf)
}

// Make builds a key for cols from a Row and Header
func Make(row Row, hdr *Header, cols []string, th *Thread, st *SuTran) string {
	if len(cols) == 1 { // WARNING: only correct for keys
		return Cklen(row.GetRawVal(hdr, cols[0], th, st))
	}
	rr := NewRowRec(row, hdr, th, st)
	enc := Encoder{}
	for _, col := range cols {
		enc.Add(rr.GetRawVal(col))
	}
	return enc.String()
}

// TruncFunc returns a specialized function
// that converts a key from spec1 to spec2
// i.e. possibly removing fields, possibly decoding
// - spec1 length >= spec2 length
// - spec2 must not have Fields2 (foreign keys must point to keys)
// - trailing separators (empty fields) are trimmed, to match Spec.Key
func TruncFunc(spec1, spec2 Spec) func(string) string {
	assert.That(len(spec2.Fields2) == 0)

	// Single field to single field - both don't encode
	if !spec1.Encodes() && !spec2.Encodes() {
		return func(s string) string { return s }
	}

	// Multi-field to single field - decode first field
	if !spec2.Encodes() {
		return func(s string) string { return Decode1(s, 0) }
	}

	// Both multi-field with same number of fields
	// (Fields2 is an extra suffix that must be removed)
	if len(spec1.Fields) == len(spec2.Fields) && len(spec1.Fields2) == 0 {
		return func(s string) string { return s }
	}

	// Multi-field to multi-field, removing trailing fields
	n := len(spec2.Fields)
	newFormat := readNew.Load()
	sepLen := len(separator(newFormat))
	return func(comp string) string {
		pos := 0
		for range n - 1 {
			sepPos := nextSep(comp, pos, newFormat)
			if sepPos == -1 {
				return comp
			}
			pos = sepPos + sepLen
		}
		end := nextSep(comp, pos, newFormat)
		if end == -1 {
			return comp
		}
		return trimSeps(comp[:end], newFormat)
	}
}
