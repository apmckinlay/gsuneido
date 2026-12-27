// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	"cmp"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"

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
	source, _, _ := Setup(ParseQuery("tmp", tran, nil), ReadMode, tran)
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
