// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package core

import (
	"encoding/binary"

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
	return string(convertObjectPackFormat(make([]byte, 0, len(s)+8), s, newForm))
}

// needsPackConvert returns whether the packed value is,
// or contains, a value that is not in the requested form
func needsPackConvert(s string, newForm bool) bool {
	if len(s) < 2 {
		return false
	}
	switch s[0] {
	case PackObject, PackRecord:
		found := false
		forObjectValues(s, func(v string) bool {
			found = needsPackConvert(v, newForm)
			return !found
		})
		return found
	}
	return false
}

// convertObjectPackFormat appends the converted packed object to dst.
// The structure matches SuObject pack/unpackObject.
func convertObjectPackFormat(dst []byte, s string, newForm bool) []byte {
	dst = append(dst, s[0])
	if len(s) <= 1 {
		return dst
	}
	d := pack.NewDecoder(s[1:])
	n := d.VarUint()
	dst = binary.AppendUvarint(dst, n)
	for range n {
		dst = appendConverted(dst, d, newForm)
	}
	n = d.VarUint()
	dst = binary.AppendUvarint(dst, n)
	for range 2 * n { // key, value pairs
		dst = appendConverted(dst, d, newForm)
	}
	return dst
}

func appendConverted(dst []byte, d *pack.Decoder, newForm bool) []byte {
	v := d.Get(int(d.VarUint()))
	switch {
	case !needsPackConvert(v, newForm):
	default:
		v = string(convertObjectPackFormat(nil, v, newForm))
	}
	dst = binary.AppendUvarint(dst, uint64(len(v)))
	return append(dst, v...)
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
