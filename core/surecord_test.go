// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package core

import (
	"math/rand"
	"strings"
	"sync"
	"testing"

	"github.com/apmckinlay/gsuneido/core/types"
	"github.com/apmckinlay/gsuneido/util/assert"
)

func TestSuRecord(t *testing.T) {
	r := new(SuRecord)
	assert.T(t).This(r.Type()).Is(types.Record)
	assert.T(t).This(r.String()).Is("[]")
	r.Set(StrVal("a"), SuInt16(123))
	assert.T(t).This(r.String()).Is("[a: 123]")
}

func TestSuRecordFromRowOffset(t *testing.T) {
	var rb RecordBuilder
	row := NewRow(rb.Build())
	hdr := SimpleHeader(nil)
	test := func(table string, off, expected uint64) {
		t.Helper()
		r := SuRecordFromRow(row, hdr, table, nil, off)
		assert.T(t).This(r.recoff).Is(expected)
		assert.T(t).This(r.table).Is(table)
	}
	test("tmp", 123, 123)
	test("tmp", 0, 0)
	test("", 123, 0)
}

func TestSuRecord_ReadonlyUnpack(t *testing.T) {
	b := RecordBuilder{}
	b.Add(SuInt16(123))
	b.Add(SuStr("foobar"))
	rec := b.Build()
	row := NewRow(rec)

	hdr := NewHeader([][]string{{"num", "str"}}, []string{"num", "str"})
	surec := SuRecordFromRow(row, hdr, "", nil, 0)

	assert.T(t).This(surec.Get(nil, SuStr("str"))).Is(SuStr("foobar"))
	surec.SetReadOnly()
	assert.T(t).This(surec.Get(nil, SuStr("num"))).Is(SuInt16(123))
}

func TestSuRecord_Concurrency(t *testing.T) {
	var nThreads = 8
	var nActions = 400000
	if testing.Short() {
		nThreads = 4
		nActions = 4000
	}
	cols := []string{"a", "b", "c", "d"}
	randCol := func() SuStr {
		return SuStr(cols[rand.Intn(len(cols))])
	}
	rb := RecordBuilder{}
	rb.Add(randCol())
	rb.Add(randCol())
	row := NewRow(rb.Build())
	getrec, setrec := func() (func() *SuRecord, func(*SuRecord)) {
		rec := NewSuRecord()
		rec.SetConcurrent()
		var lock sync.Mutex
		return func() *SuRecord {
				lock.Lock()
				defer lock.Unlock()
				return rec
			}, func(r *SuRecord) {
				lock.Lock()
				defer lock.Unlock()
				rec = r
			}
	}()

	rule := &SuBuiltinMethod{
		Fn: func(th *Thread, this Value, _ []Value) Value {
			switch rand.Intn(2) {
			case 0:
				return this.Get(th, randCol())
			case 1:
				this.Put(th, randCol(), randCol())
			}
			return nil
		},
		ParamSpec: ParamSpec0}

	var wg sync.WaitGroup
	run := func() {
		th := &Thread{}
		for range nActions {
			switch rand.Intn(12) {
			case 0:
				getrec().Get(th, randCol())
			case 1:
				getrec().Put(th, randCol(), randCol())
			case 2:
				r := NewSuRecord()
				r.SetConcurrent()
				r.AttachRule(StrVal("c"), rule)
				r.AttachRule(StrVal("d"), rule)
				setrec(r)
			case 3:
				r := SuRecordFromRow(row, SimpleHeader(cols), "", nil, 0)
				r.SetConcurrent()
				r.AttachRule(StrVal("c"), rule)
				r.AttachRule(StrVal("d"), rule)
				setrec(r)
			case 4:
				r := getrec().Copy().(*SuRecord)
				r.SetConcurrent()
				setrec(r)
			case 5:
				getrec().ToObject()
			case 6:
				getrec().Delete(th, randCol())
			case 7:
				getrec().Invalidate(th, string(randCol()))
			case 8:
				getrec().ToRecord(th, SimpleHeader(cols))
			case 9:
				getrec().GetDeps(string(randCol()))
			case 10:
				getrec().SetDeps(string(randCol()), "a,c")
			case 11:
				func() {
					// ignore object-modified-during-iteration
					defer func() { recover() }()
					getrec().Display(th)
				}()
			}
		}
	}
	for range nThreads {
		wg.Go(run)
	}
	wg.Wait()
}

func TestSuRecord_validRule(t *testing.T) {
	test := func(s string, expected bool) {
		assert.This(validRule(s)).Is(expected)
	}
	test("foo", true)
	test("foo_bar", true)
	test("foo?_bar", true)
	test("123", true)

	test("foo\n", false)
	test("\nfoo", false)
	test("foo bar", false)
	test(strings.Repeat("x", maxRule+1), false)
}

func TestSuRecord_RuleSetConcurrentUnlock(t *testing.T) {
	rec := NewSuRecord()

	ruleA := &SuBuiltinMethod{
		Fn: func(th *Thread, this Value, _ []Value) Value {
			this.(*SuRecord).SetConcurrent()
			return SuStr("a_value")
		},
		ParamSpec: ParamSpec0}

	ruleB := &SuBuiltinMethod{
		Fn: func(th *Thread, this Value, _ []Value) Value {
			return SuStr("b_value")
		},
		ParamSpec: ParamSpec0}

	rec.AttachRule(StrVal("a"), ruleA)
	rec.AttachRule(StrVal("b"), ruleB)

	hdr := SimpleHeader([]string{"a", "b"})
	th := &Thread{}
	rec.ToRecord(th, hdr)
}

func BenchmarkSuRecord(b *testing.B) {
	th := &Thread{}
	var rec SuRecord
	for b.Loop() {
		rec = SuRecord{}
		rec.Get(th, SuStr("foo"))
	}
}

func TestSuRecord_lazyDeps(t *testing.T) {
	flds := []string{"a", "b", "r", "r_deps"}
	hdr := NewHeader([][]string{flds}, flds)
	var b RecordBuilder
	b.Add(SuInt16(1))
	b.Add(SuInt16(2))
	b.Add(SuInt16(3))
	b.Add(SuStr("a"))
	row := NewRow(b.Build())

	// newRec returns a record with a stored dependency of r on a
	// and an attached rule x that uses b
	newRec := func() (*Thread, *SuRecord) {
		th := &Thread{}
		r := SuRecordFromRow(row, hdr, "", nil, 0)
		rule := &SuBuiltinMethod0{SuBuiltin1: SuBuiltin1{
			Fn: func(this Value) Value {
				return this.Get(th, SuStr("b"))
			}, BuiltinParams: BuiltinParams{}}}
		r.AttachRule(SuStr("x"), rule)
		assert.T(t).This(r.Get(th, SuStr("x"))).Is(SuInt16(2))
		// calling a rule should not load the stored dependencies
		assert.T(t).That(!r.depsLoaded)
		assert.T(t).This(r.dependents).Is(map[string][]string{"b": {"x"}})
		return th, r
	}
	both := func(r *SuRecord) {
		t.Helper()
		assert.T(t).This(r.GetDeps("r")).Is(SuStr("a"))
		assert.T(t).This(r.GetDeps("x")).Is(SuStr("b"))
	}

	_, r := newRec()
	both(r)

	th, r := newRec()
	r.Put(th, SuStr("a"), SuInt16(9))
	assert.T(t).That(r.invalid["r"]) // stored
	assert.T(t).That(!r.invalid["x"])
	r.Put(th, SuStr("b"), SuInt16(9))
	assert.T(t).That(r.invalid["x"]) // added by rule
	both(r)

	_, r = newRec()
	both(r.Copy().(*SuRecord))

	th, r = newRec()
	r.Delete(th, SuStr("b"))
	both(r)

	_, r = newRec()
	r.DeleteAll()
	both(r)

	_, r = newRec()
	r.SetDeps("r", "a,b")
	assert.T(t).This(r.dependents["a"]).Is([]string{"r"}) // no duplicate
	assert.T(t).This(r.dependents["b"]).Is([]string{"x", "r"})

	_, r = newRec()
	r.Clear()
	assert.T(t).This(r.GetDeps("r")).Is(EmptyStr)
	assert.T(t).This(r.GetDeps("x")).Is(EmptyStr)
}

func TestSuRecord_badDeps(t *testing.T) {
	flds := []string{"a", "r_deps"}
	hdr := NewHeader([][]string{flds}, flds)
	var b RecordBuilder
	b.Add(SuInt16(1))
	b.Add(EmptyObject) // invalid, should be a string
	r := SuRecordFromRow(NewRow(b.Build()), hdr, "", nil, 0)
	r.addDependent("x", "a")
	// should fail every time, not just the first
	for range 2 {
		assert.T(t).This(func() { r.Put(nil, SuStr("a"), SuInt16(9)) }).
			Panics("can't convert")
		assert.T(t).That(!r.depsLoaded)
		assert.T(t).This(r.dependents).Is(map[string][]string{"a": {"x"}})
	}
	r.SetReadOnly()
	assert.T(t).This(func() { r.DeleteAll() }).Panics("readonly")
}

// TestEmptyRecord_concurrent is primarily for go test -race
func TestEmptyRecord_concurrent(t *testing.T) {
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			assert.T(t).This(func() { EmptyRecord.DeleteAll() }).Panics("readonly")
			assert.T(t).This(func() { EmptyRecord.Delete(nil, SuStr("a")) }).
				Panics("readonly")
			assert.T(t).This(func() { EmptyRecord.Put(nil, SuStr("a"), One) }).
				Panics("readonly")
			assert.T(t).This(EmptyRecord.GetDeps("a")).Is(EmptyStr)
			assert.T(t).This(EmptyRecord.Copy().ListSize()).Is(0)
		})
	}
	wg.Wait()
}

// TestEmptyObject_concurrent is primarily for go test -race
func TestEmptyObject_concurrent(t *testing.T) {
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			ob := EmptyObject.Copy().(*SuObject)
			ob.Add(One)
			assert.T(t).This(ob.Size()).Is(1)
		})
	}
	wg.Wait()
	assert.T(t).This(EmptyObject.Size()).Is(0)
}

func TestSuRecord_lower(t *testing.T) {
	th := &Thread{}
	rule := func(fn func(th *Thread, this Value) Value) Value {
		return &SuBuiltinMethodRaw{Fn: func(th *Thread, _ *ArgSpec, this Value, _ []Value) Value {
			return fn(th, this)
		}}
	}
	get := func(field string) Value {
		return rule(func(th *Thread, this Value) Value {
			return this.Get(th, SuStr(field))
		})
	}
	flds := []string{"foo", "x"}
	hdr := NewHeader([][]string{flds}, append(flds, "foo_lower!"))
	row := NewRow(new(RecordBuilder).Add(SuStr("Abc")).Add(SuStr("x")).Build())
	fromRow := func() *SuRecord { return SuRecordFromRow(row, hdr, "", nil, 0) }
	fromOb := func() *SuRecord {
		r := &SuRecord{}
		r.Set(SuStr("foo"), SuStr("Abc"))
		return r
	}
	for _, newRec := range []func() *SuRecord{fromRow, fromOb} {
		// a rule using foo_lower! is updated when foo changes
		r := newRec()
		r.AttachRule(SuStr("bar"), get("foo_lower!"))
		assert.T(t).This(r.Get(th, SuStr("bar"))).Is(SuStr("abc"))
		assert.T(t).This(r.GetDeps("bar")).Is(SuStr("foo"))
		r.Put(th, SuStr("foo"), SuStr("DEF"))
		assert.T(t).This(r.Get(th, SuStr("bar"))).Is(SuStr("def"))
		assert.T(t).This(r.Get(th, SuStr("foo_lower!"))).Is(SuStr("def"))
	}

	// foo_lower! when foo itself is from a rule
	r := &SuRecord{}
	r.Set(SuStr("x"), SuStr("Abc"))
	r.AttachRule(SuStr("foo"), get("x"))
	r.AttachRule(SuStr("bar"), get("foo_lower!"))
	assert.T(t).This(r.Get(th, SuStr("foo_lower!"))).Is(SuStr("abc"))
	assert.T(t).This(r.Get(th, SuStr("bar"))).Is(SuStr("abc"))
	r.Put(th, SuStr("x"), SuStr("DEF"))
	assert.T(t).This(r.Get(th, SuStr("bar"))).Is(SuStr("def"))
	r.Put(th, SuStr("x"), SuStr("GHI"))
	assert.T(t).This(r.Get(th, SuStr("foo_lower!"))).Is(SuStr("ghi"))

	// a rule for foo that uses foo_lower! does not loop
	r = &SuRecord{}
	r.AttachRule(SuStr("foo"), rule(func(th *Thread, this Value) Value {
		assert.T(t).That(this.Get(th, SuStr("foo_lower!")) == nil)
		return SuStr("Foo")
	}))
	assert.T(t).This(r.Get(th, SuStr("foo_lower!"))).Is(SuStr("foo"))
	assert.T(t).This(r.GetDeps("foo")).Is(EmptyStr)
}
