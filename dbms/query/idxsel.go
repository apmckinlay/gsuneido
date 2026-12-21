// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	"strconv"
	"strings"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19/index/iface"
	"github.com/apmckinlay/gsuneido/db19/index/ixkey"
	"github.com/apmckinlay/gsuneido/util/str"
)

// idxSel specifies usage of a single index
type idxSel struct {
	index   []string
	encoded bool
	mode    byte

	singleton bool

	// prefix points/ranges
	prefixLen    int
	prefixRanges []pointRange
	prefixFrac   float64 // from index probe

	// skip scan range
	skipStart int // indexes into fields
	skipLen   int
	skipRange pointRange

	// hasDataFilter is where expressions that are not covered by the index
	hasDataFilter  bool
	hasIndexFilter bool
	coveredExprs   []int // predicate positions for range and index filters

	// indexRangeFrac is the fraction of the index
	// that is selected by the prefix and skip pointRange
	// It reduces the amount of the index that must be iterated.
	// indexRangeFrac includes prefixFrac
	indexRangeFrac float64

	// indexFilterFrac is the fraction of the index
	// that is selected by the indexFilter
	// It reduces the number of data rows that need to be filtered.
	indexFilterFrac float64
}

// coveredCount returns the number of predicates covered by the index
// range or index filter. It is nil safe (no idxSel means nothing is covered).
func (is *idxSel) coveredCount() int {
	if is == nil {
		return 0
	}
	return len(is.coveredExprs)
}

func (is *idxSel) HasSkipScan() bool {
	return is.skipStart > 0
}

func (is *idxSel) RangeCols() []string {
	var cols []string
	for i, col := range is.index {
		if i < is.prefixLen || (i >= is.skipStart && i < is.skipStart+is.skipLen) {
			cols = append(cols, col)
		}
	}
	return cols
}

func (is *idxSel) String() string {
	sb := &strings.Builder{}
	sb.WriteString(str.Join("(,)", is.index))

	if is.prefixLen > 0 {
		prefixCols := is.index
		sb.WriteString(" ")
		sb.WriteString(str.Join(",", prefixCols[:is.prefixLen]))
		sb.WriteString(":")
		sep := " <"
		for _, pr := range is.prefixRanges {
			sb.WriteString(sep)
			showKey(sb, is.encoded, pr.Org)
			if pr.isRange() {
				sb.WriteString("..")
				showKey(sb, is.encoded, pr.End)
			}
			sep = " | "
		}
		if sep != " <" {
			sb.WriteString(">")
		}
	}
	if is.singleton {
		sb.WriteString(" = singleton")
	} else {
		if is.skipStart > 0 {
			skipCols := is.index
			sb.WriteString(" +")
			sb.WriteString(str.Join(",", skipCols[is.skipStart:is.skipStart+is.skipLen]))
			sb.WriteString(": <")
			showKey(sb, is.encoded, is.skipRange.Org)
			if is.skipRange.isRange() {
				sb.WriteString("..")
				showKey(sb, is.encoded, is.skipRange.End)
			}
			sb.WriteString(">")
		}
		sb.WriteString(" =")
		if is.prefixLen > 0 {
			sb.WriteString(" pr: ")
			sb.WriteString(fracStr(is.prefixFrac))
		}
		if is.indexRangeFrac != 0 && is.indexRangeFrac != 1 &&
			is.indexRangeFrac != is.prefixFrac {
			sb.WriteString(" ir: ")
			sb.WriteString(fracStr(is.indexRangeFrac))
		}
		if is.hasIndexFilter {
			sb.WriteString(" if: ")
			sb.WriteString(fracStr(is.indexFilterFrac))
		}
		if is.hasDataFilter {
			sb.WriteString(" df")
		}
	}
	return sb.String()
}

// fracStr formats a fraction to 2 significant digits, without a leading zero
func fracStr(frac float64) string {
	s := strconv.FormatFloat(frac, 'g', 2, 64)
	if strings.HasPrefix(s, "0.") {
		s = s[1:]
	}
	return s
}

func showKey(sb *strings.Builder, encode bool, key string) {
	if !encode {
		if endsWithMax(key) {
			// zero byte added by valRaw, which Unpack may not handle
			key = key[:len(key)-1]
		}
		sb.WriteString(packToStr(key))
	} else {
		sep := ""
		for _, s := range decodeBound(key) {
			sb.WriteString(sep)
			sb.WriteString(packToStr(s))
			sep = ","
		}
	}
}

// decodeBound is ixkey.Decode for range bounds, for display and tests.
// In the new key format, a separator followed by Max
// is the same bytes as an encoded zero,
// so Decode gives a last value with an extra trailing zero byte,
// which Unpack may not handle. This splits it back into the value and Max.
func decodeBound(key string) []string {
	vals := ixkey.Decode(key)
	if newFormat, _ := ixkey.NewFormat(); newFormat && len(vals) > 0 {
		last := len(vals) - 1
		if s := vals[last]; endsWithMax(s) {
			vals[last] = s[:len(s)-1]
			vals = append(vals, ixkey.Max)
		}
	}
	return vals
}

// endsWithMax returns whether a trailing zero byte on a packed value
// is from a separator and Max (or from valRaw for non-encoded keys),
// rather than being part of the value.
// Some cases are ambiguous: in the old pack format a lone zero
// is taken as false (not "" and Max)
// and strings are assumed to not end with a zero byte.
// In the new pack format false is not zero, so a lone zero is "" and Max.
func endsWithMax(s string) bool {
	if s == "\x00" {
		return NewPackFormat()
	}
	if len(s) < 2 || s[len(s)-1] != 0 {
		return false
	}
	switch {
	case PackedIsDate(s):
		// in the old pack format a plain date, e.g. with no time,
		// may end with zero, in the new format trailing zeros are omitted
		return NewPackFormat() || len(s) != 9
	case PackedIsNegInf(s):
		return false
	case PackedIsObject(s):
		return len(s) == 2 // otherwise, normally ends with a zero count
	}
	return true
}

func packToStr(s string) string {
	if s == "" {
		return "''"
	}
	if s[0] == 0xff {
		return "max"
	}
	strOrg, _ := PackedStrRange()
	numOrg, _ := PackedNumRange()
	dateOrg, dateEnd := PackedDateRange()
	switch s {
	case strOrg:
		return "PackString"
	case numOrg:
		return "PackMinus"
	case dateOrg:
		return "PackDate"
	case dateEnd:
		return "PackDate+1"
	}
	return strings.ReplaceAll(Unpack(s).String(), `"`, `'`)
}

//-------------------------------------------------------------------

// pointRange holds either a range or a single key (in org with end = "")
type pointRange iface.Range

func (pr pointRange) isPoint() bool {
	return pr.End == ""
}

func (pr pointRange) isRange() bool {
	return pr.End != ""
}

func (pr pointRange) String() string {
	if pr.conflict() {
		return "<empty>"
	}
	// WARNING: does NOT decode, intended for explode output
	// use idxSel.String for compositePtrngs output
	s := packToStr(pr.Org)
	if pr.isRange() {
		s += ".." + packToStr(pr.End)
	}
	return s
}

// conflict returns true if the pointRange cannot match anything
func (pr pointRange) conflict() bool {
	return pr.End != "" && pr.End < pr.Org
}
