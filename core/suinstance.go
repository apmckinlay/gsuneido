// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package core

import (
	"github.com/apmckinlay/gsuneido/core/types"
	"github.com/apmckinlay/gsuneido/util/assert"
)

// SuInstance is an instance of an SuClass
type SuInstance struct {
	ValueBase[*SuInstance]
	class *SuClass // same as parents.classes[0]
	MemBase
	parents       *SuClassChain
	useDeepEquals bool
}

func NewInstance(th *Thread, class *SuClass) *SuInstance {
	parents := getParents(th, class)
	useDeepEquals := class.get2(th, "UseDeepEquals", parents.classes) == True
	return &SuInstance{MemBase: NewMemBase(),
		class: class, parents: parents, useDeepEquals: useDeepEquals}
}

// getParents captures the inheritance chain (and caches it on the class).
// Otherwise, the chain via SuClass Base is indirect by global number,
// and if a parent is modified incompatibly or with an error
// then existing (running) instances can fail.
func getParents(th *Thread, class *SuClass) *SuClassChain {
	// Use cached parents on class if valid.
	// Still have to follow inheritance chain to validate, but no allocation.
	parents := class.GetParents()
	if parents != nil {
		c := class
		for _, p := range parents.classes {
			if c != p {
				parents = nil // cached is invalid
				break
			}
			c = c.Parent(th)
		}
		if parents != nil {
			return parents // cached is valid
		}
	}

	loops := 0
	parentSlice := make([]*SuClass, 0, 4)
	for c := class; c != nil; c = c.Parent(th) {
		parentSlice = append(parentSlice, c)
		if loops++; loops > 64 {
			panic("too many levels of inheritance, possible loop")
		}
	}
	parents = &SuClassChain{classes: parentSlice}
	class.SetParents(parents) // cache on class
	return parents
}

func (ob *SuInstance) Parents() []*SuClass {
	return ob.parents.classes
}

func (ob *SuInstance) FindParent(name string) *SuClass {
	for _, c := range ob.parents.classes {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func (ob *SuInstance) Base() *SuClass {
	return ob.class
}

// ToString is used by Cat, Display, and Print
// to handle user defined ToString
func (ob *SuInstance) ToString(th *Thread) string {
	f := ob.class.get2(th, "ToString", ob.parents.classes)
	if f != nil && th != nil {
		x := th.CallThis(f, ob)
		if x != nil {
			if s, ok := x.ToStr(); ok {
				return s
			}
		}
		panic("ToString should return a string")
	}
	return ob.String()
}

func (ob *SuInstance) Copy() *SuInstance {
	return &SuInstance{MemBase: ob.MemBase.Copy(),
		class: ob.class, parents: ob.parents, useDeepEquals: ob.useDeepEquals}
}

// Value interface --------------------------------------------------

var _ Value = (*SuInstance)(nil)

func (ob *SuInstance) String() string {
	if ob.class.Name != "" {
		return ob.class.Name + "()"
	}
	return "/* instance */"
}

func (*SuInstance) Type() types.Type {
	return types.Instance
}

func (ob *SuInstance) Get(th *Thread, m Value) Value {
	ob.Lock()
	defer ob.Unlock()
	return ob.get(th, m)
}
func (ob *SuInstance) get(th *Thread, m Value) Value {
	if ms, ok := m.ToStr(); ok {
		if x, ok := ob.Data[ms]; ok {
			return x
		}
	}
	x := ob.get1(th, m)
	if m, ok := x.(*SuMethod); ok {
		m.this = ob // adjust 'this' to be instance, not method class
	}
	return x
}

func (ob *SuInstance) get1(th *Thread, m Value) Value {
	ob.Unlock() // can't hold lock because it may call getter
	defer ob.Lock()
	return ob.class.get1(th, ob, m, ob.parents.classes)
}

func (ob *SuInstance) Put(_ *Thread, m Value, v Value) {
	if ob.Lock() {
		defer ob.Unlock()
	}
	ob.put(m, v)
}
func (ob *SuInstance) put(m Value, v Value) {
	if ob.concurrent {
		v.SetConcurrent()
	}
	ob.Data[AsStr(m)] = v
}

func (ob *SuInstance) GetPut(th *Thread, m Value, v Value,
	op func(x, y Value) Value, retOrig bool) Value {
	ob.Lock()
	defer ob.Unlock()
	orig := ob.get(th, m)
	if orig == nil {
		MemberNotFound(m)
	}
	v = op(orig, v)
	ob.put(m, v)
	if retOrig {
		return orig
	}
	return v
}

// Equal uses deepEqual if both instances have UseDeepEquals,
// otherwise it uses reference/pointer equality like Same?
func (ob *SuInstance) Equal(other any) bool {
	ob2, ok := other.(*SuInstance)
	if !ok || ob.class != ob2.class {
		return false
	}
	if ob.useDeepEquals && ob2.useDeepEquals {
		return deepEqual(ob, ob2)
	}
	return ob == ob2
}

func (ob *SuInstance) SetConcurrent() {
	if ob.SetConc() {
		for _, v := range ob.Data {
			v.SetConcurrent() // recursive, deep
		}
	}
}

// InstanceMethods is initialized by the builtin package
var InstanceMethods Methods

func (ob *SuInstance) Lookup(th *Thread, method string) Value {
	if method == "*new*" {
		panic("can't create instance of instance")
	}
	if f, ok := InstanceMethods[method]; ok {
		return f
	}
	return ob.class.lookup(th, method, ob.parents.classes)
}

func (ob *SuInstance) Call(th *Thread, _ Value, as *ArgSpec) Value {
	parents := ob.parents.classes
	if f := ob.class.get2(th, "Call", parents); f != nil {
		return f.Call(th, ob, as)
	}
	if f := ob.class.get2(th, "Default", parents); f != nil {
		da := &defaultAdapter{fn: f, method: "Call"}
		return da.Call(th, ob, as)
	}
	panic("method not found: Call")
}

// Finder implements Findable
func (ob *SuInstance) Finder(_ *Thread, fn func(Value, *MemBase) Value) Value {
	if x := fn(ob, &ob.MemBase); x != nil {
		return x
	}
	assert.That(ob.parents.Class() == ob.class)
	for _, p := range ob.parents.classes {
		if x := fn(p, &p.MemBase); x != nil {
			return x
		}
	}
	return nil
}

var _ Findable = (*SuInstance)(nil)

// instance is promoted to types that embed *SuInstance. It is used by Find.
func (ob *SuInstance) instance() *SuInstance {
	return ob
}

func (ob *SuInstance) Delete(key Value) {
	if ob.Lock() {
		defer ob.Unlock()
	}
	delete(ob.Data, ToStr(key))
}

func (ob *SuInstance) Clear() {
	if ob.Lock() {
		defer ob.Unlock()
	}
	ob.Data = map[string]Value{}
}

func (ob *SuInstance) size() int {
	return len(ob.Data)
}

func (ob *SuInstance) CompareAndSet(key, newval, oldval Value) bool {
	if ob.Lock() {
		defer ob.Unlock()
	}
	// only looks at instance itself, not parent classes
	if x := ob.Data[ToStr(key)]; x == oldval { // intentionally ==
		ob.put(key, newval)
		return true
	}
	return false
}
