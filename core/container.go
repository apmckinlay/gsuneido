// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package core

// Container is an interface to objects and records
type Container interface {
	Value
	Add(val Value)
	ListSize() int
	ListGet(i int) Value
	NamedSize() int
	Copy() Container
	Slice(n int) Container
	DeleteAll()
	Insert(at int, val Value)
	Erase(th *Thread, key Value) Value
	Delete(th *Thread, key Value) Value
	GetIfPresent(th *Thread, key Value) Value
	IsReadOnly() bool
	SetReadOnly()
	ArgsIter() func() (Value, Value)
	Iter2(list bool, named bool) func() (Value, Value)
	HasKey(key Value) bool
	ToObject() *SuObject
	ToRecord(th *Thread, hdr *Header) Record
	IsConcurrent() Value
}

// iterators

type iterKind byte

const (
	iterValues iterKind = iota
	iterMembers
	iterAssocs
)

func IterValues(ob Container, list, named bool) Iter {
	return newObIter(ob, list, named, iterValues)
}

func IterMembers(ob Container, list, named bool) Iter {
	return newObIter(ob, list, named, iterMembers)
}

func IterAssocs(ob Container, list, named bool) Iter {
	return newObIter(ob, list, named, iterAssocs)
}

// obIter keeps its state in fields rather than closures
// so starting an iteration is a single allocation.
type obIter struct {
	ob        Container
	src       *SuObject
	namedIter func() (Value, Value, bool)
	next      int
	version   int32
	list      bool
	named     bool
	kind      iterKind
}

func newObIter(ob Container, list, named bool, kind iterKind) *obIter {
	src := ob.ToObject()
	src.RLock()
	defer src.RUnlock()
	return obIterLocked(ob, src, list, named, kind)
}

// obIterLocked requires that the src lock is already held
func obIterLocked(ob Container, src *SuObject, list, named bool, kind iterKind) *obIter {
	if !list && !named { // neither means both, same as Iter2
		list, named = true, true
	}
	return &obIter{ob: ob, src: src, version: src.version,
		list: list, named: named, kind: kind}
}

func (it *obIter) Next() Value {
	ob := it.src
	ob.RLock()
	defer ob.RUnlock()
	ob.versionCheck(it.version)
	if it.list && it.next < len(ob.list) {
		i := it.next
		it.next++
		switch it.kind {
		case iterValues:
			return ob.list[i]
		case iterMembers:
			return IntVal(i)
		}
		return SuObjectOf(IntVal(i), ob.list[i])
	}
	if !it.named || (it.namedIter == nil && ob.named.Size() == 0) {
		return nil
	}
	if it.namedIter == nil {
		it.namedIter = ob.named.Iter()
	}
	k, v, ok := it.namedIter()
	if !ok {
		return nil
	}
	switch it.kind {
	case iterValues:
		return v
	case iterMembers:
		return k
	}
	return SuObjectOf(k, v)
}

func (it *obIter) Dup() Iter {
	return newObIter(it.ob, it.list, it.named, it.kind)
}

func (it *obIter) Infinite() bool {
	return false
}

func (it *obIter) SetConcurrent() {
	it.ob.SetConcurrent()
}

func (it *obIter) IsConcurrent() Value {
	return it.ob.IsConcurrent()
}

func (it *obIter) Instantiate() *SuObject {
	n := 0
	if it.list && !it.named {
		n = it.ob.ListSize()
	} else if !it.list && it.named {
		n = it.ob.NamedSize()
	} else {
		n = it.ob.ListSize() + it.ob.NamedSize()
	}
	InstantiateMax(n)
	list := make([]Value, n)
	i := 0
	for x := it.Next(); x != nil; x = it.Next() {
		list[i] = x
		InstantiateMax(len(list))
		i++
	}
	return NewSuObject(list)
}

var _ Iter = (*obIter)(nil)
