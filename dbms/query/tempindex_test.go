// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	"cmp"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/apmckinlay/gsuneido/compile"
	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/bit"
)

type tempIndexOptSource struct {
	*QueryMock
	fixcost, varcost Cost
	calls            int
}

func (s *tempIndexOptSource) optimize(Mode, Require) (Cost, Cost, any) {
	s.calls++
	if s.calls == 1 {
		return s.fixcost, s.varcost, "direct"
	}
	return 0, 100, "source"
}

func TestTempIndexPruning(t *testing.T) {
	cols := []string{"a"}
	test := func(req Require, nrows int, fixcost, varcost Cost,
		pruned, tempindex bool) {
		t.Helper()
		s := &tempIndexOptSource{
			QueryMock: &QueryMock{
				ColumnsResult: cols,
				HeaderResult:  SimpleHeader(cols),
				FixedResult:   Fixed{},
				KeysResult:    [][]string{cols},
				IndexesResult: [][]string{cols},
				NrowsN:        nrows,
			},
			fixcost: fixcost,
			varcost: varcost,
		}
		f, v, ap := optTempIndex(s, ReadMode, req)
		a := assert.T(t).Msg(req)
		a.This(s.calls == 1).Is(pruned)
		_, ti := ap.(*tiApproach)
		a.This(ti).Is(tempindex)
		if !ti {
			a.This(f).Is(fixcost)
			a.This(v).Is(varcost)
			a.This(ap).Is("direct")
		}
	}
	// For 100 rows: base 1000 + build 48300 + 50 rows read at 100 each.
	test(OrderReq(cols, .5), 100, 0, 54300, true, false)
	test(OrderReq(cols, .5), 100, 0, 54301, false, false)
	test(OrderReq(cols, .5), 100, 100, 54200, true, false)
	test(OrderReq(cols, .5), 100, impossible, impossible, false, true)
	test(OrderReq(cols, .5), 0, 0, 1000, true, false)
	test(OrderReq(cols, .5), 1, 0, 1050, true, false)
	test(OrderReq(cols, 1.0/1024), 100, 0, 49309, true, false)
	// Lookup requests have frac zero, but can still benefit from a temp index.
	test(UniqueReq(cols, 1000), 100, 0, 249300, true, false)
	test(UniqueReq(cols, 1000), 100, 0, 500000, false, true)
	test(GroupReq(cols, .5, 1000), 100, 0, 254300, true, false)
	test(GroupReq(cols, .5, 1000), 100, 0, 500000, false, true)

	old := ticostAdj
	defer func() { ticostAdj = old }()
	ticostAdj = 5000
	test(OrderReq(cols, .5), 100, 0, 59300, true, false)
	test(OrderReq(cols, .5), 100, 0, 59301, false, false)
}

func TestTempIndexEmptyRecord(t *testing.T) {
	db := heapDb()
	defer db.Close()
	db.adm("create tmp () key()")
	ut := db.NewUpdateTran(AllPerms)
	ut.Output(nil, "tmp", new(RecordBuilder).Build())
	ut.Commit()
	tran := db.NewReadTran(AllPerms)
	defer tran.Complete()
	source, _, _ := Setup(nil, ParseQuery("tmp", tran, nil), ReadMode, tran)
	ti := NewTempIndex(source, nil, tran)
	th := &Thread{}
	assert.T(t).That(ti.Get(th, Next).EqualRecs(NewRow("\x00")))
	assert.T(t).That(ti.Get(th, Next).Eof())
	ti.Rewind()
	assert.T(t).That(ti.Get(th, Prev).EqualRecs(NewRow("\x00")))
	assert.T(t).That(ti.Get(th, Prev).Eof())
}

// TestTempIndexSingle uses enough rows for several sortlist blocks.
// groupedOrder has duplicate a values so both a and b affect the order.
// The source records are on the heap, and only the temp index refers to them,
// so this also checks that it keeps them from being garbage collected.
func TestTempIndexSingle(t *testing.T) {
	old := MakeSuTran
	defer func() { MakeSuTran = old }()
	MakeSuTran = func(QueryTran) *SuTran { return nil }
	const nrows = 10_000
	th := &Thread{}
	cols := []string{"a", "b"}
	src := newMockSource(cols, nrows, groupedOrder, true)
	expected := make([]Row, 0, nrows)
	for row := src.Get(th, Next); !row.Eof(); row = src.Get(th, Next) {
		rec := strings.Clone(string(row.Get(0)))
		expected = append(expected, NewRow(Record(rec)))
	}
	src.Rewind()
	slices.SortFunc(expected, func(x, y Row) int {
		return cmp.Or(
			strings.Compare(x.Get(0).GetRaw(0), y.Get(0).GetRaw(0)),
			strings.Compare(x.Get(0).GetRaw(1), y.Get(0).GetRaw(1)))
	})
	ti := NewTempIndex(src, cols, testTran{})
	check := func(dir Dir, i int) {
		t.Helper()
		assert.T(t).That(ti.Get(th, dir).EqualRecs(expected[i]))
	}
	check(Next, 0)
	runtime.GC()
	for i := 1; i < nrows; i++ {
		check(Next, i)
	}
	assert.T(t).That(ti.Get(th, Next).Eof())
	ti.Rewind()
	for i := nrows - 1; i >= 0; i-- {
		check(Prev, i)
	}
	assert.T(t).That(ti.Get(th, Prev).Eof())
	for i := 0; i < nrows; i += 97 {
		rec := expected[i].Get(0)
		row := ti.Lookup(th, Sels{
			{col: "a", val: rec.GetRaw(0)}, {col: "b", val: rec.GetRaw(1)}})
		assert.T(t).That(row.EqualRecs(expected[i]))
	}
}

func TestKeyHead(t *testing.T) {
	vals := []string{"", "\x00", "\x00\x00", "a", "a\x00", "a\x00b", "ab", "abcdefg",
		"abcdefg\x00", "abcdefgh", "abcdefgh\x00", "abcdefghi", "abcdefgi",
		"b", "\xff", "\xff\xff\xff\xff\xff\xff\xff\xff\xff"}
	for i, x := range vals {
		for j, y := range vals {
			if keyHead(x) < keyHead(y) {
				assert.T(t).That(x < y)
			}
			if i < j { // vals are sorted
				assert.T(t).That(keyHead(x) <= keyHead(y))
			}
		}
	}
}

// rowsSource is a QueryMock that returns a list of rows
type rowsSource struct {
	*QueryMock
	rows []Row
	i    int
}

func (s *rowsSource) Rewind() {
	s.i = 0
}

func (s *rowsSource) Get(*Thread, Dir) Row {
	if s.i >= len(s.rows) {
		return Row{}
	}
	s.i++
	return s.rows[s.i-1]
}

// TestTempIndexMulti checks the order, Lookup, and Select
// for first columns where keyHead does and doesn't decide the order,
// that have a rule, and where a union has nil records,
// with sizes that do and don't use the background worker.
func TestTempIndexMulti(t *testing.T) {
	old := MakeSuTran
	defer func() { MakeSuTran = old }()
	MakeSuTran = func(QueryTran) *SuTran { return nil }
	Global.TestDef("Rule_tim", compile.Constant(
		`function() { return .b % 1000 $ "rule" }`))
	th := &Thread{}
	// tiu and tiv are stored on one side of the union and rules on the other
	Global.TestDef("Rule_tiu", compile.Constant(`function() { return .b % 100 }`))
	Global.TestDef("Rule_tiv", compile.Constant(`function() { return .b % 100 }`))
	hdr := NewHeader([][]string{{"a", "k"}, {"b", "s", "tiv"},
		{"s", "k", "b", "tiu"}},
		[]string{"a", "b", "k", "s", "tim", "tiu", "tiv", "s_lower!"})
	mkrows := func(nrows int) []Row {
		rows := make([]Row, nrows)
		for i := range rows {
			r := int(bit.Shuffle32(uint32(i)))
			k := SuStr([]string{"", "x", "x\x00", "same start 1", "same start 2",
				"same start"}[r%6])
			s := SuStr(fmt.Sprint("Same Start ", r%(nrows/3+1)))
			var rb1, rb2 RecordBuilder
			rb1.Add(IntVal(i))
			if i%2 == 0 { // the first side of a union
				rb1.Add(k)
				rb2.Add(IntVal(r))
				rb2.Add(s)
				rb2.Add(IntVal(r % 77))
				rows[i] = JoinRows(NewRow(rb1.Build()).With(rb2.Build()), NilsRow(1))
			} else {
				rb2.Add(s)
				rb2.Add(k)
				rb2.Add(IntVal(r))
				rb2.Add(IntVal(r % 77))
				rows[i] = JoinRows(NilsRow(2), NewRow(rb2.Build()))
			}
		}
		return rows
	}
	sizes := []int{0, 1, 15, 16, 17, 1000, 4095, 4096, 4097, 10_000}
	if testing.Short() {
		sizes = []int{0, 1, 15, 16, 17, 100, 4097} // 4097 is more than one sort block
	}
	for _, nrows := range sizes {
		rows := mkrows(nrows)
		for _, order := range [][]string{{"b"}, {"k", "b"}, {"s", "b"},
			{"s_lower!", "b"}, {"tim", "b"}, {"k", "tim", "b"},
			{"tiu", "b"}, {"tiv", "b"}, {"a", "b"}} {
			key := func(row Row) []string {
				key := make([]string, len(order))
				for i, col := range order {
					key[i] = row.GetRawVal(hdr, col, th, nil)
				}
				return key
			}
			type expect struct {
				key []string
				row Row
			}
			expected := make([]expect, nrows)
			for i, row := range rows {
				expected[i] = expect{key(row), row}
			}
			slices.SortFunc(expected, func(x, y expect) int {
				return slices.Compare(x.key, y.key)
			})
			src := &rowsSource{rows: rows, QueryMock: &QueryMock{
				ColumnsResult: hdr.Columns,
				HeaderResult:  hdr,
				KeysResult:    [][]string{{"b"}},
				FixedResult:   Fixed{},
				NrowsN:        nrows,
				NrowsP:        nrows,
				RowSizeResult: 16,
			}}
			ti := NewTempIndex(src, order, testTran{})
			assert := assert.T(t).Msg(nrows, order)
			for _, e := range expected {
				assert.That(ti.Get(th, Next).EqualRecs(e.row))
			}
			assert.That(ti.Get(th, Next).Eof())
			ti.Rewind()
			for _, e := range slices.Backward(expected) {
				assert.That(ti.Get(th, Prev).EqualRecs(e.row))
			}
			assert.That(ti.Get(th, Prev).Eof())
			for i := 0; i < nrows; i += 1 + nrows/100 {
				e := expected[i]
				sels := make(Sels, len(order))
				for j, col := range order {
					sels[j] = Sel{col: col, val: e.key[j]}
				}
				assert.That(ti.Lookup(th, sels).EqualRecs(e.row))
				ti.Select(sels)
				assert.That(ti.Get(th, Next).EqualRecs(e.row))
				assert.That(ti.Get(th, Next).Eof())
				sels[len(sels)-1].val = "nonexistent"
				assert.That(ti.Lookup(th, sels).Eof())
			}
			for i := 0; i < nrows; i += 1 + nrows/10 {
				first := expected[i].key[0]
				ti.Select(Sels{{col: order[0], val: first}})
				for _, e := range expected {
					if e.key[0] == first {
						assert.That(ti.Get(th, Next).EqualRecs(e.row))
					}
				}
				assert.That(ti.Get(th, Next).Eof())
			}
		}
	}
}

// TestTempIndexRules checks that rules in the order are only evaluated
// once per row, including a rule shared by several order columns,
// and not by reading, Lookup, or Select.
func TestTempIndexRules(t *testing.T) {
	old := MakeSuTran
	defer func() { MakeSuTran = old }()
	MakeSuTran = func(QueryTran) *SuTran { return nil }
	count := &SuObject{}
	Global.TestDef("TiCount", count)
	Global.TestDef("Rule_tishared", compile.Constant(
		`function() { ++TiCount.n; return .b }`))
	Global.TestDef("Rule_tix", compile.Constant(`function() { .tishared % 7 }`))
	Global.TestDef("Rule_tiy", compile.Constant(`function() { .tishared $ "" }`))
	th := &Thread{}
	fwd := Packed(PackForwardTo("tix"))
	sizes := []int{0, 1, 2, 1000, 4095, 4096, 4097, 10_000}
	if testing.Short() {
		sizes = []int{0, 1, 2, 100, 4097} // 4097 is more than one sort block
	}
	for _, single := range []bool{true, false} {
		fields := [][]string{{"a", "b", "fwd"}}
		if !single {
			fields = [][]string{{"a"}, {"b", "fwd"}}
		}
		hdr := NewHeader(fields,
			[]string{"a", "b", "fwd", "tishared", "tix", "tiy"})
		for _, nrows := range sizes {
			rows := make([]Row, nrows)
			for i := range rows {
				a, b := IntVal(i%10), IntVal(int(bit.Shuffle32(uint32(i))))
				var rb1, rb2 RecordBuilder
				if single {
					rows[i] = NewRow(rb1.Add(a).Add(b).Add(fwd).Build())
				} else {
					rows[i] = NewRow(rb1.Add(a).Build()).
						With(rb2.Add(b).Add(fwd).Build())
				}
			}
			for _, order := range [][]string{{"tiy"}, {"tix", "tiy"},
				{"a", "tiy"}, {"fwd", "tiy"}, {"a", "tix", "b"}} {
				key := func(row Row) []string {
					rr := NewRowRec(row, hdr, th, nil)
					key := make([]string, len(order))
					for i, col := range order {
						key[i] = rr.GetRawVal(col)
					}
					return key
				}
				assert := assert.T(t).Msg("single", single, nrows, order)
				expected := make([][]string, nrows)
				for i, row := range rows {
					expected[i] = key(row)
				}
				slices.SortFunc(expected, slices.Compare)
				ti := NewTempIndex(&rowsSource{rows: rows, QueryMock: &QueryMock{
					ColumnsResult: hdr.Columns,
					HeaderResult:  hdr,
					KeysResult:    [][]string{{"b"}},
					FixedResult:   Fixed{},
					NrowsN:        nrows,
					NrowsP:        nrows,
					RowSizeResult: 16,
				}}, order, testTran{})
				result := make([]Row, 0, nrows)

				count.Set(SuStr("n"), Zero)
				for row := ti.Get(th, Next); !row.Eof(); row = ti.Get(th, Next) {
					result = append(result, row)
				}
				for i := 0; i < nrows; i += 1 + nrows/10 {
					sels := make(Sels, len(order))
					for j, col := range order {
						sels[j] = Sel{col: col, val: expected[i][j]}
					}
					assert.That(ti.Lookup(th, sels).EqualRecs(result[i]))
					ti.Select(sels)
					assert.That(ti.Get(th, Next).EqualRecs(result[i]))
					assert.That(ti.Get(th, Next).Eof())
					ti.Select(sels[:1])
					assert.That(!ti.Get(th, Prev).Eof())
				}
				assert.This(ToInt(count.Get(nil, SuStr("n")))).Is(nrows)

				assert.This(len(result)).Is(nrows)
				for i, row := range result {
					assert.This(key(row)).Is(expected[i])
				}
			}
		}
	}
}

// TestTempIndexHeaderRace is for the race detector.
// It checks that looking for rules in a new kind of row (from a union)
// does not share a Header (which has a cache) with the sortlist worker.
func TestTempIndexHeaderRace(t *testing.T) {
	old := MakeSuTran
	defer func() { MakeSuTran = old }()
	MakeSuTran = func(QueryTran) *SuTran { return nil }
	const nrows = 4096 + 1 // one full sort block, then a different source
	row := func(i int, target string) Row {
		var rb RecordBuilder
		return NewRow(rb.Add(IntVal(i)).AddRaw(PackForwardTo(target)).Build())
	}
	rows := make([]Row, nrows)
	for i := range nrows - 1 {
		rows[i] = JoinRows(row(i, "tinorule1"), NilsRow(1))
	}
	rows[nrows-1] = JoinRows(NilsRow(1), row(nrows-1, "tinorule2"))
	hdr := NewHeader([][]string{{"b", "x"}, {"b", "x"}}, []string{"b", "x"})
	ti := NewTempIndex(&rowsSource{rows: rows, QueryMock: &QueryMock{
		ColumnsResult: hdr.Columns,
		HeaderResult:  hdr,
		KeysResult:    [][]string{{"b"}},
		FixedResult:   Fixed{},
		NrowsN:        nrows,
		NrowsP:        nrows,
		RowSizeResult: 16,
	}}, []string{"x", "b"}, testTran{})
	th := &Thread{}
	n := 0
	for row := ti.Get(th, Next); !row.Eof(); row = ti.Get(th, Next) {
		n++
	}
	assert.T(t).This(n).Is(nrows)
}

// TestTempIndexRuleThread checks that rules are evaluated
// by the thread that is using the query, not by the sortlist worker.
func TestTempIndexRuleThread(t *testing.T) {
	old := MakeSuTran
	defer func() { MakeSuTran = old }()
	MakeSuTran = func(QueryTran) *SuTran { return nil }
	const nrows = 5000 // more than one sort block
	th := &Thread{}
	var calls, wrong atomic.Int32 // atomic in case it is the worker
	Global.TestDef("Rule_tith", &SuBuiltin{ParamSpec: ParamSpec0,
		Fn: func(th2 *Thread, _ []Value) Value {
			calls.Add(1)
			if th2 != th {
				wrong.Add(1)
			}
			return IntVal(int(calls.Load()) % 100)
		}})
	val := func(i int) Record {
		var rb RecordBuilder
		return rb.Add(IntVal(i)).Add(IntVal(i % 100)).Build()
	}
	key := func(i int) Record {
		var rb RecordBuilder
		return rb.Add(IntVal(i)).Build()
	}
	test := func(fields [][]string, nrules int, fn func(i int) Row) {
		t.Helper()
		assert := assert.T(t)
		calls.Store(0)
		rows := make([]Row, nrows)
		for i := range rows {
			rows[i] = fn(i)
		}
		hdr := NewHeader(fields, []string{"b", "tith"})
		ti := NewTempIndex(&rowsSource{rows: rows, QueryMock: &QueryMock{
			ColumnsResult: hdr.Columns,
			HeaderResult:  hdr,
			KeysResult:    [][]string{{"b"}},
			FixedResult:   Fixed{},
			NrowsN:        nrows,
			NrowsP:        nrows,
			RowSizeResult: 16,
		}}, []string{"tith", "b"}, testTran{})
		seen := make([]bool, nrows)
		n := 0
		for row := ti.Get(th, Next); !row.Eof(); row = ti.Get(th, Next) {
			seen[ToInt(row.GetVal(hdr, "b", th, nil))] = true
			n++
		}
		assert.This(n).Is(nrows)
		assert.That(!slices.Contains(seen, false))
		assert.This(wrong.Load()).Is(0)
		// may be one extra to detect that a rule is required
		assert.That(int(calls.Load()) == nrules || int(calls.Load()) == nrules+1)
	}
	// always a rule
	test([][]string{{"b"}}, nrows, func(i int) Row { return NewRow(key(i)) })
	// always stored
	test([][]string{{"b", "tith"}}, 0, func(i int) Row { return NewRow(val(i)) })
	// a union with tith stored in one source and a rule in the other
	for _, nstored := range []int{0, 1, 4500, nrows - 1, nrows} {
		test([][]string{{"b", "tith"}, {"b"}}, nrows-nstored, func(i int) Row {
			if i < nstored {
				return JoinRows(NewRow(val(i)), NilsRow(1))
			}
			return JoinRows(NilsRow(1), NewRow(key(i)))
		})
	}
	// a union where the sources only differ past maxNilRecs
	fields := make([][]string, maxNilRecs, maxNilRecs+2)
	for i := range fields {
		fields[i] = []string{"x"}
	}
	fields = append(fields, []string{"b", "tith"}, []string{"b"})
	test(fields, nrows/2, func(i int) Row {
		nils := NilsRow(maxNilRecs)
		if i < nrows/2 {
			return JoinRows(nils, JoinRows(NewRow(val(i)), NilsRow(1)))
		}
		return JoinRows(nils, JoinRows(NilsRow(1), NewRow(key(i))))
	})
	// a leftjoin with tith from the second source
	test([][]string{{"b"}, {"b", "tith"}}, nrows/10, func(i int) Row {
		if i%10 != 9 {
			return JoinRows(NewRow(key(i)), NewRow(val(i)))
		}
		return JoinRows(NewRow(key(i)), NilsRow(1))
	})
}

// orderKind is the order in which mockSource generates rows (a, b).
type orderKind int

const (
	randomOrder  orderKind = iota // both fields random
	groupedOrder                  // a sorted in groups, b random within
	sortedOrder                   // (a, b) already sorted
)

const orderGroupSize = 100

// mockSource is a QueryMock that generates rows on the fly,
// so TempIndex can be benchmarked without a real database.
type mockSource struct {
	*QueryMock
	nrows  int
	kind   orderKind
	single bool
	i      int
}

func (s *mockSource) Rewind() {
	s.i = 0
}

func (s *mockSource) Get(*Thread, Dir) Row {
	if s.i >= s.nrows {
		return Row{}
	}
	i := s.i
	s.i++
	a, b := 0, 0
	switch s.kind {
	case randomOrder:
		a = int(bit.Shuffle32(uint32(i)))
		b = int(bit.Shuffle32(uint32(i) ^ 0x9e3779b9))
	case groupedOrder:
		a = i / orderGroupSize
		b = int(bit.Shuffle32(uint32(i)))
	case sortedOrder:
		a = i / orderGroupSize
		b = i % orderGroupSize
	}
	if s.single {
		var rb RecordBuilder
		rb.Add(IntVal(a))
		rb.Add(IntVal(b))
		return NewRow(rb.Build())
	}
	// multi: a and b are in separate records (like a join)
	var rb1, rb2 RecordBuilder
	rb1.Add(IntVal(a))
	rb2.Add(IntVal(b))
	return NewRow(rb1.Build()).With(rb2.Build())
}

func newMockSource(cols []string, nrows int, kind orderKind, single bool) *mockSource {
	var hdr *Header
	if single {
		hdr = SimpleHeader(cols)
	} else {
		hdr = NewHeader([][]string{{cols[0]}, {cols[1]}}, cols)
	}
	return &mockSource{
		QueryMock: &QueryMock{
			ColumnsResult: cols,
			HeaderResult:  hdr,
			KeysResult:    [][]string{{cols[0]}},
			FixedResult:   Fixed{},
			NrowsN:        nrows,
			NrowsP:        nrows,
			RowSizeResult: 2 * 8,
		},
		nrows:  nrows,
		kind:   kind,
		single: single,
	}
}

func BenchmarkTempIndex(b *testing.B) {
	MakeSuTran = func(QueryTran) *SuTran { return nil }
	th := &Thread{}
	tran := testTran{}
	kinds := []struct {
		name string
		kind orderKind
	}{
		{"random", randomOrder},
		{"grouped", groupedOrder},
		{"sorted", sortedOrder},
	}
	var order = []string{"a", "b"}
	cols := []string{"a", "b"}
	modes := []struct {
		name   string
		single bool
	}{
		{"single", true},
		{"multi", false},
	}
	for _, m := range modes {
		for _, nrows := range []int{1_000, 10_000, 100_000} {
			for _, k := range kinds {
				name := fmt.Sprintf("%s/nrows=%d", k.name, nrows)
				// build measures the first Get, which builds the sortlist.
				b.Run(m.name+"/"+name+"/build", func(b *testing.B) {
					src := newMockSource(cols, nrows, k.kind, m.single)
					ti := NewTempIndex(src, order, tran)
					for b.Loop() {
						b.StopTimer()
						ti.iter = nil // force rebuilding the sortlist
						src.Rewind()
						ti.Rewind()
						b.StartTimer()
						if ti.Get(th, Next).Eof() {
							b.Fatal("no rows")
						}
					}
				})
				// read measures the remaining Gets, with the sortlist built once.
				b.Run(m.name+"/"+name+"/read", func(b *testing.B) {
					src := newMockSource(cols, nrows, k.kind, m.single)
					ti := NewTempIndex(src, order, tran)
					ti.Get(th, Next) // build the sortlist up front
					n := 1
					for !ti.Get(th, Next).Eof() {
						n++
					}
					assert.This(n).Is(nrows)
					for b.Loop() {
						b.StopTimer()
						ti.Rewind()
						b.StartTimer()
						for !ti.Get(th, Next).Eof() {
						}
					}
				})
			}
		}
	}
}
