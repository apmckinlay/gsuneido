// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package core

import (
	"errors"
	"fmt"
	"log"
	"maps"
	"runtime"
	"strings"
	"sync/atomic"

	"slices"

	"github.com/apmckinlay/gsuneido/core/trace"
	"github.com/apmckinlay/gsuneido/core/types"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/dbg"
	"github.com/apmckinlay/gsuneido/util/exit"
	"github.com/apmckinlay/gsuneido/util/list"
	"github.com/apmckinlay/gsuneido/util/pack"
	"github.com/apmckinlay/gsuneido/util/regex"
	"github.com/apmckinlay/gsuneido/util/slc"
	"github.com/apmckinlay/gsuneido/util/str"
	"github.com/apmckinlay/gsuneido/util/varint"
)

var EmptyRecord = func() *SuRecord {
	r := &SuRecord{ob: SuObject{readonly: true, defval: EmptyStr}}
	r.ob.concurrent = true
	r.ob.copyCount = new(atomic.Int32) // so incCopyCount does not set it
	r.depsLoaded = true                // so ensureDeps does not modify it, since it does not lock
	return r
}()
var _ = exit.Add("EmptyRecord", func() { assert.That(EmptyRecord.ob.Size() == 0) })

// SuRecord is an SuObject with observers and rules and a default value of "".
// Uses the lock from SuObject.
// Use NewSuRecord since zero value doesn't set default.
type SuRecord struct {
	ValueBase[SuRecord]
	suRec
	ob SuObject
}

type suRec struct {
	// attachedRules is from record.AttachRule(key,fn)
	attachedRules map[string]Value

	// tran is the database transaction used to read the record
	tran *SuTran
	// invalid is the fields that need to be recalculated
	invalid map[string]bool
	// dependents are the fields that depend on a field.
	// It does not include the stored dependencies until ensureDeps.
	dependents map[string][]string
	// header is the Header for row
	hdr *Header
	// table is the table the record came from if it's updateable, else ""
	table string
	// invalidated accumulates keys needing observers called
	invalidated str.Queue

	// row is used when it is from the database
	row Row
	// activeObservers is used to prevent infinite recursion
	activeObservers ActiveObserverList
	// observers is from record.Observer(fn)
	observers ValueList
	// recoff is the record offset in the database
	recoff uint64
	// status
	status Status
	// userow is true when we want to use data in row as well as ob
	userow bool
	// depsLoaded is true when dependents includes the stored (_deps) dependencies
	depsLoaded bool
}

type Status byte

const (
	NEW Status = iota
	OLD
	DELETED
)

type ValueList = list.List[Value]
type ActiveObserverList = list.List[activeObserver]

func NewSuRecord() *SuRecord {
	return &SuRecord{ob: SuObject{defval: EmptyStr}}
}

// SuRecordFromObject creates a record from an arguments object
// WARNING: it does not copy the data, the original object should be discarded
func SuRecordFromObject(ob *SuObject) *SuRecord {
	return &SuRecord{
		ob: SuObject{list: ob.list, named: ob.named, defval: EmptyStr}}
}

func SuRecordFromRow(row Row, hdr *Header, table string, tran *SuTran, off uint64) *SuRecord {
	rec := SuRecord{ob: SuObject{defval: EmptyStr},
		row: row, hdr: hdr, tran: tran, userow: true, status: OLD}
	if table != "" {
		rec.table = table
		rec.recoff = off
	}
	return &rec
}

// ensureDeps merges the stored dependencies (_deps fields) into dependents.
// It must be called before reading dependents or clearing row.
// It is not required to call rules or add dependencies.
// Loading is slow, and is not needed to just read rules e.g. in a where.
func (r *SuRecord) ensureDeps() {
	if r.depsLoaded {
		return
	}
	stored := deps(r.row, r.hdr) // may panic, so do before modifying r
	added := r.dependents
	r.dependents = stored
	r.depsLoaded = true
	for to, froms := range added {
		for _, from := range froms {
			r.addDep(from, to)
		}
	}
}

// addDep adds to dependents if it is not already there.
// It returns true if it was added.
func (r *SuRecord) addDep(from, to string) bool {
	if slices.Contains(r.dependents[to], from) {
		return false
	}
	if r.dependents == nil {
		r.dependents = make(map[string][]string)
	}
	r.dependents[to] = append(r.dependents[to], from)
	return true
}

func deps(row Row, hdr *Header) map[string][]string {
	dependents := map[string][]string{}
	if !row.Eof() {
		for _, flds := range hdr.Fields {
			for _, f := range flds {
				if strings.HasSuffix(f, "_deps") {
					val := Unpack(row.GetRaw(hdr, f))
					deps := str.Split(ToStr(val), ",")
					f = f[:len(f)-5]
					for _, d := range deps {
						if !slices.Contains(dependents[d], f) {
							dependents[d] = append(dependents[d], f)
						}
					}
				}
			}
		}
	}
	return dependents
}

func (r *SuRecord) Copy() Container {
	r.Lock()
	defer r.Unlock()
	return r.slice(0)
}

// slice returns a copy of a record, omitting the first n list values
func (r *SuRecord) slice(n int) *SuRecord {
	// keep row and hdr even if unpacked, to help ToRecord
	return &SuRecord{
		ob:         *r.ob.slice(n),
		row:        r.row,
		hdr:        r.safeHdr(),
		userow:     r.userow,
		status:     r.status,
		dependents: r.copyDeps(),
		depsLoaded: true,
		invalid:    r.copyInvalid()}
}

func (r *SuRecord) safeHdr() *Header {
	if r.ob.concurrent {
		return r.hdr.Dup() // Header cache not thread safe
	}
	return r.hdr
}

func (r *SuRecord) copyDeps() map[string][]string {
	r.ensureDeps()
	copy := make(map[string][]string, len(r.dependents))
	for k, v := range r.dependents {
		copy[k] = slc.Clone(v)
	}
	return copy
}

func (r *SuRecord) copyInvalid() map[string]bool {
	copy := make(map[string]bool, len(r.invalid))
	maps.Copy(copy, r.invalid)
	return copy
}

func (*SuRecord) Type() types.Type {
	return types.Record
}

func (r *SuRecord) String() string {
	return r.Display(nil)
}

func (r *SuRecord) Display(th *Thread) string {
	buf := limitBuf{}
	r.rstring(th, &buf, nil)
	return buf.String()
}

func (r *SuRecord) rstring(th *Thread, buf *limitBuf, inProgress vstack) {
	r.ToObject().rstring2(th, buf, "[", "]", inProgress)
}

var _ recursable = (*SuRecord)(nil)

func (r *SuRecord) Show() string {
	return r.ToObject().show("[", "]", nil)
}

func (r *SuRecord) Compare(other Value) int {
	return deepCompare(r, other)
}

func (r *SuRecord) Equal(other any) bool {
	val, ok := other.(Value)
	return ok && deepEqual(r, val)
}

func (r *SuRecord) Hash() uint64 {
	return r.ToObject().Hash()
}

func (r *SuRecord) Hash2() uint64 {
	return r.ToObject().Hash2()
}

func (r *SuRecord) RangeTo(from int, to int) Value {
	return r.ob.RangeTo(from, to)
}

func (r *SuRecord) RangeLen(from int, n int) Value {
	return r.ob.RangeLen(from, n)
}

func (r *SuRecord) ToContainer() (Container, bool) {
	return r, true
}

// SetConcurrent for SuRecord differs from SuObject.
// Unlike SuObject, SuRecord needs to lock when readonly
// because it modifies dependents and hdr's cache etc.
func (r *SuRecord) SetConcurrent() {
	if !r.ob.concurrent {
		r.ob.concurrent = true
		r.ob.shouldLock = true
		if r.ob.copyCount == nil {
			r.ob.copyCount = new(atomic.Int32)
		}
		// need to dup hdr because it may be shared by multiple SuRecords
		// and because of its cache it is not readonly/threadsafe
		r.hdr = r.hdr.Dup()
		for _, rule := range r.attachedRules {
			rule.SetConcurrent()
		}
		for _, ob := range r.observers.List {
			ob.SetConcurrent()
		}
		// in case an observer removes itself while active
		for _, ao := range r.activeObservers.List {
			ao.obs.SetConcurrent()
		}
		r.ob.SetChildConc()
	}
}

func (r *SuRecord) Lock() bool {
	return r.ob.Lock()
}

func (r *SuRecord) Unlock() bool {
	return r.ob.Unlock()
}

func (r *SuRecord) IsConcurrent() Value {
	return r.ob.IsConcurrent()
}

// Container --------------------------------------------------------

var _ Container = (*SuRecord)(nil) // includes Value and Lockable

func (r *SuRecord) ToObject() *SuObject {
	r.Lock()
	defer r.Unlock()
	return r.toObject()
}
func (r *SuRecord) toObject() *SuObject {
	if r.userow {
		for ri, rf := range r.hdr.Fields {
			for fi, f := range rf {
				if f != "-" && !strings.HasSuffix(f, "_deps") {
					key := StrVal(f)
					if !r.ob.hasKey(key) {
						if raw := r.row.Get(ri).GetRaw(fi); raw != "" {
							if name, ok := PackedForward(raw); ok {
								r.attachRule(f, r.fwdRule(f, name))
							} else {
								r.cache(key, Unpack(raw))
							}
						}
					}
				}
			}
		}
		r.userow = false
		// keep row for ToRecord
	}
	return &r.ob
}

func (r *SuRecord) Add(val Value) {
	r.ob.Add(val)
}

func (r *SuRecord) Insert(at int, val Value) {
	r.ob.Insert(at, val)
}

func (r *SuRecord) HasKey(key Value) bool {
	r.Lock()
	defer r.Unlock()
	if r.ob.hasKey(key) {
		return true
	}
	if r.userow {
		if k, ok := key.ToStr(); ok {
			return r.row.GetRaw(r.hdr, k) != ""
		}
	}
	return false
}

func (r *SuRecord) Set(key, val Value) {
	r.Put(nil, key, val)
}

func (r *SuRecord) Clear() {
	r.Lock()
	defer r.Unlock()
	r.ob.deleteAll()
	r.suRec = suRec{}
}

func (r *SuRecord) DeleteAll() {
	r.Lock()
	defer r.Unlock()
	r.ob.mustBeMutable() // before ensureDeps, which may panic
	r.ensureDeps()       // before clearing row
	r.ob.deleteAll()
	r.row = Row{}
	r.userow = false
}

func (r *SuRecord) SetReadOnly() {
	// unpack fully before setting readonly
	// because lazy unpack will no longer be able to save values
	r.ToObject()
	r.ob.SetReadOnly()
}

func (r *SuRecord) IsReadOnly() bool {
	return r.ob.IsReadOnly()
}

func (r *SuRecord) isReadOnly() bool {
	return r.ob.isReadOnly()
}

func (r *SuRecord) IsNew() bool {
	return r.status == NEW
}

func (r *SuRecord) Delete(th *Thread, key Value) Value {
	return r.delete(th, key, r.ob.delete)
}

func (r *SuRecord) Erase(th *Thread, key Value) Value {
	return r.delete(th, key, r.ob.erase)
}

func (r *SuRecord) delete(th *Thread, key Value, fn func(Value) Value) Value {
	r.Lock()
	defer r.Unlock()
	r.ensureDeps()
	r.ob.mustBeMutable()
	r.toObject()
	r.row = Row{}
	v := fn(key)
	if v != nil {
		if keystr, ok := key.ToStr(); ok {
			r.invalidateDependents(keystr)
			r.callObservers(th, keystr)
		}
	}
	return v
}

func (r *SuRecord) ListSize() int {
	return r.ob.ListSize()
}

func (r *SuRecord) ListGet(i int) Value {
	return r.ob.ListGet(i)
}

func (r *SuRecord) NamedSize() int {
	r.Lock()
	defer r.Unlock()
	if r.userow {
		return r.rowSize()
	}
	return r.ob.named.Size()
}

func (r *SuRecord) rowSize() int {
	n := r.ob.named.Size()
	for ri, rf := range r.hdr.Fields {
		for fi, f := range rf {
			if f != "-" && !strings.HasSuffix(f, "_deps") {
				key := StrVal(f)
				if !r.ob.hasKey(key) {
					if val := r.row.Get(ri).GetRaw(fi); val != "" {
						n++
					}
				}
			}
		}
	}
	return n
}

func (r *SuRecord) ArgsIter() func() (Value, Value) {
	return r.ToObject().ArgsIter()
}

func (r *SuRecord) Iter2(list bool, named bool) func() (Value, Value) {
	return r.ToObject().Iter2(list, named)
}

func (r *SuRecord) Slice(n int) Container {
	r.Lock()
	defer r.Unlock()
	return r.slice(n)
}

func (r *SuRecord) Iter() Iter {
	r.Lock()
	defer r.Unlock()
	r.toObject()
	return obIterLocked(&r.ob, &r.ob, true, true, iterValues)
}

// ------------------------------------------------------------------

func (r *SuRecord) Put(th *Thread, keyval, val Value) {
	r.Lock()
	defer r.Unlock()
	r.put(th, keyval, val)
}
func (r *SuRecord) put(th *Thread, keyval, val Value) {
	r.trace("Put", keyval, "=", val)
	r.ensureDeps()
	if key, ok := keyval.ToStr(); ok {
		delete(r.invalid, key)
		old := r.ob.getIfPresent(keyval)
		if old == nil && r.userow {
			old = r.getFromRow(key)
		}
		r.ob.set(keyval, val)
		if old != nil && r.same(old, val) {
			return
		}
		r.invalidateDependents(key)
		r.callObservers(th, key)
	} else { // key not a string
		r.ob.set(keyval, val)
	}
}

func (*SuRecord) same(x, y Value) bool {
	// only use Equal with simple values to avoid deadlock
	if x.Type() <= types.Date && y.Type() <= types.Date {
		return x.Equal(y) // compare by value
	}
	return x == y // compare by reference
}

func (r *SuRecord) invalidateDependents(key string) {
	r.trace("invalidate dependents of", key)
	for _, d := range r.dependents[key] {
		r.invalidate(d)
	}
}

func (r *SuRecord) GetPut(th *Thread, m, v Value,
	op func(x, y Value) Value, retOrig bool) Value {
	r.Lock()
	defer r.Unlock()
	orig := r.get(th, m)
	if orig == nil {
		MemberNotFound(m)
	}
	v = op(orig, v)
	r.put(th, m, v)
	if retOrig {
		return orig
	}
	return v
}

func (r *SuRecord) Invalidate(th *Thread, key string) {
	r.Lock()
	defer r.Unlock()
	r.ensureDeps()
	r.invalidate(key)
	r.callObservers(th, key)
}

func (r *SuRecord) invalidate(key string) {
	if r.invalid[key] {
		return
	}
	r.invalidated.Add(key) // for observers
	if r.invalid == nil {
		r.invalid = make(map[string]bool)
	}
	r.trace("invalidate", key)
	r.invalid[key] = true
	r.invalidateDependents(key)
}

func (r *SuRecord) PreSet(key, val Value) {
	r.ob.Set(key, val)
}

func (r *SuRecord) Observer(ofn Value) {
	if r.Lock() {
		ofn.SetConcurrent()
	}
	defer r.Unlock()
	r.observers.List = slc.Clone(r.observers.List) // copy on write
	r.observers.Push(ofn)
}

func (r *SuRecord) RemoveObserver(ofn Value) bool {
	r.Lock()
	defer r.Unlock()
	r.observers.List = slc.Clone(r.observers.List) // copy on write
	return r.observers.Remove(ofn)
}

func (r *SuRecord) callObservers(th *Thread, key string) {
	r.callObservers2(th, key)
	for !r.invalidated.Empty() {
		if k := r.invalidated.Take(); k != key {
			r.callObservers2(th, k)
		}
	}
}

func (r *SuRecord) callObservers2(th *Thread, key string) {
	for _, ofn := range r.observers.List {
		if !r.activeObservers.Has(activeObserver{ofn, key}) {
			func(ofn Value, key string) {
				r.activeObservers.Push(activeObserver{ofn, key})
				defer r.activeObservers.Pop()
				func() {
					r.Unlock() // can't hold lock while calling observer
					defer r.Lock()
					th.PushCall(ofn, r, argSpecMember, StrVal(key))
				}()
			}(ofn, key)
		}
	}
}

var argSpecMember = &ArgSpec{Nargs: 1,
	Spec: []byte{0}, Names: []Value{StrVal("member")}}

type activeObserver struct {
	obs Value
	key string
}

func (a activeObserver) Equal(other any) bool {
	b, ok := other.(activeObserver)
	return ok && a.key == b.key && a.obs.Equal(b.obs)
}

// ------------------------------------------------------------------

// Get returns the value associated with a key, or defval if not found
func (r *SuRecord) Get(th *Thread, key Value) Value {
	r.Lock()
	defer r.Unlock()
	return r.get(th, key)
}
func (r *SuRecord) get(th *Thread, key Value) Value {
	r.trace("Get", key)
	if val := r.getIfPresent(th, key); val != nil {
		return val
	}
	return r.ob.defaultValue(key)
}

// GetIfPresent is the same as Get
// except it returns nil instead of defval for missing members
func (r *SuRecord) GetIfPresent(th *Thread, keyval Value) Value {
	r.Lock()
	defer r.Unlock()
	return r.getIfPresent(th, keyval)
}
func (r *SuRecord) getIfPresent(th *Thread, keyval Value) Value {
	result := r.ob.getIfPresent(keyval)
	if key, ok := keyval.ToStr(); ok {
		// only do record stuff when key is a string
		if th != nil {
			if ar := th.rules.top(); ar.rec == r { // identity (not Equal)
				r.addDependent(ar.key, key)
			}
		}
		if result == nil && r.userow {
			if x := r.getFromRow(key); x != nil {
				result = x
			}
		}
		if result == nil || r.invalid[key] {
			if x := r.getSpecial(th, key); x != nil {
				result = x
			} else if x = r.callRule(th, key); x != nil {
				result = x
			}
		}
	}
	return result
}

func (r *SuRecord) getFromRow(key string) Value {
	if strings.HasSuffix(key, "_lower!") {
		return nil // see getSpecial, the base field may have been modified
	}
	if raw := r.row.GetRaw(r.hdr, key); raw != "" {
		if name, ok := PackedForward(raw); ok {
			r.attachRule(key, r.fwdRule(key, name))
			return nil
		}
		val := Unpack(raw)
		// only cache what toObject would, otherwise reading adds a member
		if !r.ob.readonly && key != "-" &&
			!strings.HasSuffix(key, "_deps") {
			r.cache(StrVal(key), val)
		}
		return val
	}
	return nil
}

// cache saves a value unpacked from the row.
// It restores clock because this is not a logical modification,
// and another thread may do it between PackSize and Pack.
func (r *SuRecord) cache(key, val Value) {
	clock := r.ob.clock
	r.ob.set(key, val)
	r.ob.clock = clock
}

// deps is used by ToRecord to create the dependencies for a field
// but without unpacking if it's in the row
func (r *SuRecord) deps(th *Thread, key string) {
	result := r.ob.getIfPresent(StrVal(key))
	if th != nil {
		if ar := th.rules.top(); ar.rec == r { // identity (not Equal)
			r.addDependent(ar.key, key)
		}
	}
	if result == nil && r.userow {
		if s := r.row.GetRaw(r.hdr, key); s != "" {
			result = True
		}
	}
	if result == nil || r.invalid[key] {
		if x := r.getSpecial(th, key); x == nil {
			r.callRule(th, key)
		}
	}
}

// getPacked is used by ToRecord to build a Record for the database.
// It is like Get except it returns the value packed,
// using the already packed value from the row when possible.
// It does not add dependencies or handle special fields (e.g. _lower!)
func (r *SuRecord) getPacked(th *Thread, key string) string {
	result := r.ob.getIfPresent(StrVal(key)) // NOTE: ob.getIfPresent
	packed := ""
	if result == nil && !r.row.Eof() { // even if !r.userow
		if s := r.row.GetRaw(r.hdr, key); s != "" {
			packed = s
			result = True
		}
	}
	if result == nil || r.invalid[key] {
		if x := r.callRule(th, key); x != nil {
			result = x
		}
	}
	if result == nil {
		result = r.ob.defval
		if result == nil {
			return ""
		}
	}
	if packed != "" {
		return packed
	}
	return PackValue(result)
}

func (r *SuRecord) addDependent(from, to string) {
	// foo_lower! is not modified itself, it changes when foo does
	to = strings.TrimSuffix(to, "_lower!")
	if from == to {
		return
	}
	if r.addDep(from, to) {
		r.trace("add dependency for", from, "uses", to)
	}
}

// getSpecial handles _lower!
func (r *SuRecord) getSpecial(th *Thread, key string) Value {
	if strings.HasSuffix(key, "_lower!") {
		basekey := key[0 : len(key)-7]
		if val := r.getIfPresent(th, StrVal(basekey)); val != nil {
			if vs, ok := val.ToStr(); ok {
				val = StrVal(str.ToLower(vs))
			}
			return val
		}
	}
	return nil
}

func (r *SuRecord) callRule(th *Thread, key string) Value {
	// this needs to be done first
	// to handle non-rule fields that are set to invalid by invalidate
	delete(r.invalid, key)
	rule := r.getRule(th, key)
	if rule == nil || th.rules.has(r, key) {
		return nil
	}
	r.trace("call rule", key)
	val := r.catchRule(th, rule, key)
	if val != nil && !r.ob.readonly {
		r.ob.set(StrVal(key), val)
	}
	return val
}

func validRule(s string) bool {
	return len(s) < maxRule && ruleRx.Matches(s)
}

const maxRule = 256

var ruleRx = regex.Compile(`\A[_a-zA-Z0-9?!]+\Z`)

func (r *SuRecord) catchRule(th *Thread, rule Value, key string) Value {
	thNum := th.Num
	th.rules.push(r, key)
	defer func() {
		assert.That(th.Num == thNum) // i.e. not reused
		th.rules.pop()
		if e := recover(); e != nil {
			log.Println("ERROR: in rule for", key, e)
			WrapPanic(th, e, "rule for "+key)
		}
	}()
	r.Unlock() // can't hold lock while calling rule
	defer r.Lock()
	return th.CallThis(rule, r)
}

func WrapPanic(th *Thread, e any, suffix string) {
	switch e := e.(type) {
	case *SuExcept:
		s := string(e.SuStr) + " (" + suffix + ")"
		panic(&SuExcept{SuStr: SuStr(s), Callstack: e.Callstack})
	case error:
		if _, ok := errors.AsType[runtime.Error](e); ok {
			dbg.PrintStack()
			th.PrintStack()
		}
		panic(fmt.Errorf("%w (%s)", e, suffix))
	case Value:
		panic(ToStrOrString(e) + " (" + suffix + ")")
	default:
		panic(fmt.Sprint(e) + " (" + suffix + ")")
	}
}

// activeRules stack
type activeRules struct {
	list []activeRule
}
type activeRule struct {
	rec *SuRecord
	key string
}

func (ar *activeRules) push(r *SuRecord, key string) {
	ar.list = append(ar.list, activeRule{r, key})
}
func (ar *activeRules) top() activeRule {
	if len(ar.list) == 0 {
		return activeRule{}
	}
	return ar.list[len(ar.list)-1]
}
func (ar *activeRules) pop() {
	ar.list = ar.list[:len(ar.list)-1]
}
func (ar *activeRules) has(r *SuRecord, key string) bool {
	for _, x := range ar.list {
		if x.rec == r && x.key == key { // record identity (not Equal)
			return true
		}
	}
	return false
}

func (r *SuRecord) getRule(th *Thread, key string) Value {
	if th == nil || !validRule(key) {
		return nil
	}
	if rule, ok := r.attachedRules[key]; ok {
		assert.That(rule != nil)
		return rule
	}
	if r.ob.defval == nil {
		return nil
	}
	return Global.FindName(th, "Rule_"+key)
}

func (r *SuRecord) AttachRule(key, callable Value) {
	if r.Lock() {
		callable.SetConcurrent()
	}
	defer r.Unlock()
	r.attachRule(AsStr(key), callable)
}

func (r *SuRecord) attachRule(key string, callable Value) {
	if r.attachedRules == nil {
		r.attachedRules = make(map[string]Value)
	}
	r.attachedRules[key] = callable
}

func (r *SuRecord) GetDeps(key string) Value {
	r.Lock()
	defer r.Unlock()
	r.ensureDeps()
	var sb strings.Builder
	sep := ""
	for to, froms := range r.dependents {
		for _, from := range froms {
			if from == key {
				sb.WriteString(sep)
				sb.WriteString(to)
				sep = ","
			}
		}
	}
	return StrVal(sb.String())
}

func (r *SuRecord) SetDeps(key, deps string) {
	r.Lock()
	defer r.Unlock()
	if deps == "" {
		return
	}
	r.ensureDeps()
outer:
	for to := range strings.SplitSeq(deps, ",") {
		to = strings.TrimSpace(to)
		for _, from := range r.dependents[to] {
			if from == key {
				continue outer
			}
		}
		r.addDependent(key, to)
	}
}

func (r *SuRecord) Transaction() *SuTran {
	r.Lock()
	defer r.Unlock()
	return r.tran
}

// ToRecord converts this SuRecord to a Record to be stored in the database
func (r *SuRecord) ToRecord(th *Thread, hdr *Header) Record {
	r.Lock()
	defer r.Unlock()
	r.ensureDeps()
	fields := hdr.Fields[0]

	// ensure dependencies are created
	for _, f := range fields {
		if f != "-" {
			r.deps(th, f)
		}
	}

	// invert stored dependencies
	deps := map[string][]string{}
	for k, v := range r.dependents {
		for _, d := range v {
			dDeps := d + "_deps"
			if slices.Contains(fields, dDeps) {
				deps[dDeps] = append(deps[dDeps], k)
			}
		}
	}

	var rb RecordBuilder
	var tsField string
	var ts PackableValue
	for _, f := range fields {
		if f == "-" {
			rb.AddRaw("")
		} else if strings.HasSuffix(f, "_TS") { // also done in SuObject ToRecord
			if tsField != "" {
				panic("multiple _TS fields not supported")
			}
			tsField = f
			ts = th.Timestamp()
			rb.Add(ts)
		} else if d, ok := deps[f]; ok {
			rb.Add(SuStr(strings.Join(d, ",")))
		} else {
			rb.AddRaw(r.getPacked(th, f))
		}
	}
	if tsField != "" && !r.isReadOnly() {
		r.ob.set(StrVal(tsField), ts) // NOTE: ob.set
	}
	return rb.Trim().Build()
}

// RecordMethods is initialized by the builtin package
var RecordMethods Methods

var gnRecords = Global.Num("Records")

func (*SuRecord) Lookup(th *Thread, method string) Value {
	if m := RecordMethods[method]; m != nil {
		return m
	}
	// check builtin object methods before Records
	// because user defined methods should not override builtin methods
	if m := ObjectMethods[method]; m != nil {
		return m
	}
	if m := UserDef(th, gnRecords, method); m != nil {
		return m
	}
	return UserDef(th, gnObjects, method)
}

// Packable ---------------------------------------------------------

var _ Packable = (*SuRecord)(nil)

func (r *SuRecord) PackSize(hash *uint64) int {
	return r.PackSize2(hash, newPackStack())
}

func (r *SuRecord) PackSize2(hash *uint64, stack PackStack) int {
	var space [rawFieldsSpace]rawField
	if flds, clock, ok := r.rawFields(space[:0], stack.newFormat()); ok {
		*hash = *hash*31 + uint64(clock)
		if len(flds) == 0 {
			return 1 // just tag
		}
		newFormat := stack.newFormat()
		ps := 1             // tag
		ps += varint.Len(0) // list size
		ps += varint.Len(uint64(len(flds)))
		for _, f := range flds {
			n := packStrSize(f.name, newFormat)
			ps += varint.Len(uint64(n)) + n
			ps += varint.Len(uint64(len(f.raw))) + len(f.raw)
		}
		return ps
	}
	return r.ToObject().PackSize2(hash, stack)
}

func (r *SuRecord) Pack(hash *uint64, buf *pack.Encoder) {
	var space [rawFieldsSpace]rawField
	if flds, clock, ok := r.rawFields(space[:0], encNewFormat(buf)); ok {
		*hash = *hash*31 + uint64(clock) // must match PackSize2
		putObjectTag(buf, true)
		if len(flds) == 0 {
			return
		}
		buf.VarUint(0) // list size
		buf.VarUint(uint64(len(flds)))
		for _, f := range flds {
			buf.VarUint(uint64(packStrSizeEnc(f.name, buf)))
			PutPackedStr(buf, f.name)
			buf.VarUint(uint64(len(f.raw))).PutStr(f.raw)
		}
		return
	}
	r.ToObject().pack(hash, buf, true)
}

const rawFieldsSpace = 32

type rawField struct {
	name string
	raw  string
}

// rawFields returns the non-empty fields of an unmodified database record,
// sorted by name, so it can be packed from the packed values in the row
// without converting it to an object (see toObject).
// It returns false if the record has been converted or modified,
// or if the values are not packed in the requested format.
// It also returns false for the less common cases where
// toObject would attach rules (forwarded values) or a field is duplicated.
// The result must be the same as packing the object from toObject.
// It also returns the clock, so that it is read while locked.
func (r *SuRecord) rawFields(flds []rawField, newFormat bool) (
	[]rawField, uint32, bool) {
	r.Lock()
	defer r.Unlock()
	if !r.userow || r.ob.size() != 0 || newFormat != NewPackFormat() {
		return nil, 0, false
	}
	for ri, rf := range r.hdr.Fields {
		rec := r.row.Get(ri)
		for fi, f := range rf {
			if f == "-" || strings.HasSuffix(f, "_deps") {
				continue
			}
			raw := rec.GetRaw(fi)
			if raw == "" {
				continue
			}
			if PackedIsForward(raw) {
				return nil, 0, false
			}
			flds = append(flds, rawField{name: f, raw: raw})
		}
	}
	slices.SortFunc(flds, func(x, y rawField) int {
		return strings.Compare(x.name, y.name)
	})
	for i := 1; i < len(flds); i++ {
		if flds[i].name == flds[i-1].name {
			return nil, 0, false
		}
	}
	return flds, r.ob.clock, true
}

func UnpackRecord(s string) *SuRecord {
	r := NewSuRecord()
	unpackObject(s, &r.ob)
	return r
}

// database

func (r *SuRecord) Table() string {
	return r.table
}

func (r *SuRecord) DbDelete(th *Thread) {
	r.Lock()
	defer r.Unlock()
	r.ckModify("Delete")
	r.tran.Delete(th, r.table, r.recoff)
	r.status = DELETED
}

func (r *SuRecord) DbUpdate(th *Thread, ob Value) {
	var rec Record
	if ob == False {
		rec = r.ToRecord(th, r.hdr)
	} else {
		rec = ToContainer(ob).ToRecord(th, r.hdr)
	}
	r.Lock()
	defer r.Unlock()
	r.ckModify("Update")
	r.recoff = r.tran.Update(th, r.table, r.recoff, rec) // ??? ok while locked ???
}

func (r *SuRecord) ckModify(op string) {
	if r.tran == nil {
		panic("record." + op + ": no Transaction")
	}
	if r.status != OLD || r.recoff == 0 {
		panic("record." + op + ": not a database record")
	}
}

type forAddress SuRecord

func (r *forAddress) String() string {
	return fmt.Sprintf("%p", r)
}

func (r *SuRecord) trace(args ...any) {
	trace.Records.Println((*forAddress)(r), args...)
}

//-------------------------------------------------------------------

// fwdRule returns a rule to get the value of col, a PackForward to name
func (r *SuRecord) fwdRule(col, name string) Value {
	prev, stale := r.row.staleForward(r.hdr, name)
	// Get calls the rule for an empty field, so it isn't a problem.
	// This is normal on the client because the server flattens rows,
	// so a field from the other source of a union is empty instead of missing.
	stale = stale && prev != ""
	return fwdrule{field: StrVal(name), col: col, stale: stale, prev: prev}
}

type fwdrule struct {
	ValueBase[fwdrule]
	field Value
	col   string
	// stale means field is now something else, see [Row.staleForward]
	stale bool
	// prev is the packed value of the something else, for forwardWarning
	prev string
}

func (r fwdrule) Call(th *Thread, this Value, _ *ArgSpec) Value {
	if !r.stale {
		return this.Get(th, r.field)
	}
	name := ToStr(r.field)
	var val Value
	if rule := Global.FindName(th, "Rule_"+name); rule != nil {
		val = th.CallThis(rule, this)
	}
	if val == nil {
		val = EmptyStr
	}
	forwardWarning(r.col, name, r.prev, val)
	return val
}

func (r fwdrule) Equal(other any) bool {
	return r == other
}

func (fwdrule) SetConcurrent() {
	// ok for concurrent use
}
