// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	"fmt"
	"strings"
	"testing"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/db19/index/ixkey"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestPackToStr(t *testing.T) {
	assert := assert.T(t)
	assert.This(packToStr("")).Is("''")
	assert.This(packToStr("\xff")).Is("max")
	strOrg, _ := PackedStrRange()
	numOrg, _ := PackedNumRange()
	dateOrg, dateEnd := PackedDateRange()
	assert.This(packToStr(strOrg)).Is("PackString")
	assert.This(packToStr(numOrg)).Is("PackMinus")
	assert.This(packToStr(dateOrg)).Is("PackDate")
	assert.This(packToStr(dateEnd)).Is("PackDate+1")
	assert.This(packToStr(Pack(SuInt16(123)))).Is("123")
	assert.This(packToStr(Pack(SuStr("abc")))).Is("'abc'")
}

func TestPointRange(t *testing.T) {
	pr := pointRange{Org: Pack(SuInt16(5))}
	assert.T(t).That(pr.isPoint())
	assert.T(t).That(!pr.isRange())
	assert.This(pr.String()).Is("5")

	pr = pointRange{Org: Pack(SuInt16(2)), End: Pack(SuInt16(7))}
	assert.T(t).That(!pr.isPoint())
	assert.T(t).That(pr.isRange())
	assert.This(pr.String()).Is("2..7")
	assert.T(t).That(!pr.conflict())

	pr = pointRange{Org: "z", End: "a"}
	assert.T(t).That(pr.conflict())
	assert.This(pr.String()).Is("<empty>")
}

func TestIdxSelString(t *testing.T) {
	is := idxSel{
		index:      []string{"a", "b", "c", "d", "e"},
		prefixFrac: .25,
		prefixLen:  1,
		prefixRanges: []pointRange{
			{Org: Pack(SuInt16(1))},
			{Org: Pack(SuInt16(2)), End: Pack(SuInt16(4))}},
		skipStart:       1,
		skipLen:         1,
		skipRange:       pointRange{Org: Pack(SuInt16(3)), End: Pack(SuInt16(6))},
		indexRangeFrac:  .25,
		indexFilterFrac: .5,
		hasIndexFilter:  true,
		hasDataFilter:   true,
	}
	assert.T(t).This(is.String()).
		Is("(a,b,c,d,e) a: <1 | 2..4> +b: <3..6> = pr: .25 if: .5 df")

	is = idxSel{
		index:           []string{"a", "b", "c"},
		indexFilterFrac: 1,
		hasIndexFilter:  true,
	}
	assert.T(t).This(is.String()).Is("(a,b,c) = if: 1")

	is = idxSel{
		index:           []string{"a", "b", "c"},
		indexFilterFrac: 0,
		hasIndexFilter:  true,
	}
	assert.T(t).This(is.String()).Is("(a,b,c) = if: 0")

	is = idxSel{
		index:           []string{"a", "b", "c"},
		indexFilterFrac: .5,
		hasIndexFilter:  true,
	}
	assert.T(t).This(is.String()).Is("(a,b,c) = if: .5")

	is = idxSel{
		index: []string{"a", "b", "c"},
	}
	assert.T(t).This(is.String()).Is("(a,b,c) =")

	is = idxSel{
		index:        []string{"a", "b", "c"},
		prefixFrac:   .33,
		prefixLen:    2,
		prefixRanges: []pointRange{{Org: Pack(SuInt16(7))}},
	}
	assert.T(t).This(is.String()).Is("(a,b,c) a,b: <7> = pr: .33")

	is = idxSel{
		index:      []string{"a", "b", "c"},
		prefixFrac: .2,
		prefixLen:  1,
		prefixRanges: []pointRange{
			{Org: Pack(SuInt16(1)), End: ixkey.Max},
		},
		skipStart:      2,
		skipLen:        1,
		skipRange:      pointRange{Org: Pack(SuInt16(5))},
		indexRangeFrac: .3,
	}
	assert.T(t).This(is.String()).Is("(a,b,c) a: <1..max> +c: <5> = pr: .2 ir: .3")

	// encoded
	is = idxSel{
		index:      []string{"a", "b"},
		encoded:    true,
		prefixFrac: .2,
		prefixLen:  1,
		prefixRanges: []pointRange{{
			Org: ixkey.CompKey(Pack(SuInt16(1)), Pack(SuStr("x"))),
			End: ixkey.CompKey(Pack(SuInt16(2)), Pack(SuStr("z")))}},
		indexRangeFrac: .1,
	}
	assert.T(t).This(is.String()).Is("(a,b) a: <1,'x'..2,'z'> = pr: .2 ir: .1")
}

func TestShowKey(t *testing.T) {
	defer ixkey.SetNewFormat(ixkey.NewFormat())
	defer SetNewPackFormat(NewPackFormat())
	show := func(vals ...string) string {
		var sb strings.Builder
		showKey(&sb, true, ixkey.CompKey(vals...))
		return sb.String()
	}
	test := func(newFormat, newPack bool) {
		ixkey.SetNewFormat(newFormat, newFormat)
		SetNewPackFormat(newPack)
		assert := assert.T(t)
		assert.This(show(ixkey.Max)).Is("max")
		strOrg, _ := PackedStrRange()
		numOrg, _ := PackedNumRange()
		dateOrg, _ := PackedDateRange()
		for _, v := range []string{
			Pack(True),
			Pack(Zero),
			Pack(SuInt16(5)),
			Pack(SuInt16(-5)),
			Pack(NumFromString("1e99").(Packable)),
			Pack(Inf),
			Pack(NegInf),
			Pack(SuStr("abc")),
			Pack(DateFromLiteral("20261218").(Packable)),
			Pack(DateFromLiteral("20261218.1234").(Packable)),
			Pack(DateFromLiteral("20261218.123456789").(Packable)),
			Pack(DateFromLiteral("20261218.000000000001").(Packable)), // timestamp
			Pack(SuObjectOf()),
			Pack(NewSuRecord()),
			strOrg,
			numOrg,
			dateOrg,
		} {
			s := packToStr(v)
			assert.This(show(v)).Is(s)
			assert.This(show(v, ixkey.Max)).Is(s + ",max")
			assert.This(show("", v, ixkey.Max)).Is("''," + s + ",max")
		}
		assert.This(show(Pack(False))).Is("false")
		assert.This(show(Pack(False), ixkey.Max)).Is("false,max")
		// Max may not be shown after an object, but it should not panic
		assert.That(strings.HasPrefix(show(Pack(SuObjectOf(One)), ixkey.Max), "#(1)"))
	}
	for _, newFormat := range []bool{false, true} {
		for _, newPack := range []bool{false, true} {
			test(newFormat, newPack)
		}
	}
}

// TestShowKeyNotEncoded tests bounds for single field keys (see valRaw)
func TestShowKeyNotEncoded(t *testing.T) {
	defer SetNewPackFormat(NewPackFormat())
	date := func(s string) Packable {
		return DateFromLiteral(s).(Packable)
	}
	for _, newPack := range []bool{false, true} {
		SetNewPackFormat(newPack)
		for _, v := range []Packable{
			True,
			False,
			Zero,
			SuInt16(5),
			SuInt16(-5),
			NumFromString("1234567890123456").(Packable),
			NumFromString("-1234567890123456").(Packable),
			Inf,
			NegInf,
			SuStr("abc"),
			NilDate,
			date("20261218"),
			date("20261218.1234"),
			date("20261218.123456789"),
			date("20261218.000000000001"), // timestamp
			date("20261218.123456789255"),
			SuObjectOf(),
			SuObjectOf(One),
			NewSuRecord(),
		} {
			for _, inc := range []bool{false, true} {
				p := Pack(v)
				var sb strings.Builder
				showKey(&sb, false, side{val: p, inc: inc}.valRaw())
				assert.T(t).Msg(newPack, inc, v).This(sb.String()).Is(packToStr(p))
			}
		}
	}
}

func TestFracStr(t *testing.T) {
	assert.T(t).This(fracStr(.33333)).Is(".33")
	assert.T(t).This(fracStr(.00123)).Is(".0012")
	assert.T(t).This(fracStr(10)).Is("10")
}

func TestRangeCols(t *testing.T) {
	test := func(index []string, prefixLen, skipStart, skipLen int, expected string) {
		t.Helper()
		is := &idxSel{index: index, prefixLen: prefixLen,
			skipStart: skipStart, skipLen: skipLen}
		assert.T(t).This(fmt.Sprint(is.RangeCols())).Is(expected)
	}
	test(nil, 0, 0, 0, "[]")
	test([]string{"a", "b", "c"}, 1, 0, 0, "[a]")
	test([]string{"a", "b", "c"}, 0, 1, 1, "[b]")
	test([]string{"a", "b", "c", "d"}, 1, 2, 1, "[a c]")
	test([]string{"a", "b", "c", "d"}, 1, 2, 2, "[a c d]")
	test([]string{"a", "b", "c"}, 1, 1, 2, "[a b c]")
}
