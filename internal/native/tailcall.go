// Why: `become f(args)` must replace the caller's frame in every profile,
// so a chain of any length runs in constant stack; the native backend must
// emit it as a jump, not a call, to compile such a function at all.
//
// What: reserveIncomingPtrs (frame slots that keep incoming argument
// pointers for a tail call) and emitTailCall (a TermTailCall).
//
// How: check makes the callee's signature the caller's (E0312) and lets an
// argument travel in memory only when it is the caller's own parameter at
// its own position, not var (E0313); System V byval parameters on a tail
// edge never reach this backend (canEmitPack). So the callee's stack
// arguments occupy exactly the caller's incoming argument area: each
// argument is staged into a temporary, stack parts are written into that
// area at [rbp + 16 + offset], an indirect argument passes on the pointer
// the caller received (kept in a frame slot when it came in a register, left
// in place when it came on the stack) after its homed copy, which the body
// may have changed through a shared reference, is copied back through that
// pointer, a hidden result pointer passes on the
// caller's own, register arguments are loaded last, and the epilogue ends in
// a jump to the callee (through R11 for a fn value, a REX.W jmp, the form
// the Win64 unwinder takes for a tail call), recorded for .eh_frame
// (epilogue.go).

package native

import (
	"mk/internal/abi"
	"mk/internal/mir"
	"mk/internal/source"
	"mk/internal/types"
)

// reserveIncomingPtrs gives each parameter passed as a pointer in a register
// a frame slot below cur that keeps the pointer, when the body ends in a tail
// call; it returns the new end of the locals.
func (fe *fnEmit) reserveIncomingPtrs(cur int32) int32 {
	tail := false
	for bi := range fe.b.Blocks {
		if fe.b.Blocks[bi].Term.Kind == mir.TermTailCall {
			tail = true
			break
		}
	}
	if !tail {
		return cur
	}
	for i := 0; i < int(fe.b.ParamCount); i++ {
		loc := fe.sig.pLocs[i]
		if loc.slot.Kind != abi.Indirect || loc.byval || !loc.partInReg[0] {
			continue
		}
		if fe.inPtr == nil {
			fe.inPtr = make([]int32, fe.b.ParamCount)
		}
		cur = alignUp32Signed(cur+8, 8)
		fe.inPtr[i] = cur
	}
	return cur
}

// emitTailCall lowers a TermTailCall to a jump that replaces this frame.
func (fe *fnEmit) emitTailCall(t *mir.Terminator) {
	a, g := fe.a, fe.pe
	if t.Spawn != mir.NoLocal || t.HasErr {
		source.ICEf(fe.spanOf(t.Span), "native: a tail call with a spawn or an error edge")
	}
	args := fe.b.Args[t.Args.Start:t.Args.End()]
	var ns *nativeSig
	sym := ""
	fnOff := int32(0)
	switch t.Callee.Kind {
	case mir.CallDirect:
		cargs, _ := g.calleeArgs(fe.b, t)
		fi := g.funcIndex(t.Callee.Fn.Item, cargs)
		sym = g.unit.Funcs[fi].Symbol
		g.markExtern(sym)
		ns = g.funcSigOf(fi)
	case mir.CallValue:
		fnOff = fe.allocTemp(8, 8)
		fe.loadScalarOperand(t.Callee.Value, RAX)
		a.movStore(8, RBP, -fnOff, RAX)
		ft := g.tt.Get(fe.operandType(t.Callee.Value))
		if ft.Kind != types.KFn {
			source.ICEf(fe.spanOf(t.Span), "native: a tail call through %s", g.tt.TypeString(fe.operandType(t.Callee.Value), nil))
		}
		params := make([]types.TypeID, len(ft.Fn.Params))
		for i, p := range ft.Fn.Params {
			params[i] = p.Type
		}
		ns = g.lowerSig(params, len(params), false, g.tt.ReturnType(ft.Fn.Result, ft.Fn.Errors))
	default:
		source.ICEf(fe.spanOf(t.Span), "native: a tail call of callee kind %d", t.Callee.Kind)
	}
	fe.checkTailSig(t, ns, args)

	// Stage every Direct argument: its value may be read from the incoming
	// argument area this call overwrites.
	argTmp := make([]int32, len(args))
	for i, arg := range args {
		if sl := ns.s.Params[i]; sl.Kind == abi.Direct {
			argTmp[i] = fe.allocTemp(max(sl.Size, 8), max(sl.Align, 8))
			fe.storeOperandToSlot(arg.Operand, RBP, -argTmp[i])
		}
	}
	const incoming = 16 // [rbp] saved rbp, [rbp+8] return address
	// An indirect argument passes on the pointer it came in, but the body
	// worked on its homed copy, which a non-var parameter of an
	// interior-mutable type may have changed: copy it back first.
	for i, loc := range ns.pLocs {
		dst := fe.locals[i+1]
		if loc.slot.Kind != abi.Indirect || dst.size == 0 {
			continue
		}
		if loc.partInReg[0] {
			a.movLoad(8, RAX, RBP, -fe.inPtr[i])
		} else {
			a.movLoad(8, RAX, RBP, incoming+loc.stkOff[0])
		}
		fe.copyBytes(RAX, 0, RBP, -dst.off, dst.size)
	}
	for i, loc := range ns.pLocs {
		if loc.slot.Kind != abi.Direct {
			continue
		}
		for pi := range loc.slot.Parts {
			if !loc.partInReg[pi] {
				a.movLoad(8, RAX, RBP, -argTmp[i]+int32(pi*8))
				a.movStore(8, RBP, incoming+loc.stkOff[pi], RAX)
			}
		}
	}
	if ns.sret {
		a.movLoad(8, ns.sretReg, RBP, -fe.sretOff)
	}
	for i, loc := range ns.pLocs {
		switch loc.slot.Kind {
		case abi.Indirect:
			// Passed on as received: a stack-passed pointer is still in
			// its slot of the incoming area.
			if loc.partInReg[0] {
				a.movLoad(8, loc.gpRegs[0], RBP, -fe.inPtr[i])
			}
		case abi.Direct:
			fe.loadRegParts(loc, false, RBP, -argTmp[i])
		}
	}
	if t.Callee.Kind == mir.CallValue {
		a.movLoad(8, R11, RBP, -fnOff)
	}
	fe.epilogue(func() {
		if t.Callee.Kind == mir.CallValue {
			a.jmpReg(R11)
		} else {
			a.jmpSym(sym)
		}
	})
}

// checkTailSig asserts what check guarantees of a tail call: the callee's
// lowered signature is the caller's (E0312), and an argument that travels
// in memory is the caller's own parameter at its own position, not var,
// whose incoming pointer this frame kept (E0313). A violation is a
// compiler defect.
func (fe *fnEmit) checkTailSig(t *mir.Terminator, ns *nativeSig, args []mir.Arg) {
	own := fe.sig
	ok := ns.sret == own.sret && len(ns.pLocs) == len(own.pLocs) && len(args) == len(ns.pLocs) &&
		abiSlotEqual(ns.s.Ret, own.s.Ret) && !ns.s.Variadic && !own.s.Variadic
	for i := 0; ok && i < len(ns.pLocs); i++ {
		ok = abiSlotEqual(ns.s.Params[i], own.s.Params[i])
	}
	if !ok {
		source.ICEf(fe.spanOf(t.Span), "native: a tail call whose callee's lowered signature differs from the caller's (check's E0312)")
	}
	for i, loc := range ns.pLocs {
		if loc.slot.Kind != abi.Indirect {
			continue
		}
		o := args[i].Operand
		if loc.byval || o.Kind != mir.OpCopy && o.Kind != mir.OpMove || o.Place.Proj.Len != 0 ||
			int(o.Place.Local) != i+1 || fe.b.Locals[i+1].Var || loc.partInReg[0] && (fe.inPtr == nil || fe.inPtr[i] == 0) {
			source.ICEf(fe.spanOf(t.Span), "native: tail call argument %d travels in memory and is not the caller's parameter %d (check's E0313)", i+1, i+1)
		}
	}
}
