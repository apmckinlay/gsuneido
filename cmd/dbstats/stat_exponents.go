// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package main

import (
	"fmt"
	"io"

	"github.com/apmckinlay/gsuneido/core"
)

// exponentStat estimates encoding small number exponents in the pack tag,
// which saves the exponent byte.
//
// Tags sort before strings, so to keep numbers in order
// the extra tags have to come out of the bytes that can start an unescaped
// string (new format). i.e. more strings need an escape byte,
// and that cost is subtracted from the saving.
//
// Numbers and strings inside objects are not counted.
type exponentStat struct {
	Base
	recs      int // current record bytes
	nums      int // numbers in records
	zeros     int // numbers that are zero (already just a tag)
	infs      int
	pos, neg  [256]int // non-zero finite numbers in records by exponent + 128
	recSaved  [len(expSchemes)]int
	keySaved  [len(expSchemes)]int // index keys, all fields
	leadSaved [len(expSchemes)]int // the part from the first field of keys
	escapes   [len(expSchemes)]int // extra string escapes in records
}

// expScheme is a way of assigning tags
type expScheme struct {
	pos expRange
	neg expRange
}

// expRange is the exponents (inclusive) that are in the tag for one sign
type expRange struct {
	from, to int
}

var noExps = expRange{0, -1}

func (r expRange) size() int {
	return r.to - r.from + 1
}

func (r expRange) has(exp int) bool {
	return r.from <= exp && exp <= r.to
}

func (r expRange) String() string {
	switch r.size() {
	case 0:
		return "none"
	case 1:
		return fmt.Sprint(r.from)
	}
	return fmt.Sprint(r.from, " to ", r.to)
}

var expSchemes = [...]expScheme{
	{pos: expRange{-4, 4}, neg: noExps},
	{pos: expRange{-4, 4}, neg: expRange{-4, 4}},
	{pos: expRange{-8, 8}, neg: noExps},
	{pos: expRange{-8, 8}, neg: expRange{-8, 8}},
	{pos: expRange{0, 6}, neg: expRange{1, 1}},
}

// extraTags returns the number of additional tags.
// Each sign needs a tag per exponent, and its existing tag has to be split
// into one for smaller exponents and one for larger, to sort correctly.
// Zero can share the smaller tag.
func (es expScheme) extraTags() int {
	n := 0
	for _, r := range []expRange{es.pos, es.neg} {
		if r.size() > 0 {
			n += r.size() + 1
		}
	}
	return n
}

// strMin returns the smallest first byte of a string
// that would not need an escape
func (es expScheme) strMin() int {
	return curStrMin + es.extraTags()
}

// saves returns the bytes saved on a packed value, -1 for an extra escape
func (es expScheme) saves(p string) int {
	if p == "" {
		return 0
	}
	if core.PackedIsNum(p) {
		exp, neg, ok := packedExp(p)
		r := es.pos
		if neg {
			r = es.neg
		}
		if ok && r.has(exp) {
			return 1
		}
	} else if core.PackedIsStr(p) {
		s := core.PackedStr(p)
		if s != "" && curStrMin <= int(s[0]) && int(s[0]) < es.strMin() {
			return -1
		}
	}
	return 0
}

// curStrMin is the smallest first byte of a string
// that doesn't need an escape in the current new format
var curStrMin = func() int {
	oldTag := core.ConvertPackFormat(core.PackStr("x"), false)[:1]
	for c := range 256 {
		if len(core.ConvertPackFormat(oldTag+string([]byte{byte(c)}), true)) == 1 {
			return c
		}
	}
	panic("unreachable")
}()

// minusTags are the first bytes of negative numbers in the old and new formats
var minusTags = func() [2]byte {
	p := core.PackValue(core.IntVal(-1))
	return [2]byte{core.ConvertPackFormat(p, false)[0],
		core.ConvertPackFormat(p, true)[0]}
}()

// packedExp returns the exponent and sign of a packed number.
// ok is false for zero and infinity, which don't have an exponent.
func packedExp(p string) (exp int, neg, ok bool) {
	neg = p[0] == minusTags[0] || p[0] == minusTags[1]
	if len(p) < 3 {
		return 0, neg, false
	}
	xor := byte(0)
	if neg {
		xor = 0xff
	}
	if p[2] == ^xor { // infinity
		return 0, neg, false
	}
	return int(int8(p[1] ^ 0x80 ^ xor)), neg, true
}

func init() {
	Register("exponents", 10, &exponentStat{})
}

func (xs *exponentStat) VisitRecord(_ *Table, r *Record) {
	var saved [len(expSchemes)]int
	for _, p := range r.Fields {
		if core.PackedIsNum(p) {
			xs.addNum(p)
		}
		for i, es := range expSchemes {
			n := es.saves(p)
			saved[i] += n
			if n < 0 {
				xs.escapes[i]++
			}
		}
	}
	size := r.Size()
	xs.recs += size
	for i, n := range saved {
		// recSize because the width of the offsets may change
		xs.recSaved[i] += size - recSize(len(r.Fields), r.Data-n)
	}
}

func (xs *exponentStat) addNum(p string) {
	xs.nums++
	exp, neg, ok := packedExp(p)
	switch {
	case !ok && len(p) == 1:
		xs.zeros++
	case !ok:
		xs.infs++
	case neg:
		xs.neg[exp+128]++
	default:
		xs.pos[exp+128]++
	}
}

func (xs *exponentStat) VisitIndexKey(_ *Table, ix *Index, key string, _ uint64) {
	for f, p := range KeyParts(ix, key) {
		for i, es := range expSchemes {
			n := es.saves(p)
			xs.keySaved[i] += n
			if f == 0 {
				xs.leadSaved[i] += n
			}
		}
	}
}

func (xs *exponentStat) Results(w io.Writer, db *Db) {
	section(w, "Small number exponents in the pack tag")
	fmt.Fprintf(w, "  numbers in records %d (%s of fields), zero %d, infinite %d\n",
		xs.nums, Pct(xs.nums, db.Nfields), xs.zeros, xs.infs)
	fmt.Fprintln(w, "  Non-zero numbers by exponent (1 to 9 is exponent 1, .1 is 0)")
	fmt.Fprintf(w, "    %-10s %12s %7s %12s %7s\n", "exponent", "positive", "", "negative", "")
	const most = 8 // the largest exponent in expSchemes
	row := func(name string, from, to int) {
		pos, neg := 0, 0
		for e := from; e <= to; e++ {
			pos += xs.pos[e+128]
			neg += xs.neg[e+128]
		}
		if pos+neg > 0 {
			fmt.Fprintf(w, "    %-10s %12d %7s %12d %7s\n", name,
				pos, Pct(pos, xs.nums), neg, Pct(neg, xs.nums))
		}
	}
	row(fmt.Sprintf("< %d", -most), -128, -most-1)
	for e := -most; e <= most; e++ {
		row(fmt.Sprint(e), e, e)
	}
	row(fmt.Sprintf("> %d", most), most+1, 127)

	fmt.Fprintln(w, "  Savings are net of extra string escapes")
	fmt.Fprintln(w, "  (overall is records after compaction plus index btrees,")
	fmt.Fprintln(w, "  and excludes the first field of keys, which is mostly in the")
	fmt.Fprintln(w, "  btree node prefix)")
	all := db.Scale(xs.recs) + db.BtreeBytes
	for i, es := range expSchemes {
		fmt.Fprintf(w, "  positive %v, negative %v: %d more tags,\n"+
			"  strings starting with %d to %d need an escape (%d in records)\n",
			es.pos, es.neg, es.extraTags(),
			curStrMin, es.strMin()-1, xs.escapes[i])
		line(w, "records", xs.recs, xs.recs-xs.recSaved[i])
		line(w, "index keys", db.KeyBytes, db.KeyBytes-xs.keySaved[i])
		line(w, "  excluding first", db.KeyBytes,
			db.KeyBytes-xs.keySaved[i]+xs.leadSaved[i])
		line(w, "overall", all,
			all-db.Scale(xs.recSaved[i]+xs.keySaved[i]-xs.leadSaved[i]))
	}
}
