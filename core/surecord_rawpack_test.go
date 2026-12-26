// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package core

import (
	"testing"

	"github.com/apmckinlay/gsuneido/options"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/pack"
	"github.com/apmckinlay/gsuneido/util/regex"
)

// TestSuRecordRawPack checks that packing an unmodified database record
// directly from its row gives the same result as converting it to an object
func TestSuRecordRawPack(t *testing.T) {
	defer SetNewPackFormat(NewPackFormat())
	for _, newFmt := range []bool{false, true} {
		SetNewPackFormat(newFmt)
		ob := &SuObject{}
		ob.Add(IntVal(1))
		ob.Set(SuStr("x"), SuStr("y"))
		vals := []Value{IntVal(0), IntVal(123), IntVal(-5), SuStr("hello"),
			SuStr("\x01ctl"), SuStr("\xffhigh"), True, False, EmptyStr, ob,
			SuDnum{}, SuStr("Ünicode")}
		var b1, b2 RecordBuilder
		for _, v := range vals {
			b1.Add(v.(Packable))
		}
		b2.Add(SuStr("joined")).Add(EmptyStr).Add(IntVal(7))
		row := JoinRows(NewRow(b1.Build()), NewRow(b2.Build()))
		names := []string{"n0", "n123", "neg", "str", "ctl", "high", "t", "f",
			"empty", "ob", "-", "uni"}
		hdr := NewHeader([][]string{names, {"j", "uni", "x_deps"}}, nil)
		test := func(hdr *Header, row Row) {
			t.Helper()
			fast := SuRecordFromRow(row, hdr, "", nil, 0)
			slow := SuRecordFromRow(row, hdr, "", nil, 0)
			slow.ToObject()
			for _, old := range []bool{false, true} {
				var f, s string
				var fs, ss int
				if old {
					f, s = PackOld(fast), PackOld(slow)
					fs, ss = PackSizeOld(fast), PackSizeOld(slow)
				} else {
					f, s = Pack(fast), Pack(slow)
					fs, ss = fast.PackSize(new(uint64)), slow.PackSize(new(uint64))
				}
				assert.T(t).This(f).Is(s)
				assert.T(t).This(fs).Is(ss)
				assert.T(t).This(fs).Is(len(f))
				assert.T(t).This(Unpack(f).Equal(slow)).Is(true)
				if !old && len(hdr.Fields) > 1 && hdr.Fields[1][1] == "uni" {
					assert.T(t).This(fast.userow).Is(true) // didn't convert
				}
			}
		}
		test(hdr, row)
		test(NewHeader([][]string{{"a", "b"}}, nil), NewRow(new(RecordBuilder).Build()))
		// duplicate field, falls back to toObject
		test(NewHeader([][]string{names, {"j", "str", "x_deps"}}, nil), row)
	}
}

// TestSuRecordPackCaching checks that caching values from the row
// between PackSize and Pack (e.g. a read by another thread)
// is not treated as a modification, but that actual changes are
func TestSuRecordPackCaching(t *testing.T) {
	defer SetNewPackFormat(NewPackFormat())
	for _, newFmt := range []bool{false, true} {
		SetNewPackFormat(newFmt)
		nested := &SuObject{}
		nested.Add(IntVal(1))
		ob := &SuObject{}
		ob.Set(SuStr("x"), nested)
		var b RecordBuilder
		b.Add(IntVal(123)).Add(SuStr("Hello")).Add(ob).Add(SuStr("num"))
		row := NewRow(b.Build())
		hdr := NewHeader([][]string{{"num", "str", "ob", "str_deps"}}, nil)
		expected := Pack(SuRecordFromRow(row, hdr, "", nil, 0))
		test := func(before, between func(r *SuRecord), same bool) {
			t.Helper()
			r := SuRecordFromRow(row, hdr, "", nil, 0)
			before(r)
			hash1 := uint64(17)
			size := r.PackSize(&hash1)
			between(r)
			hash2 := uint64(17)
			buf := pack.NewEncoder(size + 100) // allow for changes
			r.Pack(&hash2, buf)
			assert.T(t).This(hash1 == hash2).Is(same)
			if same {
				assert.T(t).This(size).Is(len(expected))
				assert.T(t).This(buf.String()).Is(expected)
			}
		}
		none := func(*SuRecord) {}
		getNum := func(r *SuRecord) { r.Get(nil, SuStr("num")) }
		getOb := func(r *SuRecord) { r.Get(nil, SuStr("ob")) }
		// derived and _deps fields must not be added as members
		getLower := func(r *SuRecord) {
			assert.T(t).This(r.Get(nil, SuStr("str_lower!"))).Is(SuStr("hello"))
		}
		getDeps := func(r *SuRecord) { r.Get(nil, SuStr("str_deps")) }
		convert := func(r *SuRecord) { r.ToObject() }
		put := func(r *SuRecord) { r.Put(nil, SuStr("num"), IntVal(456)) }
		for _, before := range []func(*SuRecord){none, getNum, getLower, getDeps, convert} {
			test(before, none, true)
			test(before, getNum, true)
			test(before, getOb, true)
			test(before, getLower, true)
			test(before, getDeps, true)
			test(before, convert, true)
			test(before, put, false)
		}
	}
}

// TestSuRecordPackForward checks that a record with a forwarded field
// falls back to toObject, which attaches a rule for the field,
// rather than copying the raw forward marker into the packed record
func TestSuRecordPackForward(t *testing.T) {
	Global.TestDef("Rule_numrule", fwdrule{field: StrVal("num")})
	defer SetNewPackFormat(NewPackFormat())
	for _, newFmt := range []bool{false, true} {
		SetNewPackFormat(newFmt)
		var b, b2 RecordBuilder
		b.Add(IntVal(123)).AddRaw(PackForwardTo("numrule"))
		b2.Add(IntVal(123))
		hdr := NewHeader([][]string{{"num", "fwd"}}, nil)
		r := SuRecordFromRow(NewRow(b.Build()), hdr, "", nil, 0)
		expected := Pack(SuRecordFromRow(NewRow(b2.Build()),
			NewHeader([][]string{{"num"}}, nil), "", nil, 0))

		packed := Pack(r)
		assert.T(t).This(packed).Is(expected) // no fwd member
		assert.T(t).This(r.userow).Is(false)  // converted
		assert.T(t).This(r.attachedRules["fwd"].(fwdrule).field).Is(StrVal("numrule"))
		// the forward still works after packing
		assert.T(t).This(r.Get(&Thread{}, SuStr("fwd"))).Is(IntVal(123))
	}
}

// TestSuRecordForwardToEmpty is for client-server, where rows are flattened
// so a column that is a field on only one source of a union
// is an empty field, instead of missing, for rows from the other source.
// Get has always called the rule for empty fields so there is no change
// and there should not be a warning.
func TestSuRecordForwardToEmpty(t *testing.T) {
	defer options.WarningsThrow.Store(options.WarningsThrow.Load())
	options.WarningsThrow.Store(regex.Compile("^query extend forward"))
	Global.TestDef("Rule_fwdemptyrule", fwdrule{field: StrVal("k")})
	hdr := SimpleHeader([]string{"k", "fwdemptyrule", "x"})
	var b RecordBuilder
	b.Add(IntVal(123)).AddRaw("").AddRaw(PackForwardTo("fwdemptyrule"))
	row := NewRow(b.Build())
	rec := SuRecordFromRow(row, hdr, "", nil, 0)
	assert.T(t).This(rec.Get(&Thread{}, SuStr("x"))).Is(IntVal(123))
}
