// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package core

import (
	"fmt"
	"io"
	"log"
	"math"
	"math/rand/v2"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/apmckinlay/gsuneido/core/trace"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/atomics"
	"github.com/apmckinlay/gsuneido/util/cache"
	"github.com/apmckinlay/gsuneido/util/regex"
	"github.com/apmckinlay/gsuneido/util/str"
	"github.com/apmckinlay/gsuneido/util/tr"
)

// MainThread is injected by gsuneido.go
var MainThread *Thread

// See interp.go and args.go for other Thread methods

// maxStack is the size of the value stack, fixed size for performance
const maxStack = 1024

// maxFrames is the size of the frame stack, fixed size for performance
const maxFrames = 256

type Thread struct {
	thread0
	thread1
	thread2
}

// thread0 is the large part of Thread.
// Reset only clears it if it was used.
type thread0 struct {
	// stack is the Value stack for arguments and expressions.
	// The end of the slice is the top of the stack.
	stack [maxStack]Value

	// frames are the Frame's making up the call stack.
	frames [maxFrames]Frame
}

// thread1 is the reset-able part of Thread
type thread1 struct {

	// blockReturnFrame is the parent frame of the block that is returning
	blockReturnFrame *Frame

	// RxCache is per thread so no locking is required
	rxCache *cache.Cache[string, regex.Pattern]
	// TrCache is per thread so no locking is required
	trCache *cache.Cache[string, tr.Set]

	profile profile

	// rules is a stack of the currently running rules, used by SuRecord
	rules activeRules

	// Quote is used by Display to request specific quotes
	Quote int

	// sp is the stack pointer, top is stack[sp-1]
	sp int

	// spMax is the "high water" mark for sp, as of the start of functions.
	// i.e. it does not include expression temporaries
	spMax int

	// stackDirty is set by Push and used by Reset.
	// All stack growth must go through Push for this to be accurate.
	stackDirty bool

	// fp is the frame pointer, top is frames[fp-1]
	fp int

	// fpMax is the "high water" mark for fp
	fpMax int

	// InHandler is used to detect nested handler calls
	InHandler bool

	// ReturnThrow is set by op.ReturnThrow and used by op.Call*Discard
	// and by some built-in functions.
	ReturnThrow bool

	// Sviews are the session view definitions for this thread
	sv *Sviews

	Rand *rand.Rand

	// ReturnMulti is used to return multiple values
	ReturnMulti []Value

	// newPerms is used to construct permissions during Auth.
	newPerms *Perms

	// permissions for this thread
	perms *Perms

	// callerPerms is the permissions of the code that called ServerEval
	// or invoked a trigger, while perms is raised to AllPerms, see RaisePerms and GrantedPerms
	callerPerms *Perms
}

// thread2 is the non-reset-able part of Thread
type thread2 struct {
	// Session is the name of the database session for clients and standalone.
	// Server tracks client session names separately.
	// Needs atomic because we access MainThread from other threads.
	session atomics.String

	// Suneido is a per-thread SuneidoObject that overrides the global one.
	// Needs atomic because sequence.go wrapIter may access from other threads.
	Suneido atomic.Pointer[SuneidoObject]

	// dbms is the database (client or local) for this Thread
	dbms IDbms

	// sandbox is the root directory if the thread is sandboxed, otherwise "".
	// Other than for server workers (see SetSandbox)
	// it can only be set when the thread is created, see ThreadContext,
	// so code running on the thread can't get out of the sandbox.
	sandbox string

	// Num is a unique number assigned to the thread
	Num int32

	// Name is the name of the thread (default is Thread-#)
	Name string
}

var threadNum atomic.Int32

// NewThread creates a new thread with the given dbms and perms
func NewThread(dbms IDbms, perms *Perms) *Thread {
	th := setup(&Thread{})
	th.dbms = dbms
	th.perms = perms
	return th
}

// NewChild creates a new child thread
// with the parent's suneido, sviews, perms, dbms, and sandbox
func (th *Thread) NewChild() *Thread {
	return th.Context().NewThread()
}

// ThreadContext is the session-scoped state carried over to a new thread.
// Capture it on the originating thread before starting another goroutine.
type ThreadContext struct {
	Suneido *SuneidoObject
	Perms   *Perms
	// CallerPerms is only used while Perms is raised, see GrantedPerms
	CallerPerms *Perms
	Dbms        IDbms
	Sviews      *Sviews
	// Sandbox is the root directory for sandboxed threads, otherwise ""
	Sandbox string
}

// Context returns the thread's session context.
// It has no side effects so it can be called more than once.
func (th *Thread) Context() ThreadContext {
	return ThreadContext{
		Suneido:     th.Suneido.Load(),
		Perms:       th.perms,
		CallerPerms: th.callerPerms,
		Dbms:        th.dbms,
		Sviews:      th.sv,
		Sandbox:     th.sandbox,
	}
}

// NewThread creates a new thread carrying this context.
// The dbms is cloned so each thread has its own.
func (ctx ThreadContext) NewThread() *Thread {
	th := setup(&Thread{})
	ctx.SetConcurrent()
	if ctx.Suneido != nil {
		th.Suneido.Store(ctx.Suneido)
	}
	th.perms = ctx.Perms
	th.callerPerms = ctx.CallerPerms
	th.sv = ctx.Sviews
	th.sandbox = ctx.Sandbox
	if ctx.Dbms != nil {
		th.dbms = ctx.Dbms.New()
	}
	return th
}

// SetConcurrent marks the context's Suneido as concurrent.
// It must be called on the originating thread before sharing.
func (ctx ThreadContext) SetConcurrent() {
	if ctx.Suneido != nil {
		ctx.Suneido.SetConcurrent()
	}
}

// Sandbox returns the root directory if the thread is sandboxed, otherwise ""
func (th *Thread) Sandbox() string {
	return th.sandbox
}

// NoFiles is the sandbox on a server for sandboxed client threads.
// It allows no file access at all, see builtin/sandbox.go
const NoFiles = "no files"

// SetSandbox is for dbms server workers, which are reused
func (th *Thread) SetSandbox(root string) {
	th.sandbox = root
}

func setup(th *Thread) *Thread {
	th.Num = threadNum.Add(1)
	th.Name = "Thread-" + strconv.Itoa(int(th.Num))
	mts := ""
	if MainThread != nil {
		mts = MainThread.session.Load()
	}
	th.session.Store(str.Opt(mts, ":") + th.Name)
	return th
}

// Invalidate is used by workers to help detect use of thread after request
func (th *Thread) Invalidate() {
	th.sp = math.MaxInt
	th.fp = math.MaxInt
}

// Validate undoes Invalidate. The thread must have been Reset.
func (th *Thread) Validate() {
	th.sp = 0
	th.fp = 0
}

// Reset clears the thread except for Num, Name, session, and dbms.
// It is used by the repl and by dbms server workers.
func (th *Thread) Reset() {
	assert.That(len(th.rules.list) == 0)
	// Avoid unnecessary clearing because the stack and frames are large.
	// The stack is all or nothing because spMax is not exact,
	// it does not include expression temporaries.
	if th.stackDirty {
		clear(th.stack[:])
	}
	clear(th.frames[:th.fpMax])
	th.thread1 = thread1{} // zero it (including stackDirty, spMax, and fpMax)
	th.Name = str.BeforeFirst(th.Name, " ")
	th.Suneido.Store(nil)
	th.ClearReturnMulti()
}

// ClearUnused releases references above the top of the stack and frames.
// It is for when a thread is about to block, possibly for a long time,
// e.g. a SocketServer connection waiting for the next request.
func (th *Thread) ClearUnused() {
	clear(th.stack[th.sp:])
	th.spMax = th.sp
	if th.fp < th.fpMax {
		clear(th.frames[th.fp:th.fpMax])
		th.fpMax = th.fp
	}
}

// ClearReturnMulti clears and resets ReturnMulti to release references.
func (th *Thread) ClearReturnMulti() {
	clear(th.ReturnMulti)
	th.ReturnMulti = th.ReturnMulti[:0]
}

func (th *Thread) Session() string {
	return th.session.Load()
}

func (th *Thread) SetSession(s string) {
	th.session.Store(s)
}

func (th *Thread) SetSviews(sv *Sviews) {
	th.sv = sv
}

func (th *Thread) SetPerms(p *Perms) *Perms {
	prev := th.perms
	th.perms = p
	return prev
}

func (th *Thread) Perms() *Perms {
	return th.perms
}

// RaisePerms gives the thread AllPerms and returns a function to undo it.
// It is used by ServerEval and triggers (rather than SetPerms)
// so that GrantedPerms still returns the original permissions.
func (th *Thread) RaisePerms() (restore func()) {
	perms, callerPerms := th.perms, th.callerPerms
	th.callerPerms = th.GrantedPerms() // handles nested ServerEval
	th.perms = AllPerms
	return func() {
		th.perms, th.callerPerms = perms, callerPerms
	}
}

// GrantedPerms returns the permissions the session was granted by Auth.
// This is the same as Perms except inside ServerEval and triggers,
// where Perms is AllPerms.
// It must be used when permissions are saved to give to another session.
func (th *Thread) GrantedPerms() *Perms {
	if th.perms == AllPerms && th.callerPerms != nil {
		return th.callerPerms
	}
	return th.perms
}

func (th *Thread) SetNewPerms(p *Perms) *Perms {
	prev := th.newPerms
	th.newPerms = p
	return prev
}

// NewPerms is only valid during Auth while building permissions.
func (th *Thread) NewPerms() *Perms {
	return th.newPerms
}

// Push pushes a value onto the value stack.
// Go panic on overflow
func (th *Thread) Push(x Value) {
	th.stack[th.sp] = x
	th.sp++
	th.stackDirty = true
}

// Pop pops a value off the value stack
func (th *Thread) Pop() Value {
	th.sp--
	return th.stack[th.sp]
}

// Top returns the top of the value stack (without modifying the stack)
func (th *Thread) Top() Value {
	return th.stack[th.sp-1]
}

// Swap exchanges the top two values on the stack
func (th *Thread) Swap() {
	th.stack[th.sp-1], th.stack[th.sp-2] = th.stack[th.sp-2], th.stack[th.sp-1]
}

// Get/Check/RestoreState are used by callbacks_windows.go and defer_wingui.go

type ThreadState struct {
	fp          int
	sp          int
	returnThrow bool
}

func (th *Thread) GetState() ThreadState {
	return ThreadState{fp: th.fp, sp: th.sp, returnThrow: th.ReturnThrow}
}

func (th *Thread) RestoreState(st ThreadState) {
	th.fp = st.fp
	th.sp = st.sp
	th.ReturnThrow = st.returnThrow
}

// Callstack captures the call stack
func (th *Thread) Callstack() *SuObject {
	// NOTE: it might be more efficient
	// to capture the call stack in an internal format
	// and only build the SuObject if required
	cs := &SuObject{}
	for i := th.fp - 1; i >= 0; i-- {
		fr := th.frames[i]
		call := &SuObject{}
		call.Set(StrVal("fn"), fr.fn)
		call.Set(StrVal("srcpos"), IntVal(fr.fn.CodeToSrcPos(fr.ip-1)))
		call.Set(StrVal("locals"), th.locals(i))
		cs.Add(call)
		if cs.Size() > 50 {
			break
		}
	}
	return cs
}

func (th *Thread) Locals(i int) *SuObject {
	return th.locals(th.fp - 1 - i)
}

func (th *Thread) locals(i int) *SuObject {
	fr := th.frames[i]
	locals := &SuObject{}
	if fr.this != nil {
		locals.Set(StrVal("this"), fr.this)
	}
	if fr.fn != nil {
		for i, v := range fr.locals {
			if v == nil {
				continue
			}
			if se, ok := v.(*SuExcept); ok {
				v = se.SuStr
			}
			locals.Set(StrVal(fr.fn.VarName(i)), v)
		}
		if fr.shared != nil {
			nsharedNames := len(fr.fn.Names) - int(fr.fn.Nstack)
			for j, v := range fr.shared.values {
				if j >= nsharedNames {
					continue
				}
				if v == nil {
					continue
				}
				name := fr.fn.VarName(SharedSlotStart + j)
				if name == "" {
					continue
				}
				if se, ok := v.(*SuExcept); ok {
					// only capture exception string to avoid chaining
					// the string is probably all we'd look at anyway
					// type assertion to concrete type should be fast
					v = se.SuStr
				}
				locals.Set(StrVal(name), v)
			}
		}
	}
	return locals
}

// PrintStack outputs the thread's call stack to stderr
func (th *Thread) PrintStack() {
	th.printStack(os.Stderr, 20)
}

// TraceStack outputs the thread's call stack to trace
func (th *Thread) TraceStack() {
	th.printStack(trace.Writer, 6)
}

func (th *Thread) StackString(levels int) string {
	var sb strings.Builder
	th.printStack(&sb, levels)
	return sb.String()
}

func (th *Thread) printStack(w io.Writer, levels int) {
	limit := max(th.fp-levels, 0)
	for i := th.fp - 1; i >= limit; i-- {
		frame := th.frames[i]
		fmt.Fprintln(w, frame.fn)
	}
}

func PrintStack(cs *SuObject) {
	if cs == nil {
		return
	}
	for i := range cs.ListSize() {
		frame := cs.ListGet(i)
		fn := frame.Get(nil, StrVal("fn"))
		fmt.Fprintln(os.Stderr, fn)
	}
}

func (th *Thread) TraceCaller() {
	if i := th.fp - 1; i >= 0 {
		trace.Println(th.frames[i].fn)
	}
}

// SetDbms is used to set up the main thread initially.
// It returns the previous value (if any) to allow save & restore.
func (th *Thread) SetDbms(dbms IDbms) IDbms {
	prev := th.dbms
	th.dbms = dbms
	return prev
}

func (th *Thread) Dbms() IDbms {
	if th.dbms == nil {
		panic("thread does not have dbms")
	}
	return th.dbms
}

// Close closes the thread's dbms connection
func (th *Thread) Close() {
	if th.dbms != nil {
		th.dbms.CloseConn()
		th.dbms = nil
	}
}

func (th *Thread) SessionId(id string) string {
	if id != "" && th == MainThread {
		log.SetPrefix(id + " ")
	}
	return th.Dbms().SessionId(th, id)
}

func (th *Thread) Regex(x Value) regex.Pattern {
	if sr, ok := x.(SuRegex); ok {
		return sr.Pat
	}
	if th.rxCache == nil {
		th.rxCache = cache.New(regex.Compile)
	}
	return th.rxCache.Get(ToStr(x))
}

func (th *Thread) TrSet(x Value) tr.Set {
	if th.trCache == nil {
		th.trCache = cache.New(tr.New)
	}
	return th.trCache.Get(ToStr(x))
}

func (th *Thread) Sviews() *Sviews {
	if th == nil {
		return nil
	}
	return th.sv
}

// ClassName returns the ClassName of the current function
func (th *Thread) ClassName() string {
	return th.frames[th.fp-1].fn.ClassName
}

//-------------------------------------------------------------------

var tsCount int
var tsLimit int
var tsLast SuDate
var tsLock sync.Mutex

// Timestamp is a Thread method for convenience, so it has access to the dbms.
// It is not "per thread".
// This is the "client" version of Timestamp.
// See also db19/timestamp.go
func (th *Thread) Timestamp() PackableValue {
	tsLock.Lock()
	defer tsLock.Unlock()
	if tsCount++; tsCount < tsLimit {
		// fast path
		if tsLimit == TsInitialBatch {
			tsLast = tsLast.AddMs(1)
			return tsLast
		}
		return SuTimestamp{SuDate: tsLast, extra: uint8(tsCount)}
	}
	// fetch a new timestamp, slow path
	if tsLimit == 0 {
		go tsExpire()
	}
	tsLast = th.Dbms().Timestamp()
	tsCount = 0
	if tsLast.Millisecond() < TsThreshold {
		tsLimit = TsInitialBatch
	} else {
		tsLimit = 256
	}
	return tsLast
}

func tsExpire() {
	for {
		time.Sleep(1 * time.Second)
		// clear tsLast to force fetching a new timestamp
		tsLock.Lock()
		tsCount = tsLimit + 1
		tsLock.Unlock()
	}
}
