// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package core

import (
	"encoding/binary"
	"slices"
	"strconv"
	"strings"

	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/pack"
)

// Conversion of packed values between the old and new pack formats.
// Used by compact and load-table when the source and destination differ.
// Values nested inside packed objects and records are converted.
// Packed values stored opaquely inside strings (e.g. from Pack())
// are not converted.

// ConvertRecordPackFormat returns the record with packed values
// in the requested form. It returns the original record (no allocation)
// if nothing needs to change.
func ConvertRecordPackFormat(rec Record, newForm bool) Record {
	n := rec.Count()
	i := 0
	for ; i < n; i++ {
		if needsPackConvert(rec.GetRaw(i), newForm) {
			break
		}
	}
	if i >= n {
		return rec
	}
	var rb RecordBuilder
	for j := range n {
		s := rec.GetRaw(j)
		if j >= i {
			s = ConvertPackFormat(s, newForm)
		}
		rb.AddRaw(s)
	}
	return rb.Build()
}

// ConvertPackFormat returns the packed value
// (including values inside objects and records) in the requested form.
// It returns the original string if nothing needs to change.
func ConvertPackFormat(s string, newForm bool) string {
	if !needsPackConvert(s, newForm) {
		return s
	}
	return string(appendConverted(make([]byte, 0, len(s)+8), s, newForm))
}

// isNewTag returns whether a packed value with this first byte
// is in the new format
func isNewTag(first byte) bool {
	return first > PackForward
}

// needsPackConvert returns whether the packed value is,
// or contains, a value that is not in the requested form
func needsPackConvert(s string, newForm bool) bool {
	if s == "" || s[0] == PackForward {
		return false
	}
	if isNewTag(s[0]) != newForm {
		return true
	}
	if PackedIsObject(s) {
		found := false
		forObjectValues(s, func(v string) bool {
			found = needsPackConvert(v, newForm)
			return !found
		})
		return found
	}
	return false
}

// appendConverted appends the packed value s in the requested form to dst
func appendConverted(dst []byte, s string, newForm bool) []byte {
	switch {
	case s == "":
		return dst
	case PackedIsObject(s):
		return convertObjectPackFormat(dst, s, newForm)
	case s[0] == PackForward || isNewTag(s[0]) == newForm:
		return append(dst, s...)
	case PackedIsStr(s):
		str := PackedStr(s)
		if !newForm {
			dst = append(dst, packOldString)
		} else if e := strEscape(str[0]); e != 0 {
			dst = append(dst, e)
		}
		return append(dst, str...)
	case PackedIsDate(s):
		return convertDate(dst, s, newForm)
	case packedNumNeg(s):
		return convertMinus(dst, s, newForm)
	}
	// boolean or positive number, only the tag changes
	return append(append(dst, convertTag(s[0], newForm)), s[1:]...)
}

// convertDate appends the converted packed date or timestamp to dst.
// s must be in the other format. See SuDate.Pack
func convertDate(dst []byte, s string, newForm bool) []byte {
	s = s[1:]
	if newForm {
		assert.That(len(s) >= oldDateBytes && s[0] == 0)
		if len(s) == oldDateBytes { // not a timestamp
			s = strings.TrimRight(s, "\x00")
		}
		dst = append(dst, packDate)
		if s == "" { // NilDate
			return dst
		}
		return append(dst, s[1:]...)
	}
	dst = append(dst, packOldDate, 0)
	dst = append(dst, s...)
	for range newDateBytes - len(s) {
		dst = append(dst, 0)
	}
	return dst
}

// convertMinus appends the converted packed negative number to dst
func convertMinus(dst []byte, s string, newForm bool) []byte {
	start := len(dst) + 2 // skip the tag and exponent
	dst = append(append(dst, convertTag(s[0], newForm)), s[1:]...)
	if len(s) < 3 || PackedIsNegInf(s) {
		return dst // same in both formats
	}
	digits := dst[start:]
	if newForm {
		newNegDigits(digits)
	} else {
		oldNegDigits(digits)
	}
	return dst
}

// convertTag returns the tag of a boolean, number, object, or record
// in the requested form
func convertTag(tag byte, newForm bool) byte {
	if newForm {
		switch tag {
		case packOldFalse:
			return packFalse
		case packOldTrue:
			return packTrue
		case packOldMinus:
			return packMinus
		case packOldPlus:
			return packPlus
		case packOldObject:
			return packObject
		case packOldRecord:
			return packRecord
		}
	} else {
		switch tag {
		case packFalse:
			return packOldFalse
		case packTrue:
			return packOldTrue
		case packMinus:
			return packOldMinus
		case packPlus:
			return packOldPlus
		case packObject:
			return packOldObject
		case packRecord:
			return packOldRecord
		}
	}
	if isNewTag(tag) == newForm {
		return tag
	}
	panic("invalid pack tag " + strconv.Itoa(int(tag)))
}

// convertObjectPackFormat appends the converted packed object to dst.
// The structure matches SuObject pack/unpackObject.
// The result is the same as packing the value in the requested form.
func convertObjectPackFormat(dst []byte, s string, newForm bool) []byte {
	dst = append(dst, convertTag(s[0], newForm))
	if len(s) <= 1 {
		return dst
	}
	d := pack.NewDecoder(s[1:])
	n := d.VarUint()
	dst = binary.AppendUvarint(dst, n)
	for range n {
		dst = appendConvertedMember(dst, d, newForm)
	}
	n = d.VarUint()
	dst = binary.AppendUvarint(dst, n)
	return appendConvertedNamed(dst, d, int(n), newForm)
}

// appendConvertedNamed appends n converted named members,
// sorted by their converted keys, to match SuObject packNamed.
//
// Converting can change the order of keys that are negative numbers
// (see newNegDigits). It can also change the order of keys that are objects
// because they contain the sizes of their members,
// and dates and some strings change size.
func appendConvertedNamed(dst []byte, d *pack.Decoder, n int, newForm bool) []byte {
	type member struct {
		key string
		val string // not converted
	}
	var space [16]member // avoids heap allocation for most objects
	mems := space[:0]
	for range n {
		key := ConvertPackFormat(d.Get(int(d.VarUint())), newForm)
		mems = append(mems, member{key: key, val: d.Get(int(d.VarUint()))})
	}
	slices.SortFunc(mems, func(x, y member) int {
		return strings.Compare(x.key, y.key)
	})
	for i := range mems {
		dst = appendSized(dst, mems[i].key)
		dst = appendSized(dst, ConvertPackFormat(mems[i].val, newForm))
	}
	return dst
}

func appendConvertedMember(dst []byte, d *pack.Decoder, newForm bool) []byte {
	return appendSized(dst, ConvertPackFormat(d.Get(int(d.VarUint())), newForm))
}

func appendSized(dst []byte, s string) []byte {
	dst = binary.AppendUvarint(dst, uint64(len(s)))
	return append(dst, s...)
}

// forObjectValues calls fn for each packed member (list values, keys,
// and named values) of a packed object, stopping if fn returns false
func forObjectValues(s string, fn func(string) bool) {
	if len(s) <= 1 {
		return
	}
	d := pack.NewDecoder(s[1:])
	n := d.VarUint()
	for range n {
		if !fn(d.Get(int(d.VarUint()))) {
			return
		}
	}
	n = d.VarUint()
	for range 2 * n {
		if !fn(d.Get(int(d.VarUint()))) {
			return
		}
	}
}
