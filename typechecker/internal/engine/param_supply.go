// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package engine

import (
	"strings"

	"github.com/apmckinlay/gsuneido/compile/ast"
)

// ParamSupplyPass types the params of private methods from the arguments the
// class's own call sites pass - the supply direction, where RequirementPass
// is the demand direction.
//
// ```suneido
//
//	class {
//	    Run() { .send("abc", 5) }
//	    send(to, n) { ... }
//	         ^^  ^ string, number
//	}
//
// ```
//
// soundness: the compiler privatizes `.name` to Class_name, so every call
// site of a lowercase method is in this class body. A method read as a
// value is dropped, and a class that subscripts `this` with a computed
// name is dropped whole. A Class_name reference in another record is not seen.
//
// each run recomputes from scratch: the surrounding fixpoint may replace a
// supplied type but never ratchets one
func ParamSupplyPass(cls *ClassObject, env TypeEnv, pctx *PassCtx) bool {
	if cls.IsFunction {
		return false
	}
	targets := supplyTargets(cls)
	if len(targets) == 0 {
		return false
	}
	for name, fn := range cls.SortedMethods {
		w := supplyWalker{env: env, cls: cls, targets: targets, caller: name,
			blockParams: map[string]int{}}
		for _, stmt := range fn.Body {
			w.walk(stmt)
		}
	}
	for name, fn := range cls.SortedMethods {
		tgt := targets[name]
		if tgt == nil {
			continue
		}
		for i := range fn.Params {
			t := tgt.joined[i]
			if t == nil {
				continue // not eligible, or no call site says anything
			}
			p := &fn.Params[i]
			if t == TUnknown {
				if p.DefVal == nil {
					delete(env.Params, p)
					env.UnmarkSupplied(p)
					continue
				}
				// callers pass something we cannot type, so the default is
				// one possibility, not the answer
				t = markDirty(DynTypeOfSuValue(p.DefVal))
			}
			env.SetParam(p, t)
			env.MarkSupplied(p, tgt.fromUnion[i])
		}
	}
	return false
}

type supplyTarget struct {
	fn        *ast.Function
	eligible  []bool    // by param index: may be supplied
	joined    []DynType // by param index: join of the contributions so far
	fromUnion []bool    // by param index: one argument was itself a union
	assigned  map[string]bool
}

func (tgt *supplyTarget) add(k int, t DynType) {
	if !tgt.eligible[k] {
		return
	}
	// callers disagreeing is evidence; one caller holding a union is not -
	// it is as loose as that caller's narrowing, and the finding on it is
	// already reported there
	if u, ok := t.(Union); ok && !u.IsDirty && len(u.Types) > 1 {
		tgt.fromUnion[k] = true
	}
	if tgt.joined[k] == nil {
		tgt.joined[k] = t
	} else {
		tgt.joined[k] = U(tgt.joined[k], t)
	}
}

func (tgt *supplyTarget) reassigns(name string) bool {
	if tgt.assigned == nil {
		tgt.assigned = assignedNames(tgt.fn)
	}
	return tgt.assigned[name]
}

// private methods with at least one plain, unannotated param, minus the ones
// whose call sites cannot all be seen
func supplyTargets(cls *ClassObject) map[string]*supplyTarget {
	targets := map[string]*supplyTarget{}
	for name, fn := range cls.Methods {
		if fn == nil || isPublicMember(name) {
			continue
		}
		slots := make([]bool, len(fn.Params))
		hasSlot := false
		for i := range fn.Params {
			p := &fn.Params[i]
			raw := p.Name.Name
			// .member, @args and _dynamic params get their value elsewhere
			if raw == "" || raw[0] == '.' || raw[0] == '@' || raw[0] == '_' ||
				p.Annotations != "" {
				continue
			}
			slots[i] = true
			hasSlot = true
		}
		if hasSlot {
			targets[name] = &supplyTarget{fn: fn, eligible: slots,
				joined:    make([]DynType, len(fn.Params)),
				fromUnion: make([]bool, len(fn.Params))}
		}
	}
	if len(targets) == 0 {
		return nil
	}
	scan := escapeScan{cls: cls, targets: targets}
	for _, fn := range cls.Methods {
		for _, stmt := range fn.Body {
			scan.walk(stmt)
		}
	}
	if scan.open {
		return nil
	}
	return targets
}

// privateName maps a member name to the private method it names, accepting
// the explicit Class_name spelling too
func privateName(cls *ClassObject, name string) string {
	if rest, ok := strings.CutPrefix(name, cls.Name+"_"); ok {
		return rest
	}
	return name
}

type escapeScan struct {
	cls     *ClassObject
	targets map[string]*supplyTarget
	open    bool // this[expr]: any method may be reached by a computed name
}

func (s *escapeScan) walk(n ast.Node) {
	if n == nil {
		return
	}
	switch x := n.(type) {
	case *ast.ExprPos:
		if x.Expr != nil {
			s.walk(x.Expr)
		}
		return
	case *ast.Call:
		if mem, ok := x.Fn.(*ast.Mem); ok {
			s.mem(mem, true)
		} else {
			s.walk(x.Fn)
		}
		for i := range x.Args {
			s.walk(x.Args[i].E)
		}
		return
	case *ast.Binary:
		// storing into a member cannot invoke a method
		if mem, ok := x.Lhs.(*ast.Mem); ok && x.Tok.IsAssign() {
			s.walk(mem.E)
			s.walk(mem.M)
			s.walk(x.Rhs)
			return
		}
	case *ast.Mem:
		s.mem(x, false)
		return
	}
	n.Children(func(c ast.Node) ast.Node {
		s.walk(c)
		return c
	})
}

func (s *escapeScan) mem(x *ast.Mem, callee bool) {
	name, constant := memberName(x.M)
	id, _ := x.E.(*ast.Ident)
	onThis := id != nil && id.Name == "this"
	switch {
	case !constant:
		if onThis {
			s.open = true
		}
		s.walk(x.M)
	case onThis && !callee:
		// the method leaves as a value: its callers are out of sight
		delete(s.targets, privateName(s.cls, name))
	case !onThis:
		// Class_name on another receiver reaches the method without `this`
		if rest, ok := strings.CutPrefix(name, s.cls.Name+"_"); ok {
			delete(s.targets, rest)
		}
	}
	s.walk(x.E)
}

// taintSuppliedParams carries guess provenance across the call: a param
// supplied from a guessed argument is itself a guess, so checks on it warn
// instead of erroring. A param resting on a caller's union (SuppliedByUnion)
// is capped the same way. Runs with GuessTaintPass, once locals are tainted.
func taintSuppliedParams(cls *ClassObject, env TypeEnv) bool {
	if cls.IsFunction {
		return false
	}
	targets := supplyTargets(cls)
	if len(targets) == 0 {
		return false
	}
	changed := false
	for name, fn := range cls.SortedMethods {
		w := supplyWalker{env: env, cls: cls, targets: targets, caller: name,
			blockParams: map[string]int{}, taintMode: true}
		for _, stmt := range fn.Body {
			w.walk(stmt)
		}
		changed = changed || w.tainted
	}
	for name, fn := range cls.SortedMethods {
		for i := range fn.Params {
			p := &fn.Params[i]
			if env.SuppliedByUnion[p] && !env.GuessedVar(name, p.Name.ParamName()) {
				env.SetGuessedVar(name, p.Name.ParamName())
				changed = true
			}
		}
	}
	return changed
}

type supplyWalker struct {
	env         TypeEnv
	cls         *ClassObject
	targets     map[string]*supplyTarget
	caller      string
	blockParams map[string]int // params of the enclosing blocks
	taintMode   bool           // propagate guessedness instead of types
	tainted     bool
}

func (w *supplyWalker) walk(n ast.Node) {
	if n == nil {
		return
	}
	switch x := n.(type) {
	case *ast.ExprPos:
		if x.Expr != nil {
			w.walk(x.Expr)
		}
		return
	case *ast.Block:
		for i := range x.Params {
			w.blockParams[x.Params[i].Name.ParamName()]++
		}
		defer func() {
			for i := range x.Params {
				w.blockParams[x.Params[i].Name.ParamName()]--
			}
		}()
	case *ast.Call:
		w.callSite(x)
	}
	n.Children(func(c ast.Node) ast.Node {
		w.walk(c)
		return c
	})
}

func (w *supplyWalker) callSite(call *ast.Call) {
	mem, ok := call.Fn.(*ast.Mem)
	if !ok {
		return
	}
	if id, ok := mem.E.(*ast.Ident); !ok || id.Name != "this" {
		return
	}
	name, ok := memberName(mem.M)
	if !ok {
		return
	}
	callee := privateName(w.cls, name)
	tgt := w.targets[callee]
	if tgt == nil {
		return
	}
	params := tgt.fn.Params
	bound := make([]bool, len(params))
	pos := 0
	for i := range call.Args {
		arg := &call.Args[i]
		if isAtArg(arg) {
			// @args: positional reasoning dies, anything may arrive
			for k := range params {
				tgt.add(k, TUnknown)
			}
			return
		}
		if w.taintMode {
			w.taintArg(arg, tgt, pos, callee)
			if arg.Name == nil {
				pos++
			}
			continue
		}
		k := -1
		if arg.Name != nil {
			// a named argument matching no param is discarded at runtime
			if an, ok := argName(arg); ok {
				k = paramIndex(params, an)
			}
		} else {
			if pos < len(params) {
				k = pos
			}
			pos++
		}
		if k < 0 {
			continue
		}
		bound[k] = true
		if t, ok := w.argType(arg.E, tgt, k, callee); ok {
			tgt.add(k, t)
		}
	}
	for k := range params {
		if !bound[k] && params[k].DefVal != nil {
			tgt.add(k, DynTypeOfSuValue(params[k].DefVal))
		}
	}
}

func (w *supplyWalker) taintArg(arg *ast.Arg, tgt *supplyTarget, pos int, callee string) {
	k := pos
	if arg.Name != nil {
		an, ok := argName(arg)
		if !ok {
			return
		}
		k = paramIndex(tgt.fn.Params, an)
	}
	if k < 0 || k >= len(tgt.fn.Params) || !tgt.eligible[k] ||
		!exprGuessed(arg.E, w.caller, w.env) {
		return
	}
	name := tgt.fn.Params[k].Name.ParamName()
	if !w.env.GuessedVar(callee, name) {
		w.env.SetGuessedVar(callee, name)
		w.tainted = true
	}
}

func paramIndex(params []ast.Param, name string) int {
	for i := range params {
		if params[i].Name.ParamName() == name {
			return i
		}
	}
	return -1
}

// ok is false when the argument says nothing new about the param
func (w *supplyWalker) argType(e ast.Expr, tgt *supplyTarget, k int, callee string) (DynType, bool) {
	if id := bareIdent(e); id != nil {
		if w.blockParams[id.Name] > 0 {
			// name resolution walks a block body in the enclosing scope, so a
			// block param carries the type of an outer variable of that name
			return TUnknown, true
		}
		if w.caller == callee && id.Name == tgt.fn.Params[k].Name.ParamName() &&
			!tgt.reassigns(id.Name) {
			// recursion handing the param straight back: whatever it holds
			// already came from another call site
			return nil, false
		}
	}
	t := w.env.GetType(e)
	if ep, ok := e.(*ast.ExprPos); ok && t == TUnknown && ep.Expr != nil {
		t = w.env.GetType(ep.Expr)
	}
	if id := bareIdent(e); id != nil && w.defaultOnly(id.Name) {
		t = markDirty(t)
	}
	return t, true
}

// defaultOnly reports a param of the calling method whose type is just its
// default value: open to any caller, so not proof of what flows on
func (w *supplyWalker) defaultOnly(name string) bool {
	fn := w.cls.Methods[w.caller]
	if fn == nil {
		return false
	}
	k := paramIndex(fn.Params, name)
	if k < 0 {
		return false
	}
	p := &fn.Params[k]
	return p.DefVal != nil && p.Annotations == "" && !w.env.SuppliedParams[p]
}
