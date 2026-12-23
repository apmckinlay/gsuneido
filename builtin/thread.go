// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"runtime"
	"sync"
	"time"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/str"
)

// See also: call.go

type suThreadGlobal struct {
	SuBuiltin
}

func init() {
	Global.Builtin("Thread", &suThreadGlobal{
		SuBuiltin{Fn: threadCallClass, ParamSpec: params("(@args)")}})
}

type threadList struct {
	list map[int32]*Thread // map so we can remove
	lock sync.Mutex
}

var threads = threadList{list: map[int32]*Thread{}}

func (ts *threadList) add(th *Thread) {
	ts.lock.Lock()
	defer ts.lock.Unlock()
	ts.list[th.Num] = th
}

func (ts *threadList) remove(num int32) {
	ts.lock.Lock()
	defer ts.lock.Unlock()
	delete(ts.list, num)
}

func (ts *threadList) count() int {
	ts.lock.Lock()
	defer ts.lock.Unlock()
	return len(ts.list)
}

func threadCallClass(th *Thread, args []Value) Value {
	startThread(th, args, nil)
	return nil
}

func startThread(th *Thread, args []Value, wg *sync.WaitGroup) {
	ob := args[0].(*SuObject)
	ob.SetConcurrent()
	var fn Value
	if block := ob.NamedGet(StrVal("block")); block != nil {
		fn = block
		ob.Delete(th, StrVal("block"))
	} else {
		fn = ob.ListGet(0)
		ob.Delete(th, Zero)
	}
	NoteThreadClosure(fn)
	t2 := th.NewChild()
	if name := ob.NamedGet(StrVal("name")); name != nil {
		threadName(t2, name)
		ob.Delete(th, StrVal("name"))
	}
	threads.add(t2)
	if wg != nil {
		wg.Add(1) // after setup so a panic doesn't leak a count
	}
	go func() {
		defer func() {
			t2.Close()
			threads.remove(t2.Num)
			if e := recover(); e != nil {
				LogUncaught(t2, "Thread", e)
			}
			if wg != nil {
				wg.Done()
			}
		}()
		t2.CallEach(fn, ob)
	}()
}

var threadMethods = methods("thread")

var _ = staticMethod(thread_GC, "() :void")

func thread_GC() Value {
	runtime.GC()
	return nil
}

var _ = staticMethod(thread_Name, "(name=false) :string")

func thread_Name(th *Thread, args []Value) Value {
	if args[0] != False {
		threadName(th, args[0])
	}
	return StrVal(th.Name)
}

func threadName(th *Thread, name Value) {
	th.Name = str.BeforeFirst(th.Name, " ") + " " + ToStr(name)
}

var _ = staticMethod(thread_Count, "() :number")

func thread_Count() Value {
	return IntVal(threads.count())
}

var _ = AddInfo("builtin.nThread", threads.count)

var _ = staticMethod(thread_List, "() :object")

func thread_List() Value {
	ob := &SuObject{}
	threads.lock.Lock()
	defer threads.lock.Unlock()
	for _, t := range threads.list {
		ob.Add(StrVal(t.Name))
	}
	return ob
}

var _ = staticMethod(thread_Sleep, "(ms) :void")

func thread_Sleep(th *Thread, args []Value) Value {
	ms := ToInt(args[0])
	th.ClearUnused() // so a sleeping thread doesn't keep them in memory
	time.Sleep(time.Duration(ms) * time.Millisecond)
	return nil
}

var _ = staticMethod(thread_Profile, "(block) :object")

func thread_Profile(th *Thread, args []Value) Value {
	th.StartProfile()
	defer th.StopProfile()
	th.Call(args[0])
	total, self, calls := th.StopProfile()
	prof := &SuObject{}
	for f, c := range calls {
		ob := &SuObject{}
		ob.Set(StrVal("name"), StrVal(f.String()))
		ob.Set(StrVal("calls"), IntVal(c))
		ob.Set(StrVal("total"), IntVal(total[f]))
		ob.Set(StrVal("self"), IntVal(self[f]))
		prof.Add(ob)
	}
	return prof
}

var _ = staticMethod(thread_NewSuneidoGlobal, "() :void")

func thread_NewSuneidoGlobal(th *Thread, _ []Value) Value {
	th.Suneido.Store(new(SuneidoObject))
	return nil
}

var _ = staticMethod(thread_MainQ, "() :boolean")

func thread_MainQ(th *Thread, _ []Value) Value {
	return SuBool(th == MainThread || OnUIThread())
}

var _ = staticMethod(thread_Exit, "() :void")

func thread_Exit(th *Thread, _ []Value) Value {
	if th == MainThread || OnUIThread() {
		panic("suneido: cannot use Thread.Exit on main thread")
	}
	runtime.Goexit()
	return nil
}

var _ = staticMethod(thread_Members, "() :object")

func thread_Members() Value {
	return methodList(threadMethods)
}

func (tg *suThreadGlobal) Lookup(th *Thread, method string) Value {
	if f, ok := threadMethods[method]; ok {
		return f
	}
	return tg.SuBuiltin.Lookup(th, method) // for Params
}

func (*suThreadGlobal) String() string {
	return "Thread /* builtin class */"
}

// ThreadList is used by HttpStatus
func ThreadList() []string {
	threads.lock.Lock()
	defer threads.lock.Unlock()
	list := make([]string, 0, len(threads.list))
	for _, t := range threads.list {
		list = append(list, t.Name)
	}
	return list
}
