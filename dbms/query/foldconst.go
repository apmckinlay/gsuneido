// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package query

import (
	"slices"

	. "github.com/apmckinlay/gsuneido/compile/ast"
	tok "github.com/apmckinlay/gsuneido/compile/tokens"
	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/core/types"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/str"
)

// foldTerms evaluates the column-free parts of the terms of a where.
// Each term is handled separately, true terms are dropped,
// and it stops at the first false one, returning isFalse.
// It returns the original terms if there were no changes.
func foldTerms(th *Thread, terms []Expr, cols []string) (
	result []Expr, isFalse bool) {
	result = make([]Expr, 0, len(terms))
	changed := false
	for _, e := range terms {
		e2 := foldExpr(th, e, cols)
		if c, ok := e2.(*Constant); ok {
			if c.Val == True {
				changed = true
				continue
			}
			if c.Val == False {
				return nil, true
			}
			e2 = e // not boolean, leave it for execution to handle
		}
		if e2 != e {
			changed = true
		}
		result = append(result, e2)
	}
	if !changed {
		return terms, false
	}
	return result, false
}

// foldExpr is used by Where and Extend Transform.
// It evaluates the parts of an expression that do not depend on any columns
// and replaces them with constants. This includes user defined functions.
// cols are the columns available to the expression.
//
// Expressions with results that aren't safe to share between rows
// are left as is, see sharedConst.
// If evaluating an expression throws, then so does this,
// even if execution might not have reached the expression.
// It also panics if combining a result with the rest of the expression
// is invalid e.g. F() + k where F returns a string, the same as for literals.
//
// It works top down so column-free expressions are evaluated as a whole,
// with their normal short circuiting.
//
// It does not modify the expression.
// It returns the original expression if there were no changes.
// th is required if there is anything to evaluate.
func foldExpr(th *Thread, expr Expr, cols []string) Expr {
	if expr == nil {
		return expr
	}
	switch expr.(type) {
	case *Constant, *Ident:
		// a global name by itself is not folded, normally it's a function
		return expr
	}
	if !isDiv(expr) && columnFree(expr, cols) {
		if c := evalConst(th, expr); c != nil {
			return c
		}
	}

	fold := func(e Expr) Expr {
		return foldExpr(th, e, cols)
	}
	switch e := expr.(type) {
	case *Unary:
		e2 := fold(e.E)
		if e2 == e.E {
			return expr
		}
		return aFolder.Unary(e.Tok, e2)
	case *Binary:
		lhs := fold(e.Lhs)
		rhs := fold(e.Rhs)
		if lhs == e.Lhs && rhs == e.Rhs {
			return expr
		}
		return aFolder.Binary(lhs, e.Tok, rhs)
	case *Trinary:
		cond := fold(e.Cond)
		if c, ok := cond.(*Constant); ok && (c.Val == True || c.Val == False) {
			// only fold the branch that is used
			branch := e.F
			if c.Val == True {
				branch = e.T
			}
			if id, ok := branch.(*Ident); ok && columnFree(id, cols) {
				// don't turn it into a global name by itself
				branch = &Unary{Tok: tok.LParen, E: id}
			}
			return fold(branch)
		}
		t := fold(e.T)
		f := fold(e.F)
		if cond == e.Cond && t == e.T && f == e.F {
			return expr
		}
		return aFolder.Trinary(cond, t, f)
	case *Nary:
		var zero Value // the value that short circuits
		switch e.Tok {
		case tok.And:
			zero = False
		case tok.Or:
			zero = True
		}
		exprs := make([]Expr, len(e.Exprs))
		for i, e2 := range e.Exprs {
			exprs[i] = fold(e2)
			if c, ok := exprs[i].(*Constant); ok && zero != nil && c.Val == zero {
				return c
			}
		}
		if slices.Equal(exprs, e.Exprs) {
			return expr
		}
		return aFolder.Nary(e.Tok, exprs)
	case *In:
		e2 := fold(e.E)
		exprs := make([]Expr, len(e.Exprs))
		for i, x := range e.Exprs {
			exprs[i] = fold(x)
		}
		if e2 == e.E && slices.Equal(exprs, e.Exprs) {
			return expr
		}
		return aFolder.In(e2, exprs)
	case *InRange:
		// Org and End are already constant
		e2 := fold(e.E)
		if e2 == e.E {
			return expr
		}
		return &InRange{E: e2, OrgTok: e.OrgTok, Org: e.Org,
			EndTok: e.EndTok, End: e.End}
	case *Mem:
		return foldMem(e, fold)
	case *RangeTo:
		e2 := fold(e.E)
		from := fold(e.From)
		to := fold(e.To)
		if e2 == e.E && from == e.From && to == e.To {
			return expr
		}
		return &RangeTo{E: e2, From: from, To: to}
	case *RangeLen:
		e2 := fold(e.E)
		from := fold(e.From)
		n := fold(e.Len)
		if e2 == e.E && from == e.From && n == e.Len {
			return expr
		}
		return &RangeLen{E: e2, From: from, Len: n}
	case *Call:
		fn := e.Fn
		if m, ok := fn.(*Mem); ok {
			// a method call, it must not be evaluated as a member
			fn = foldMem(m, fold)
		}
		changed := fn != e.Fn
		args := slices.Clone(e.Args)
		for i := range args {
			args[i].E = fold(args[i].E)
			changed = changed || args[i].E != e.Args[i].E
		}
		if !changed {
			return expr
		}
		return aFolder.Call(fn, args, e.End)
	default:
		panic(assert.ShouldNotReachHere())
	}
}

func foldMem(m *Mem, fold func(Expr) Expr) Expr {
	e := fold(m.E)
	mem := fold(m.M)
	if e == m.E && mem == m.M {
		return m
	}
	return &Mem{E: e, M: mem, DotPos: m.DotPos}
}

// isDiv returns whether it's a divisor inside a multiply Nary,
// which cannot be evaluated by itself.
func isDiv(e Expr) bool {
	u, ok := e.(*Unary)
	return ok && u.Tok == tok.Div
}

// columnFree returns whether an expression can be evaluated without a row.
// It can't use Expr.Columns because that omits capitalized columns.
func columnFree(expr Expr, cols []string) bool {
	free := func(e Expr) bool {
		return e == nil || columnFree(e, cols)
	}
	allFree := func(exprs []Expr) bool {
		return !slices.ContainsFunc(exprs, func(e Expr) bool { return !free(e) })
	}
	switch e := expr.(type) {
	case *Constant:
		return true
	case *Ident:
		// this must match RowContext.GetVal
		return str.Capitalized(e.Name) && !slices.Contains(cols, e.Name)
	case *Unary:
		return free(e.E)
	case *Binary:
		return free(e.Lhs) && free(e.Rhs)
	case *Trinary:
		return free(e.Cond) && free(e.T) && free(e.F)
	case *Nary:
		return allFree(e.Exprs)
	case *In:
		return free(e.E) && allFree(e.Exprs)
	case *InRange:
		return free(e.E) && free(e.Org) && free(e.End)
	case *Mem:
		return free(e.E) && free(e.M)
	case *RangeTo:
		return free(e.E) && free(e.From) && free(e.To)
	case *RangeLen:
		return free(e.E) && free(e.From) && free(e.Len)
	case *Call:
		return free(e.Fn) &&
			!slices.ContainsFunc(e.Args, func(a Arg) bool { return !free(a.E) })
	}
	return false
}

// evalConst evaluates a column-free expression.
// It returns nil if the result isn't suitable for a constant.
// If the evaluation throws, that is not caught.
func evalConst(th *Thread, expr Expr) *Constant {
	assert.Msg("query folding requires thread").That(th != nil)
	val := expr.Eval(globalContext{th})
	if val == nil {
		return nil
	}
	return sharedConst(val)
}

// sharedConst returns a constant for a value, or nil if it isn't suitable.
//
// The value is shared by all the rows so it must not be modifiable.
// Instances are mutable and can't be made read-only, so they are not suitable.
// Functions and classes are immutable, but they are not suitable either
// because query constants get packed (by CanEvalRaw and NewExtend).
func sharedConst(val Value) *Constant {
	switch val.Type() {
	case types.Boolean, types.Number, types.String, types.Date, types.Except:
		return &Constant{Val: val} // immutable
	case types.Object, types.Record:
		if ob := readOnlyCopy(val); ob != nil {
			return &Constant{Val: ob}
		}
	}
	return nil
}

// readOnlyCopy returns a read-only deep copy of an object or record,
// or nil if it can't be copied e.g. it contains an instance or a function.
//
// It copies because SetReadOnly is recursive
// and the function that returned the value may still be using it.
//
// It uses Pack to copy, so object default values are lost,
// the same as when they are stored.
func readOnlyCopy(val Value) (result Value) {
	defer func() {
		if e := recover(); e != nil {
			result = nil // could not be packed
		}
	}()
	ob, _ := Unpack(Pack(val.(Packable))).ToContainer()
	ob.SetReadOnly()
	return ob
}

// globalContext is an ast.Context for expressions with no columns
type globalContext struct {
	th *Thread
}

func (c globalContext) GetVal(id string) Value {
	return Global.GetName(c.th, id)
}

func (globalContext) GetRaw(string) string {
	panic(assert.ShouldNotReachHere())
}

func (c globalContext) Thread() *Thread {
	return c.th
}
