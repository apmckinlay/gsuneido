// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package compile

// See also Disasm

import (
	"fmt"
	"math"

	"github.com/apmckinlay/gsuneido/compile/ast"
	tok "github.com/apmckinlay/gsuneido/compile/tokens"
	. "github.com/apmckinlay/gsuneido/core"
	op "github.com/apmckinlay/gsuneido/core/opcodes"
	"github.com/apmckinlay/gsuneido/options"
	"github.com/apmckinlay/gsuneido/util/assert"
	"github.com/apmckinlay/gsuneido/util/hacks"
	"github.com/apmckinlay/gsuneido/util/regex"
	"github.com/apmckinlay/gsuneido/util/slc"
	"github.com/apmckinlay/gsuneido/util/str"
)

// cgen is the context/results for compiling a function or block
type cgen struct {
	prevDef Value
	fn      *ast.Function // current function being compiled
	// srcPos contains pairs of source and code position deltas
	srcPos   []byte
	argspecs []ArgSpec
	code     []byte
	ParamSpec
	base Gnum
	// srcBase is the starting point for the srcPos source deltas
	srcBase        int
	srcPrev        int
	codePrev       int
	isNew          bool
	isBlock        bool
	firstStatement bool
	cover          bool
	coverEmit      bool
	prevOp         op.Opcode
}

type opcodeCombo struct {
	firstArgs int // Number of argument bytes for the first opcode
	first     op.Opcode
	second    op.Opcode
	combined  op.Opcode
}

var opcodeCombinations = []opcodeCombo{
	// in order of frequency, highest first
	{1, op.Load, op.Value, op.LoadValue},
	{1, op.Value, op.CallMethNoNil, op.ValueCallMethNoNil},
	{1, op.Value, op.Get, op.ValueGet},
	{1, op.Load, op.Load, op.LoadLoad},
	{0, op.This, op.Value, op.ThisValue},
	{1, op.Store, op.Pop, op.StorePop},
	{0, op.This, op.Load, op.ThisLoad},
	{0, op.Get, op.Value, op.GetValue},
	{0, op.Pop, op.Load, op.PopLoad},
	{2, op.Global, op.CallFuncNoNil, op.GlobalCallFuncNoNil},
}

type calltype int

const (
	callDiscard calltype = iota
	callNoNil
	callNilOk
)

// codegen compiles an Ast to an SuFunc
func codegen(lib, name string, fn *ast.Function, prevDef Value) Value {
	if len(fn.Final) > 0 {
		ast.PropFold(fn)
	}
	if !fn.HasBlocks {
		// Initialize Vars for functions without blocks
		fn.Vars = make(map[string]int16)
		ast.AddParams(fn.Params, fn.Vars)
	} else if fn.Vars == nil {
		ast.Blocks(fn)
	}
	f := codegen2(lib, name, fn, false, prevDef)
	return f
}

func codegen2(lib, name string, fn *ast.Function, isBlock bool,
	prevDef Value) *SuFunc {
	cover := options.Coverage.Load()
	cg := cgen{fn: fn, base: fn.Base, isNew: fn.IsNewMethod, isBlock: isBlock,
		cover: cover, prevDef: prevDef, Lib: lib, Name: name}
	return cg.codegen(fn)
}

func (cg *cgen) codegen(fn *ast.Function) *SuFunc {
	defer func() {
		if e := recover(); e != nil {
			panic(fmt.Sprintf("compile error @%d %s", cg.srcPrev, e))
		}
	}()
	cg.function(fn)
	cg.buildNames(fn)
	cg.finishParamSpec()
	cg.argspecs = slc.Shrink(cg.argspecs)
	for i := range cg.argspecs {
		cg.argspecs[i].Names = cg.Values
	}

	return &SuFunc{
		Code:      hacks.BStoS(cg.code),
		ParamSpec: cg.ParamSpec,
		ArgSpecs:  cg.argspecs,
		SrcPos:    hacks.BStoS(cg.srcPos),
		SrcBase:   cg.srcBase,
	}
}

// buildNames constructs the Names slice from Function.Vars.
// Parameters come first, then other local variables (< SharedSlotStart)
// followed by shared variables (>= SharedSlotStart)
func (cg *cgen) buildNames(fn *ast.Function) {
	// Find max indices for locals and shareds.
	var maxLocal, maxShared int16 = -1, -1
	for _, idx := range fn.Vars {
		if idx >= SharedSlotStart {
			if idx > maxShared {
				maxShared = idx
			}
		} else if idx > maxLocal {
			maxLocal = idx
		}
	}

	// Ensure local slots include all parameters, even if some were promoted to shared.
	nparams := len(fn.Params)
	localCount := max(int(maxLocal)+1, nparams)

	sharedCount := 0
	if maxShared >= SharedSlotStart {
		sharedCount = int(maxShared-SharedSlotStart) + 1
	}
	if int(fn.SharedCount) > sharedCount {
		sharedCount = int(fn.SharedCount)
	}

	names := make([]string, localCount+sharedCount)

	// Parameter names always occupy their local parameter slots.
	for i, p := range fn.Params {
		names[i], _ = param(p.Name.Name)
	}

	// Fill non-parameter locals and shared slots from Vars.
	for name, idx := range fn.Vars {
		if idx >= SharedSlotStart {
			names[localCount+int(idx-SharedSlotStart)] = name
		} else if names[idx] == "" {
			names[idx] = name
		}
	}

	cg.Names = names
	cg.Nstack = uint8(localCount)
}

func codegenClosureBlock(ast *ast.Function, outercg *cgen) (*SuFunc, []string) {
	cg := cgen{
		fn:      ast,
		base:    outercg.base,
		isBlock: true,
		cover:   outercg.cover,

		Lib:  outercg.Lib,
		Name: outercg.Name}

	f := cg.codegen(ast)

	return f, cg.Names
}

func (cg *cgen) finishParamSpec() {
	if !allZero(cg.Flags) {
		return
	}
	cg.Flags = zeroFlags[:len(cg.Flags)]
	if cg.Nparams <= 4 {
		cg.Signature = ^(1 + cg.Nparams)
	}
}

func allZero(flags []Flag) bool {
	for _, f := range flags {
		if f != 0 {
			return false
		}
	}
	return true
}

// zeroFlags is shared/reused for all zero flags
var zeroFlags [MaxArgs]Flag

// binary and nary ast node token to operation
var tok2op = [tok.Ntokens]op.Opcode{
	tok.Add:      op.Add,
	tok.Sub:      op.Sub,
	tok.Cat:      op.Cat,
	tok.Mul:      op.Mul,
	tok.Div:      op.Div,
	tok.Mod:      op.Mod,
	tok.LShift:   op.LeftShift,
	tok.RShift:   op.RightShift,
	tok.BitOr:    op.BitOr,
	tok.BitAnd:   op.BitAnd,
	tok.BitXor:   op.BitXor,
	tok.AddEq:    op.Add,
	tok.SubEq:    op.Sub,
	tok.CatEq:    op.Cat,
	tok.MulEq:    op.Mul,
	tok.DivEq:    op.Div,
	tok.ModEq:    op.Mod,
	tok.LShiftEq: op.LeftShift,
	tok.RShiftEq: op.RightShift,
	tok.BitOrEq:  op.BitOr,
	tok.BitAndEq: op.BitAnd,
	tok.BitXorEq: op.BitXor,
	tok.Is:       op.Is,
	tok.Isnt:     op.Isnt,
	tok.Match:    op.Match,
	tok.MatchNot: op.MatchNot,
	tok.Lt:       op.Lt,
	tok.Lte:      op.Lte,
	tok.Gt:       op.Gt,
	tok.Gte:      op.Gte,
	tok.And:      op.And,
	tok.Or:       op.Or,
}

func (cg *cgen) function(fn *ast.Function) {
	cg.params(fn.Params)
	cg.ReturnAnnotation = fn.ReturnAnnotation
	cg.chainNew(fn)
	stmts := fn.Body
	cg.firstStatement = true
	for si, stmt := range stmts {
		cg.statement(stmt, nil, si == len(stmts)-1)
		cg.firstStatement = false
	}
}

func (cg *cgen) params(params []ast.Param) {
	cg.Nparams = uint8(len(params))
	for i, p := range params {
		name, flags := param(p.Name.Name)
		if flags == AtParam && len(params) != 1 {
			panic("@param must be the only parameter")
		}
		cg.Names = append(cg.Names, name) // no duplicate reuse
		cg.Flags = append(cg.Flags, flags)
		if p.Annotations != "" && flags != AtParam {
			if cg.ParamAnnotations == nil {
				cg.ParamAnnotations = make([]string, len(params))
			}
			cg.ParamAnnotations[i] = p.Annotations
		}
		if p.DefVal != nil {
			cg.Ndefaults++
			cg.Values = append(cg.Values, p.DefVal) // no duplicate reuse
		}
	}
}

var strNew = StrVal("New")

func (cg *cgen) chainNew(fn *ast.Function) {
	if !fn.IsNewMethod || hasSuperCall(fn.Body) || cg.base <= 0 {
		return
	}
	cg.savePos(fn.Position())
	cg.emit(op.This)
	cg.emitValue(strNew)
	cg.emitUint16(op.Super, cg.base)
	if len(fn.Body) > 0 {
		cg.emitUint8(op.CallMethDiscard, 0)
	} else {
		cg.emitUint8(op.CallMethNilOk, 0)
	}
}

func hasSuperCall(stmts []ast.Statement) bool {
	if len(stmts) < 1 {
		return false
	}
	expr, ok := stmts[0].(*ast.ExprStmt)
	if !ok {
		return false
	}
	call, ok := expr.E.(*ast.Call)
	if !ok {
		return false
	}
	fn, ok := call.Fn.(*ast.Ident)
	return ok && fn.Name == "super"
}

func param(p string) (string, Flag) {
	if p[0] == '@' {
		return p[1:], AtParam
	}
	var flag Flag
	if p[0] == '.' {
		flag = DotParam
		p = p[1:]
	}
	if p[0] == '_' {
		flag |= DynParam
		p = p[1:]
	}
	if flag&DotParam == DotParam && str.Capitalized(p) {
		flag |= PubParam
		p = str.Uncapitalize(p)
	}
	return p, flag
}

// savePos saves source to code position information (for call stacks)
func (cg *cgen) savePos(sp int) {
	if cg.srcPos == nil {
		cg.srcBase = sp
		cg.srcPrev = sp
		cg.srcPos = make([]byte, 0, 8)
	} else {
		ds := sp - cg.srcPrev
		dc := len(cg.code) - cg.codePrev
		for ds > 0 || dc > 0 {
			ns := min(math.MaxUint8, ds)
			nc := min(math.MaxUint8, dc)
			cg.srcPos = append(cg.srcPos, byte(ns), byte(nc))
			ds -= ns
			dc -= nc
		}
		cg.srcPrev = sp
	}
	cg.codePrev = len(cg.code)
}

func (cg *cgen) statement(node ast.Statement, labels *Labels, lastStmt bool) {
	if node == nil {
		return
	}
	cg.savePos(node.Position())
	cg.coverEmit = cg.cover
	switch node := node.(type) {
	case *ast.Compound:
		cg.statements(node.Body, labels)
	case *ast.Return:
		cg.returnStmt(node, lastStmt)
	case *ast.If:
		cg.ifStmt(node, labels)
	case *ast.Switch:
		cg.switchStmt(node, labels)
	case *ast.Forever:
		cg.foreverStmt(node)
	case *ast.While:
		cg.whileStmt(node)
	case *ast.DoWhile:
		cg.dowhileStmt(node)
	case *ast.For:
		cg.forClassicStmt(node)
	case *ast.ForIn:
		cg.forInStmt(node)
	case *ast.Throw:
		cg.expr(node.E)
		cg.emit(op.Throw)
	case *ast.TryCatch:
		cg.tryCatchStmt(node, labels)
	case *ast.Break:
		cg.breakStmt(labels)
	case *ast.Continue:
		cg.continueStmt(labels)
	case *ast.ExprStmt:
		cg.exprStmt(node.E, lastStmt)
	case *ast.MultiAssign:
		cg.multiAssign(node)
	case *ast.AtAssign:
		cg.atAssign(node, lastStmt)
	default:
		panic("unexpected statement type " + fmt.Sprintf("%T", node))
	}
}

func (cg *cgen) statements(stmts []ast.Statement, labels *Labels) {
	for _, stmt := range stmts {
		cg.statement(stmt, labels, false)
	}
}

func (cg *cgen) returnStmt(node *ast.Return, lastStmt bool) {
	if cg.isNew && len(node.Exprs) > 0 {
		panic("New cannot return a value")
	}
	if node.ReturnSpread {
		cg.expr2(node.Exprs[0], callNilOk)
		if cg.isBlock {
			cg.emit(op.BlockReturnSpread)
		} else {
			cg.emit(op.ReturnSpread)
		}
		return
	}
	if len(node.Exprs) > 1 {
		assert.That(!node.ReturnThrow)
		for _, e := range node.Exprs {
			cg.expr2(e, callNoNil)
		}
		if cg.isBlock {
			cg.emit(op.BlockReturnMulti, byte(len(node.Exprs)))
		} else {
			cg.emit(op.ReturnMulti, byte(len(node.Exprs)))
		}
		return
	}
	var expr ast.Expr
	if len(node.Exprs) == 1 {
		expr = node.Exprs[0]
		cg.expr2(expr, callNilOk)
	}
	if cg.isBlock {
		if expr == nil {
			cg.emit(op.BlockReturnNil)
		} else {
			cg.emit(op.BlockReturn)
		}
	} else {
		if node.ReturnThrow {
			cg.emit(op.ReturnThrow)
		} else if !lastStmt {
			if expr == nil {
				cg.emit(op.ReturnNil)
			} else {
				cg.emit(op.Return)
			}
		}
	}
}

func (cg *cgen) breakStmt(labels *Labels) {
	if labels != nil {
		labels.brk = cg.emitJump(op.Jump, labels.brk)
	} else if cg.isBlock {
		cg.emit(op.BlockBreak)
	} else {
		panic("break can only be used within a loop")
	}
}

func (cg *cgen) continueStmt(labels *Labels) {
	if labels != nil {
		if labels.cont != -1 && labels.cont < len(cg.code) {
			cg.emitBwdJump(op.Jump, labels.cont)
		} else {
			labels.cont = cg.emitJump(op.Jump, labels.cont)
		}
	} else if cg.isBlock {
		cg.emit(op.BlockContinue)
	} else {
		panic("continue can only be used within a loop")
	}
}

func (cg *cgen) ifStmt(node *ast.If, labels *Labels) {
	cg.expr(node.Cond)
	f := cg.emitJump(op.JumpFalse, -1)
	cg.statement(node.Then, labels, false)
	if node.Else != nil {
		end := cg.emitJump(op.Jump, -1)
		cg.placeLabel(f)
		cg.statement(node.Else, labels, false)
		cg.placeLabel(end)
	} else {
		cg.placeLabel(f)
	}
}

var strUnhandled = StrVal("unhandled switch value")

func (cg *cgen) switchStmt(node *ast.Switch, labels *Labels) {
	cg.expr(node.E)
	end := -1
	for _, c := range node.Cases {
		caseBody, afterCase := -1, -1
		for v, e := range c.Exprs {
			cg.expr(e)
			if v < len(c.Exprs)-1 {
				caseBody = cg.emitJump(op.JumpIs, caseBody)
			} else {
				afterCase = cg.emitJump(op.JumpIsnt, afterCase)
			}
		}
		cg.placeLabel(caseBody)
		cg.statements(c.Body, labels)
		end = cg.emitJump(op.Jump, end)
		cg.placeLabel(afterCase)
	}
	cg.emit(op.Pop)
	if node.Default != nil { // specifically nil and not len 0
		cg.statements(node.Default, labels)
	} else {
		cg.emitValue(strUnhandled)
		cg.emit(op.Throw)
	}
	cg.placeLabel(end)
}

func (cg *cgen) foreverStmt(node *ast.Forever) {
	labels := cg.newLabels()
	cg.statement(node.Body, labels, false)
	cg.emitBwdJump(op.Jump, labels.cont)
	cg.placeLabel(labels.brk)
}

func (cg *cgen) whileStmt(node *ast.While) {
	labels := cg.newLabels()
	cond := cg.emitJump(op.Jump, -1)
	loop := cg.label()
	cg.statement(node.Body, labels, false)
	cg.placeLabel(cond)
	cg.expr(node.Cond)
	cg.emitBwdJump(op.JumpTrue, loop)
	cg.placeLabel(labels.brk)
}

func (cg *cgen) dowhileStmt(node *ast.DoWhile) {
	labels := &Labels{brk: -1, cont: -1}
	loop := cg.label()
	cg.statement(node.Body, labels, false)
	cg.placeLabel(labels.cont)
	cg.expr(node.Cond)
	cg.emitBwdJump(op.JumpTrue, loop)
	cg.placeLabel(labels.brk)
}

func (cg *cgen) forClassicStmt(node *ast.For) {
	cg.exprList(node.Init)
	labels := &Labels{brk: -1, cont: -1}
	cond := -1
	if node.Cond != nil {
		cond = cg.emitJump(op.Jump, -1)
	}
	loop := cg.label()
	cg.statement(node.Body, labels, false)
	cg.placeLabel(labels.cont)
	cg.exprList(node.Inc) // increment
	if node.Cond == nil {
		cg.emitBwdJump(op.Jump, loop)
	} else {
		cg.placeLabel(cond)
		cg.expr(node.Cond)
		cg.emitBwdJump(op.JumpTrue, loop)
	}
	cg.placeLabel(labels.brk)
}

func (cg *cgen) forInStmt(node *ast.ForIn) {
	if node.E2 != nil {
		cg.forRange(node)
		return
	}
	cg.expr(node.E)
	if node.Var2.Name == "" {
		cg.emit(op.Iter)
	} else {
		cg.emit(op.Iter2)
	}
	labels := &Labels{brk: -1, cont: -1}
	start := cg.emitJump(op.Jump, -1)
	loop := cg.label()
	cg.statement(node.Body, labels, false)

	cg.placeLabel(labels.cont)
	cg.placeLabel(start)
	cg.emitCover() // so relative is correct
	label := loop - len(cg.code) - 4
	if node.Var2.Name == "" {
		cg.emit(op.ForIn, byte(cg.name(node.Var.Name)),
			byte(label>>8), byte(label))
	} else {
		label--
		cg.emit(op.ForIn2,
			byte(cg.name(node.Var.Name)), byte(cg.name(node.Var2.Name)),
			byte(label>>8), byte(label))
	}
	cg.placeLabel(labels.brk)
	cg.emit(op.Pop)
}

var fldr ast.Folder
var minusOne = &ast.Constant{Val: MinusOne}

func (cg *cgen) forRange(node *ast.ForIn) {
	cg.expr(node.E2)                                          // stays on stack
	cg.expr(fldr.Nary(tok.Add, []ast.Expr{node.E, minusOne})) // stays on stack
	labels := &Labels{brk: -1, cont: -1}
	start := cg.emitJump(op.Jump, -1)
	loop := cg.label()
	cg.statement(node.Body, labels, false)

	cg.placeLabel(labels.cont)
	cg.placeLabel(start)
	if node.Var.Name == "" {
		cg.emitBwdJump(op.ForRange, loop)
	} else {
		cg.emitCover() // so relative is correct
		label := loop - len(cg.code) - 4
		cg.emit(op.ForRangeVar, byte(cg.name(node.Var.Name)),
			byte(label>>8), byte(label))
	}

	cg.placeLabel(labels.brk)
	cg.emit(op.Pop)
	cg.emit(op.Pop)
}

func (cg *cgen) tryCatchStmt(node *ast.TryCatch, labels *Labels) {
	cg.coverEmit = false
	catch := cg.emitJump(op.Try, -1)
	cg.emitMore(byte(cg.value(StrVal(node.CatchFilter))))
	cg.statement(node.Try, labels, false)
	after := cg.emitJump(op.Catch, -1)
	cg.placeLabel(catch)
	if node.Catch != nil {
		cg.savePos(int(node.CatchPos))
	}
	if node.CatchVar.Name != "" {
		cg.emit(op.Store, byte(cg.name(node.CatchVar.Name)))
	}
	cg.emit(op.Pop)
	if node.Catch != nil {
		cg.statement(node.Catch, labels, false)
	}
	cg.placeLabel(after)
}

func (cg *cgen) exprList(list []ast.Expr) {
	for _, expr := range list {
		cg.expr(expr)
		cg.emit(op.Pop)
	}
}

func (cg *cgen) exprStmt(expr ast.Expr, lastStmt bool) {
	if lastStmt {
		cg.expr2(expr, callNilOk)
	} else if _, ok := expr.(*ast.Constant); !ok {
		cg.expr2(expr, callDiscard)
		if !discardLeavesNothing(expr) {
			cg.emit(op.Pop)
		}
	}
}

// discardLeavesNothing determines whether expr2 with callDiscard
// leaves nothing on the stack.
// WARNING: this must match expr2 - only Call and Trinary
// (possibly parenthesized) discard their value.
func discardLeavesNothing(e ast.Expr) bool {
	for {
		u, ok := e.(*ast.Unary)
		if !ok || u.Tok != tok.LParen {
			break
		}
		e = u.E
	}
	switch e.(type) {
	case *ast.Call, *ast.Trinary:
		return true
	}
	return false
}

func (cg *cgen) multiAssign(node *ast.MultiAssign) {
	refs := make([]int, len(node.Lhs))
	for i, expr := range node.Lhs {
		refs[i] = cg.lvalue(expr)
	}
	cg.call(node.Rhs.(*ast.Call), callNilOk)
	cg.emit(op.PushReturn, byte(len(refs)))
	for _, ref := range refs {
		cg.store(ref)
		cg.emit(op.Pop)
	}
}

func (cg *cgen) atAssign(node *ast.AtAssign, lastStmt bool) {
	ref := cg.lvalue(node.Lhs)
	cg.call(node.Rhs.(*ast.Call), callNilOk)
	cg.emit(op.Gather)
	cg.store(ref)
	if !lastStmt {
		cg.emit(op.Pop)
	}
}

// expressions -----------------------------------------------------------------

func (cg *cgen) expr(node ast.Expr) {
	cg.expr2(node, callNoNil)
}

func (cg *cgen) expr2(node ast.Expr, ct calltype) {
	switch node := node.(type) {
	case *ast.Constant:
		cg.emitValue(node.Val)
	case *ast.Ident:
		cg.identifier(node)
	case *ast.Unary:
		cg.unary(node, ct)
	case *ast.Binary:
		cg.binary(node)
	case *ast.Nary:
		cg.nary(node)
	case *ast.Trinary:
		cg.trinary(node, ct)
	case *ast.Mem:
		// allow the receiver to be a call with multiple return values
		// e.g. fn()[i], handled by op.Get
		cg.expr2(node.E, callNilOk)
		cg.expr(node.M)
		cg.emit(op.Get)
	case *ast.RangeTo:
		cg.expr(node.E)
		cg.exprOr(node.From, op.Zero)
		cg.exprOr(node.To, op.MaxInt)
		cg.emit(op.RangeTo)
	case *ast.RangeLen:
		cg.expr(node.E)
		cg.exprOr(node.From, op.Zero)
		cg.exprOr(node.Len, op.MaxInt)
		cg.emit(op.RangeLen)
	case *ast.In:
		cg.inExpr(node)
	case *ast.InRange:
		cg.inRange(node)
	case *ast.Call:
		cg.call(node, ct)
	case *ast.Block:
		cg.block(node)
	default:
		panic("unhandled expression type: " + fmt.Sprintf("%T", node))
	}
}

func (cg *cgen) exprOr(expr ast.Expr, op op.Opcode) {
	if expr == nil {
		cg.emit(op)
	} else {
		cg.expr(expr)
	}
}

func (cg *cgen) identifier(node *ast.Ident) {
	if node.Name == "this" {
		cg.emit(op.This)
	} else if isLocal(node.Name) {
		i := cg.name(node.Name)
		if node.Name[0] == '_' {
			cg.emitUint8(op.Dyload, i)
		} else {
			cg.emitUint8(op.Load, i)
		}
	} else if node.Name[0] == '_' {
		// reference to _Name (validated by the parser)
		if cg.prevDef == nil {
			panic("can't find " + node.Name)
		}
		if cg.prevDef == unknownDef {
			// defer "can't find" to run time
			cg.emitUint16(op.Global, Global.Num(node.Name))
			return
		}
		cg.emitValue(cg.prevDef)
		// for _Name class base see constant.go Parser.ckBase
	} else {
		cg.emitUint16(op.Global, Global.Num(node.Name))
	}
}

// includes dynamic
func isLocal(s string) bool {
	if s[0] == '_' && len(s) > 1 {
		s = s[1:]
	}
	return 'a' <= s[0] && s[0] <= 'z'
}

// name returns the slot index for a variable
func (cg *cgen) name(s string) int {
	// Look up pre-assigned slot index from Function.Vars
	if idx, ok := cg.fn.Vars[s]; ok {
		i := int(idx)
		if i >= len(cg.Names) {
			cg.Names = append(cg.Names, make([]string, i-len(cg.Names)+1)...)
		}
		if cg.Names[i] == "" {
			cg.Names[i] = s
		}
		return i
	}
	// Variable not in Vars - assign dynamically (for functions without blocks)
	i := len(cg.Names)
	if i >= SharedSlotStart {
		panic("too many local variables (>=SharedSlotStart)")
	}
	cg.fn.Vars[s] = int16(i)
	cg.Names = append(cg.Names, s)
	return i
}

func (cg *cgen) unary(node *ast.Unary, ct calltype) {
	if node.Tok == tok.LParen {
		cg.expr2(node.E, ct)
		return
	}
	if node.Tok == tok.Div {
		cg.emit(op.One)
		cg.expr(node.E)
		cg.emit(op.Div)
		return
	}
	o := utok2op[node.Tok]
	if tok.Inc <= node.Tok && node.Tok <= tok.PostDec {
		ref := cg.lvalue(node.E)
		cg.emit(op.One)
		i := byte(0) // add
		if node.Tok == tok.Dec || node.Tok == tok.PostDec {
			i = 0b10 // sub
		}
		if node.Tok == tok.PostInc || node.Tok == tok.PostDec {
			i |= 1 // retOrig
		}
		if ref == memRef {
			cg.emit(op.GetPut, i)
		} else { // local
			cg.handleDynamic(ref)
			cg.emitUint8(op.LoadStore, ref)
			cg.emitMore(i)
		}
	} else {
		cg.expr(node.E)
		cg.emit(o)
	}
}

// Unary ast expr node token to operation
var utok2op = [tok.Ntokens]op.Opcode{
	tok.Add:     op.UnaryPlus,
	tok.Sub:     op.UnaryMinus,
	tok.Not:     op.Not,
	tok.BitNot:  op.BitNot,
	tok.Inc:     op.Add,
	tok.PostInc: op.Add,
	tok.Dec:     op.Sub,
	tok.PostDec: op.Sub,
}

func (cg *cgen) binary(node *ast.Binary) {
	switch node.Tok {
	case tok.Eq:
		ref := cg.lvalue(node.Lhs)
		cg.expr(node.Rhs)
		cg.store(ref)
	case tok.AddEq, tok.SubEq, tok.CatEq, tok.MulEq, tok.DivEq, tok.ModEq,
		tok.LShiftEq, tok.RShiftEq, tok.BitOrEq, tok.BitAndEq, tok.BitXorEq:
		ref := cg.lvalue(node.Lhs)
		cg.expr(node.Rhs)
		i := byte(node.Tok-tok.AddEq) << 1
		if ref == memRef {
			cg.emit(op.GetPut, i)
		} else { // local
			cg.handleDynamic(ref)
			cg.emitUint8(op.LoadStore, ref)
			cg.emitMore(i)
		}
	case tok.Match, tok.MatchNot:
		if rhs, ok := node.Rhs.(*ast.Constant); ok {
			if s, ok := rhs.Val.ToStr(); ok {
				rhs.Val = SuRegex{Pat: regex.Compile(s)}
			}
		}
		fallthrough
	case tok.Is, tok.Isnt, tok.Mod,
		tok.LShift, tok.RShift, tok.Lt, tok.Lte, tok.Gt, tok.Gte:
		cg.expr(node.Lhs)
		cg.expr(node.Rhs)
		cg.emit(tok2op[node.Tok])
	default:
		panic("unhandled binary operation " + node.Tok.String())
	}
}

func (cg *cgen) handleDynamic(ref int) {
	if ref < len(cg.Names) && cg.Names[ref][0] == '_' {
		cg.emitUint8(op.Dyload, ref)
		cg.emit(op.Pop)
	}
}

func (cg *cgen) nary(node *ast.Nary) {
	if node.Tok == tok.And || node.Tok == tok.Or {
		cg.andorExpr(node)
	} else if node.Tok == tok.Mul {
		cg.muldivExpr(node)
	} else if node.Tok == tok.Cat && len(node.Exprs) >= 3 {
		for _, e := range node.Exprs {
			cg.expr(e)
		}
		cg.emitUint8(op.CatN, len(node.Exprs))
	} else { // Add, Sub, Cat (binary), BitOr, BitAnd, BitXor
		o := tok2op[node.Tok]
		cg.expr(node.Exprs[0])
		for _, e := range node.Exprs[1:] {
			if node.Tok == tok.Add && isUnary(e, tok.Sub) {
				cg.expr(e.(*ast.Unary).E)
				cg.emit(op.Sub)
			} else {
				cg.expr(e)
				cg.emit(o)
			}
		}
	}
}

func (cg *cgen) andorExpr(node *ast.Nary) {
	label := -1
	cg.expr(node.Exprs[0])
	for _, e := range node.Exprs[1:] {
		label = cg.emitJump(tok2op[node.Tok], label)
		cg.expr(e)
	}
	lastExpr := node.Exprs[len(node.Exprs)-1]
	if !isCompare(lastExpr) {
		cg.emit(op.Bool) // not needed if last expr was comparison
	}
	cg.placeLabel(label)
}

func isCompare(e ast.Expr) bool {
	bin, ok := e.(*ast.Binary)
	return ok && tok.CompareStart < bin.Tok && bin.Tok < tok.CompareEnd
}

func (cg *cgen) muldivExpr(node *ast.Nary) {
	var divs []ast.Expr
	cg.expr(node.Exprs[0])
	for _, e := range node.Exprs[1:] {
		if isUnary(e, tok.Div) {
			divs = append(divs, e.(*ast.Unary).E)
		} else {
			cg.expr(e)
			cg.emit(op.Mul)
		}
	}
	if len(divs) > 0 {
		cg.expr(divs[0])
		for _, e := range divs[1:] {
			cg.expr(e)
			cg.emit(op.Mul)
		}
		cg.emit(op.Div)
	}
}

func isUnary(e ast.Expr, tok tok.Token) bool {
	u, ok := e.(*ast.Unary)
	return ok && u.Tok == tok
}

func (cg *cgen) trinary(node *ast.Trinary, ct calltype) {
	f, end := -1, -1
	cg.expr(node.Cond)
	f = cg.emitJump(op.QMark, f)
	if ct == callDiscard {
		// leave nothing on the stack;
		// calls use Discard which clears ReturnMulti
		cg.trinaryBranch(node.T)
		end = cg.emitJump(op.Jump, end)
		cg.placeLabel(f)
		cg.trinaryBranch(node.F)
		cg.placeLabel(end)
		return
	}
	// always leave a value on the stack
	cg.expr2(node.T, ct)
	end = cg.emitJump(op.Jump, end)
	cg.placeLabel(f)
	cg.expr2(node.F, ct)
	cg.placeLabel(end)
}

// trinaryBranch compiles a branch of a trinary in discard context,
// leaving nothing on the stack.
func (cg *cgen) trinaryBranch(e ast.Expr) {
	if discardLeavesNothing(e) {
		cg.expr2(e, callDiscard)
	} else {
		cg.expr2(e, callNilOk)
		cg.emit(op.Pop)
	}
}

func (cg *cgen) inExpr(node *ast.In) {
	if len(node.Exprs) == 0 {
		cg.emit(op.False)
		return
	}
	end := -1
	cg.expr(node.E)
	for j, e := range node.Exprs {
		cg.expr(e)
		if j < len(node.Exprs)-1 {
			end = cg.emitJump(op.In, end)
		} else {
			cg.emit(op.Is)
		}
	}
	cg.placeLabel(end)
}

func (cg *cgen) inRange(node *ast.InRange) {
	cg.expr(node.E)
	cg.emit(op.InRange,
		byte(node.OrgTok), byte(cg.value(node.Org.(*ast.Constant).Val)),
		byte(node.EndTok), byte(cg.value(node.End.(*ast.Constant).Val)))
}

func (cg *cgen) emitValue(val Value) {
	if val == True {
		cg.emit(op.True)
	} else if val == False {
		cg.emit(op.False)
	} else if IsEmptyStr(val) {
		cg.emit(op.EmptyStr)
	} else if i, ok := SuIntToInt(val); ok && math.MinInt16 < i && i <= math.MaxInt16 {
		switch i {
		case 0:
			cg.emit(op.Zero)
		case 1:
			cg.emit(op.One)
		case -1:
			cg.emit(op.MinusOne)
		default:
			cg.emitInt16(op.Int, i)
		}
	} else {
		cg.emitUint8(op.Value, cg.value(val))
	}
}

// value returns an index for the constant value
// reusing if duplicate, adding otherwise
func (cg *cgen) value(v Value) int {
	for i, v2 := range cg.Values {
		// need the type check to differentiate object and record
		if v.Equal(v2) && v.Type() == v2.Type() {
			return i
		}
	}
	i := len(cg.Values)
	if i > math.MaxUint8 {
		panic("too many constants (>255)")
	}
	cg.Values = append(cg.Values, v)
	return i
}

const memRef = -1

// lvalue returns memRef or the index of the local variable
func (cg *cgen) lvalue(node ast.Expr) int {
	switch node := node.(type) {
	case *ast.Ident:
		if isLocal(node.Name) {
			return cg.name(node.Name)
		}
	case *ast.Mem:
		cg.expr(node.E)
		cg.expr(node.M)
		return memRef
	}
	panic("invalid lvalue: " + fmt.Sprint(node))
}

func (cg *cgen) store(ref int) {
	if ref == memRef {
		cg.emit(op.Put)
	} else {
		cg.emitUint8(op.Store, ref)
	}
}

var superNew = &ast.Mem{
	E: &ast.Ident{Name: "super"},
	M: &ast.Constant{Val: strNew}}

func (cg *cgen) call(node *ast.Call, ct calltype) {
	fn := node.Fn

	if id, ok := fn.(*ast.Ident); ok && id.Name == "super" {
		if !cg.isNew {
			panic("super(...) only valid in New method")
		}
		if !cg.firstStatement {
			panic("super(...) must be first statement")
		}
		fn = superNew // super(...) => super.New(...)
	}

	mem, method := fn.(*ast.Mem)
	superCall := false
	if method {
		if x, ok := mem.E.(*ast.Ident); ok && x.Name == "super" {
			superCall = true
			if cg.base <= 0 {
				panic("super requires parent")
			}
			cg.emit(op.This)
		} else {
			cg.expr(mem.E)
		}
	}
	argspec := cg.args(node.Args)
	if method {
		if fn != superNew {
			if c, ok := mem.M.(*ast.Constant); ok && StrOrEmpty(c.Val) == "New" {
				panic("can't explicitly call New method")
			}
		}
		cg.expr(mem.M)
		if superCall {
			cg.emitUint16(op.Super, cg.base)
		}
		cg.emit(op.CallMethDiscard + op.Opcode(ct))
	} else {
		cg.expr(fn)
		cg.emit(op.CallFuncDiscard + op.Opcode(ct))
	}
	assert.That(argspec < math.MaxUint8)
	cg.emitMore(byte(argspec))
}

// generates code to push the arguments and returns an ArgSpec index
func (cg *cgen) args(args []ast.Arg) int {
	if len(args) == 1 {
		switch args[0].NameStr() {
		case "@":
			cg.expr(args[0].E)
			return AsEach
		case "@+1":
			cg.expr(args[0].E)
			return AsEach1
		}
	}
	var spec []byte
	for _, arg := range args {
		if arg.Name != nil {
			i := cg.value(arg.Name)
			spec = append(spec, byte(i))
		}
		cg.expr(arg.E)
	}
	assert.That(len(args) < math.MaxUint8)
	return cg.argspec(&ArgSpec{Nargs: byte(len(args)), Spec: spec})
}

func (cg *cgen) argspec(as *ArgSpec) int {
	as.Names = cg.Values // not final, but needed for Equal
	for i, a := range StdArgSpecs {
		if as.Equal(&a) {
			return i
		}
	}
	for i, a := range cg.argspecs {
		if cg.argSpecEq(&a, as) {
			return i + len(StdArgSpecs)
		}
	}
	cg.argspecs = append(cg.argspecs, *as)
	return len(cg.argspecs) - 1 + len(StdArgSpecs)
}

// argSpecEq checks if two ArgSpec's are equal
// using cg.Values instead of the ArgSpec Names
// We can't set argspec.Names = cg.Values yet
// because cg.Values is still growing and may be reallocated.
func (cg *cgen) argSpecEq(a1, a2 *ArgSpec) bool {
	if a1.Nargs != a2.Nargs || a1.Each != a2.Each || len(a1.Spec) != len(a2.Spec) {
		return false
	}
	for i := range a1.Spec {
		if !cg.Values[a1.Spec[i]].Equal(cg.Values[a2.Spec[i]]) {
			return false
		}
	}
	return true
}

func (cg *cgen) block(b *ast.Block) {
	f := &b.Function
	var fn *SuFunc
	if b.CompileAsFunction {
		fn = codegen2(cg.Lib, b.Name, f, true, cg.prevDef)
		cg.emitValue(fn)
	} else {
		// closure
		fn, _ = codegenClosureBlock(f, cg)
		i := cg.value(fn)
		cg.emitUint8(op.Closure, i)
	}
	fn.IsBlock = true
}

// helpers ---------------------------------------------------------------------

// emit is used to append an op code
func (cg *cgen) emit(oc op.Opcode, b ...byte) {
	cg.emitCover()

	if op.Nop < cg.prevOp && cg.prevOp <= op.This {
		for _, combo := range opcodeCombinations {
			if oc == combo.second && cg.prevOp == combo.first {
				// Replace the first opcode with the combined opcode
				opcodePos := len(cg.code) - 1 - combo.firstArgs
				cg.code[opcodePos] = byte(combo.combined)
				// Append the second opcode's operand(s)
				cg.code = append(cg.code, b...)
				cg.prevOp = op.Nop
				return
			}
		}
	}
	cg.prevOp = oc

	cg.code = append(append(cg.code, byte(oc)), b...)
}

func (cg *cgen) emitCover() {
	if cg.coverEmit {
		cg.prevOp = op.Nop
		cg.code = append(cg.code, byte(op.Cover))
		cg.coverEmit = false
	}
}

func (cg *cgen) emitMore(b ...byte) {
	cg.code = append(cg.code, b...)
}

func (cg *cgen) emitUint8(op op.Opcode, i int) {
	assert.That(0 <= i && i < math.MaxUint8)
	cg.emit(op, byte(i))
}

func (cg *cgen) emitInt16(op op.Opcode, i int) {
	assert.That(math.MinInt16 <= i && i <= math.MaxInt16)
	cg.emit(op, byte(i>>8), byte(i))
}

func (cg *cgen) emitUint16(op op.Opcode, i int) {
	assert.That(0 <= i && i < math.MaxUint16)
	cg.emit(op, byte(i>>8), byte(i))
}

func (cg *cgen) emitJump(op op.Opcode, label int) int {
	assert.That(math.MinInt16 <= label && label <= math.MaxInt16)
	cg.emit(op, byte(label>>8), byte(label))
	return len(cg.code) - 3
}

func (cg *cgen) emitBwdJump(op op.Opcode, label int) {
	cg.emitCover()                        // so relative is correct
	cg.emitJump(op, label-len(cg.code)-3) // convert to relative offset
}

func (cg *cgen) label() int {
	cg.prevOp = op.Nop
	return len(cg.code)
}

func (cg *cgen) placeLabel(i int) {
	cg.prevOp = op.Nop
	var adr, next int
	for ; i >= 0; i = next {
		next = int(cg.target(i))
		adr = len(cg.code) - (i + 3) // convert to relative offset
		assert.That(math.MinInt16 <= adr && adr <= math.MaxInt16)
		cg.code[i+1] = byte(adr >> 8)
		cg.code[i+2] = byte(adr)
	}
}

func (cg *cgen) target(i int) int16 {
	return int16(uint16(cg.code[i+1])<<8 | uint16(cg.code[i+2]))
}

type Labels struct {
	brk  int // chained forward jump
	cont int // backward jump
}

// newLabels should be called where continue should go
func (cg *cgen) newLabels() *Labels {
	return &Labels{brk: -1, cont: cg.label()}
}
