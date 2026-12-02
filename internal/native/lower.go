// Why: the native backend lowers each pack member's MIR body directly to an
// x86-64 function prologue, block CFG, ABI calls, and FuncTable entry without
// building LLVM IR.
//
// What: packEmit.emit, fnEmit, local stack allocation, Win64/SysV parameter
// homing, terminator emission (Goto, Switch, Call, Return, Panic, Unreachable),
// call argument marshalling + Fallible return unpacking, and the line rows of
// each statement and terminator (lines.go).
//
// How: homes every MIR local in [rbp - off], maintains fixed scratch and
// outgoing-arg stack regions so RSP stays constant throughout the body (exact
// for Win64 .pdata and ELF .eh_frame), prepends the final stack-probed
// prologue once max frame size is known, and shifts call/data relocs cleanly.

package native

import (
	"strings"

	"mk/internal/abi"
	"mk/internal/mir"
	"mk/internal/source"
	"mk/internal/types"
)

const (
	rowMk    = 0
	rowOther = 2
)

type localSlot struct {
	off   int32 // negative offset from RBP: addr = [rbp - off] (off > 0)
	size  uint64
	align uint32
	t     types.TypeID
}

type fnEmit struct {
	pe     *packEmit
	f      *Func
	fi     int
	b      *mir.Body
	sig    *nativeSig
	a      *x64Asm
	labels []Label

	locals    []localSlot
	localsEnd int32
	curTemp   int32
	maxTemp   int32
	maxOut    int32

	sretOff int32 // saved incoming sret pointer [rbp - sretOff] when sig.sret
	span    mir.SpanID
	nsite   int
	win     bool
	rows    []LineRow // line rows at body offsets (lines.go)
}

func (pe *packEmit) emit() (*ObjModule, error) {
	pks := pe.unit.Packs[pe.p]
	// Pre-register every symbol defined in this pack so internal RIP relocs work.
	for _, fi := range pks {
		pe.defSyms[pe.unit.Funcs[fi].Symbol] = true
	}
	for _, gl := range pe.unit.Globals {
		if gl.Pack == pe.p {
			pe.globalSym(gl.Item)
		}
	}
	for _, fi := range pks {
		f := &pe.unit.Funcs[fi]
		fs, err := pe.emitFunc(fi, f)
		if err != nil {
			return nil, err
		}
		pe.funcs = append(pe.funcs, fs)
	}
	if pe.deadStub != nil {
		pe.funcs = append(pe.funcs, pe.deadStub)
	}
	return &ObjModule{
		Unit:    packLabel(pe.unit, pe.p),
		Funcs:   pe.funcs,
		Data:    pe.data,
		Externs: pe.extSyms,
	}, nil
}

func (pe *packEmit) funcRowSiteSym(f *Func) string {
	it := pe.items.Get(f.Item)
	if it == nil || !it.Span.File.IsValid() {
		return ""
	}
	name := it.Key.String()
	if mod := pe.items.Module(it.Module); mod != nil {
		name = strings.TrimPrefix(name, mod.Path+".")
		if mod.Std {
			name = ""
		}
	}
	if frame, named := pe.cfg.Frames[it.Key.String()]; named {
		name = frame
		if frame == "" {
			return ""
		}
	}
	return pe.fnSiteSym(it.Span, name, "mk.pos."+f.Symbol+".fn")
}

func (pe *packEmit) emitFunc(fi int, f *Func) (*FuncSym, error) {
	b := f.Body
	sig := pe.funcSigOf(fi)
	fe := &fnEmit{
		pe:     pe,
		f:      f,
		fi:     fi,
		b:      b,
		sig:    sig,
		a:      newX64Asm(),
		labels: make([]Label, len(b.Blocks)),
		locals: make([]localSlot, len(b.Locals)),
		win:    pe.cfg.Target.OS == types.OSWindows,
	}
	if fe.win {
		fe.maxOut = 32
	}
	for i := range fe.labels {
		fe.labels[i] = fe.a.newLabel()
	}

	// Allocate stack slots [rbp - off] for every local.
	cur := int32(0)
	if fe.win {
		// The Win64 prologue saves RDI and RSI at [rbp - 8] and [rbp - 16].
		cur = win64SavedBytes
	}
	if sig.sret {
		cur += 8
		fe.sretOff = cur
	}
	for i := range b.Locals {
		t := b.Locals[i].Type
		sz, al := pe.sizeAlign(t)
		if sz == 0 {
			fe.locals[i] = localSlot{off: 0, size: 0, align: max(al, 1), t: t}
			continue
		}
		// Pad slots up to 8 bytes (and 16 for aggregates >= 8 bytes or aligned).
		allocAl := max(int32(al), 8)
		allocSz := alignUp32Signed(int32(sz), 8)
		cur = alignUp32Signed(cur+allocSz, allocAl)
		fe.locals[i] = localSlot{off: cur, size: sz, align: al, t: t}
	}
	fe.localsEnd = alignUp32Signed(cur, 16)
	fe.curTemp = fe.localsEnd
	fe.maxTemp = fe.localsEnd

	// Home incoming ABI arguments before block 0.
	fe.homeParams()

	// Emit blocks in index order.
	for bi := range b.Blocks {
		fe.a.bind(fe.labels[bi])
		blk := &b.Blocks[bi]
		for si := range blk.Stmts {
			fe.curTemp = fe.localsEnd
			st := &blk.Stmts[si]
			fe.span = st.Span
			fe.lineAt(st.Span)
			if err := fe.emitStmt(st); err != nil {
				return nil, err
			}
		}
		fe.curTemp = fe.localsEnd
		fe.span = blk.Term.Span
		fe.lineAt(blk.Term.Span)
		if err := fe.emitTerm(&blk.Term); err != nil {
			return nil, err
		}
	}

	// Build the final prologue + body: on Win64 the fixed prologue that
	// saves RDI and RSI (win64UnwindInfo describes it), elsewhere push rbp;
	// mov rbp, rsp (ELF .eh_frame describes it); then reserve the frame.
	frameSize := alignUp32Signed(fe.maxTemp+fe.maxOut, 16)
	pro := newX64Asm()
	if fe.win {
		emitWin64Prologue(pro)
		frameSize -= win64SavedBytes // the pushes reserved the save slots
	} else {
		pro.push(RBP)
		pro.movRR(RBP, RSP)
	}
	prologLen := uint8(pro.off())
	if frameSize > 0 {
		pro.allocStack(fe.win, frameSize)
	}
	proBytes, proRelocs := pro.bytes()
	bodyBytes, bodyRelocs := fe.a.bytes()

	shift := uint32(len(proBytes))
	full := make([]byte, len(proBytes)+len(bodyBytes))
	copy(full, proBytes)
	copy(full[shift:], bodyBytes)
	allRelocs := make([]Reloc, 0, len(proRelocs)+len(bodyRelocs))
	allRelocs = append(allRelocs, proRelocs...)
	for _, r := range bodyRelocs {
		r.Off += shift
		allRelocs = append(allRelocs, r)
	}

	return &FuncSym{
		Name:      f.Symbol,
		Code:      full,
		Relocs:    allRelocs,
		Align:     16,
		Hidden:    true,
		Export:    pe.isExtern(f),
		PrologLen: prologLen,
		HasFrame:  true,
		SiteSym:   pe.funcRowSiteSym(f),
		RowKind:   rowMk,
		RowSym:    "mk.fr." + f.Symbol,
		Lines:     fe.finishLines(shift),
	}, nil
}

func (fe *fnEmit) allocTemp(size uint64, align uint32) int32 {
	sz := alignUp32Signed(int32(max(size, 1)), 8)
	al := max(int32(align), 8)
	off := alignUp32Signed(fe.curTemp+sz, al)
	fe.curTemp = off
	if off > fe.maxTemp {
		fe.maxTemp = off
	}
	return off
}

func (fe *fnEmit) needOut(outSize int32) {
	if outSize > fe.maxOut {
		fe.maxOut = alignUp32Signed(outSize, 16)
	}
}

// homeParams stores every incoming argument in its local's slot, in two
// passes. The first stores each register argument (GP, XMM, the sret pointer
// and the pointer of a Win64 indirect aggregate, spilled to a temporary) and
// each stack-passed scalar part. The second copies the indirect aggregates,
// a copy that runs through RSI, RDI, RCX and R10: on System V RDI, RSI and RCX
// carry integer arguments, so no copy may run before every register argument
// is stored.
func (fe *fnEmit) homeParams() {
	a := fe.a
	if fe.sig.sret {
		a.movStore(8, RBP, -fe.sretOff, fe.sig.sretReg)
	}
	callerStackBase := int32(16) // [rbp+0]=saved rbp, [rbp+8]=retaddr, [rbp+16]=arg stack
	ptrTmp := make([]int32, fe.b.ParamCount)
	for i := 0; i < int(fe.b.ParamCount); i++ {
		loc := fe.sig.pLocs[i]
		if fe.locals[i+1].size == 0 || loc.slot.Kind != abi.Indirect || loc.byval || !loc.partInReg[0] {
			continue
		}
		ptrTmp[i] = fe.allocTemp(8, 8)
		a.movStore(8, RBP, -ptrTmp[i], loc.gpRegs[0])
	}
	fe.homeDirectParams(callerStackBase)
	for i := 0; i < int(fe.b.ParamCount); i++ {
		loc := fe.sig.pLocs[i]
		dst := fe.locals[i+1]
		if dst.size == 0 || loc.slot.Kind != abi.Indirect {
			continue
		}
		switch {
		case loc.byval:
			a.lea(RSI, RBP, callerStackBase+loc.bvOff)
		case loc.partInReg[0]:
			a.movLoad(8, RSI, RBP, -ptrTmp[i])
		default:
			a.movLoad(8, RSI, RBP, callerStackBase+loc.stkOff[0])
		}
		a.lea(RDI, RBP, -dst.off)
		fe.copyBytes(RDI, 0, RSI, 0, dst.size)
	}
}

// homeDirectParams stores every Direct argument, from its registers or the
// caller's stack, using only RAX as scratch.
func (fe *fnEmit) homeDirectParams(callerStackBase int32) {
	a := fe.a
	for i := 0; i < int(fe.b.ParamCount); i++ {
		loc := fe.sig.pLocs[i]
		dst := fe.locals[i+1]
		if dst.size == 0 || loc.slot.Kind == abi.Ignore {
			continue
		}
		switch loc.slot.Kind {
		case abi.Direct:
			r := fe.pe.reprOf(dst.t)
			if r.kind == rScalar && len(loc.slot.Parts) == 1 {
				if loc.partInReg[0] {
					if loc.isXMM[0] {
						a.movXMMStore(r.bytes == 8, RBP, -dst.off, loc.xmmReg[0])
					} else {
						a.movStore(r.bytes, RBP, -dst.off, loc.gpRegs[0])
					}
				} else {
					a.movLoad(r.bytes, RAX, RBP, callerStackBase+loc.stkOff[0])
					a.movStore(r.bytes, RBP, -dst.off, RAX)
				}
				continue
			}
			for pi := range loc.slot.Parts {
				pOff := int32(pi * 8)
				if loc.partInReg[pi] {
					if loc.isXMM[pi] {
						if loc.bytes[pi] == 4 {
							a.movXMMStore(false, RBP, -dst.off+pOff, loc.xmmReg[pi])
						} else {
							a.movXMMStore(true, RBP, -dst.off+pOff, loc.xmmReg[pi])
						}
					} else {
						a.movStore(8, RBP, -dst.off+pOff, loc.gpRegs[pi])
					}
				} else {
					a.movLoad(8, RAX, RBP, callerStackBase+loc.stkOff[pi])
					a.movStore(8, RBP, -dst.off+pOff, RAX)
				}
			}
		}
	}
}

func (fe *fnEmit) emitStmt(st *mir.Statement) error {
	switch st.Kind {
	case mir.StNop, mir.StScopeEnd, mir.StConsume:
		return nil
	case mir.StAssign:
		return fe.emitAssign(st.Place, &st.Rvalue)
	default:
		source.ICEf(fe.spanOf(st.Span), "native: unexpected statement kind %d", st.Kind)
		return nil
	}
}

func (fe *fnEmit) emitTerm(t *mir.Terminator) error {
	a := fe.a
	switch t.Kind {
	case mir.TermGoto:
		a.jmp(fe.labels[t.Target])
		return nil
	case mir.TermReturn:
		fe.emitReturn()
		return nil
	case mir.TermSwitch:
		fe.emitSwitch(t)
		return nil
	case mir.TermPanic:
		if t.Panic == types.PanicBounds && fe.pe.cfg.NoBoundsChecks {
			a.ud2()
			return nil
		}
		if t.HasMsg {
			tmp := fe.allocTemp(16, 8)
			fe.storeOperandToSlot(t.Msg, RBP, -tmp)
			fe.emitPanicCall(t.Panic, RBP, -tmp, true, false)
		} else {
			fe.emitPanicCall(t.Panic, RegNone, 0, false, false)
		}
		return nil
	case mir.TermUnreachable:
		fe.emitPanicCall(types.PanicUnreachable, RegNone, 0, false, false)
		return nil
	case mir.TermCall:
		return fe.emitCallTerm(t)
	default:
		source.ICEf(fe.spanOf(t.Span), "native: unexpected terminator kind %d", t.Kind)
		return nil
	}
}

func (fe *fnEmit) emitReturn() {
	a := fe.a
	retSlot := fe.locals[mir.ReturnLocal]
	s := fe.sig.s.Ret
	switch s.Kind {
	case abi.Ignore:
	case abi.Indirect:
		a.movLoad(8, RDI, RBP, -fe.sretOff)
		a.lea(RSI, RBP, -retSlot.off)
		fe.copyBytes(RDI, 0, RSI, 0, retSlot.size)
		a.movLoad(8, RAX, RBP, -fe.sretOff) // SysV and Win64 return sret ptr in RAX
	case abi.Direct:
		r := fe.pe.reprOf(retSlot.t)
		if r.kind == rScalar && len(s.Parts) == 1 {
			if s.Parts[0].Class == types.RegFloat {
				a.movXMMLoad(r.bytes == 8, XMM0, RBP, -retSlot.off)
			} else {
				switch s.Ext {
				case abi.SignExt:
					a.movsxLoad(r.bytes, RAX, RBP, -retSlot.off)
				default:
					a.movLoad(r.bytes, RAX, RBP, -retSlot.off)
				}
			}
			break
		}
		// Multi-part or coerced aggregate Direct return.
		gpRegs := [3]Reg{RAX, RDX, RCX}
		gpIdx, sseIdx := 0, 0
		for pi, part := range s.Parts {
			pOff := int32(pi * 8)
			if part.Class == types.RegFloat || part.Class == types.RegVector {
				a.movXMMLoad(part.Bytes == 8, XMM(sseIdx), RBP, -retSlot.off+pOff)
				sseIdx++
			} else {
				w := int(part.Bytes)
				if w != 1 && w != 2 && w != 4 {
					w = 8
				}
				a.movLoad(w, gpRegs[gpIdx], RBP, -retSlot.off+pOff)
				gpIdx++
			}
		}
	}
	if fe.win {
		a.movLoad(8, RDI, RBP, -8)
		a.movLoad(8, RSI, RBP, -16)
	}
	a.leave()
	a.ret()
}

func (fe *fnEmit) emitSwitch(t *mir.Terminator) {
	a := fe.a
	onT := fe.operandType(t.On)
	r := fe.pe.reprOf(onT)
	fe.loadScalarOperand(t.On, RAX)
	bits := r.bytes * 8
	cases := fe.b.Cases[t.Cases.Start:t.Cases.End()]
	for _, c := range cases {
		val := c.Value
		if bits < 64 {
			mask := (uint64(1) << bits) - 1
			val &= mask
		}
		if bits == 64 && (int64(val) < -0x80000000 || int64(val) > 0x7FFFFFFF) {
			a.movImm64(RCX, val)
			a.cmpRR(64, RAX, RCX)
		} else {
			a.cmpImm(bits, RAX, int32(val))
		}
		a.jcc(CCE, fe.labels[c.Target])
	}
	if t.Default != mir.NoBlock {
		a.jmp(fe.labels[t.Default])
		return
	}
	a.ud2()
}

func (fe *fnEmit) emitCallTerm(t *mir.Terminator) error {
	g := fe.pe
	args := fe.b.Args[t.Args.Start:t.Args.End()]
	destT := fe.b.PlaceType(t.Dest)
	switch t.Callee.Kind {
	case mir.CallDirect:
		it := g.items.Get(t.Callee.Fn.Item)
		key := it.Key.String()
		if fd, ok := it.Decl.(*types.FuncDecl); ok && fd.Intrinsic && !supportBodies[key] {
			return fe.emitIntrinsicCall(key, t, args)
		}
		cargs, _ := g.calleeArgs(fe.b, t)
		fi := g.funcIndex(t.Callee.Fn.Item, cargs)
		cf := &g.unit.Funcs[fi]
		g.markExtern(cf.Symbol)
		ns := g.funcSigOf(fi)
		fe.invokeCall(ns, cf.Symbol, false, RegNone, args, t, destT)
		return nil
	case mir.CallValue:
		fvOff := fe.allocTemp(8, 8)
		fe.loadScalarOperand(t.Callee.Value, RAX)
		fe.a.movStore(8, RBP, -fvOff, RAX)
		ft := g.tt.Get(fe.operandType(t.Callee.Value))
		params := make([]types.TypeID, len(ft.Fn.Params))
		for i, p := range ft.Fn.Params {
			params[i] = p.Type
		}
		ns := g.lowerSig(params, len(params), false, g.tt.ReturnType(ft.Fn.Result, ft.Fn.Errors))
		fe.invokeCall(ns, "", true, RBP, args, t, destT, -fvOff)
		return nil
	}
	return nil
}

func (fe *fnEmit) invokeCall(ns *nativeSig, sym string, indirect bool, fnSlotBase Reg, args []mir.Arg, t *mir.Terminator, destT types.TypeID, fnSlotDisp ...int32) {
	a, g := fe.a, fe.pe
	fe.needOut(ns.outSize)

	// Stage every argument into a stack temporary/home first so register loading
	// cannot clobber any address or later argument evaluation.
	argTmp := make([]int32, len(args))
	for i, arg := range args {
		sl := ns.s.Params[i]
		if sl.Kind == abi.Ignore {
			continue
		}
		sz := max(sl.Size, 8)
		off := fe.allocTemp(sz, max(sl.Align, 8))
		argTmp[i] = off
		fe.storeOperandToSlot(arg.Operand, RBP, -off)
	}

	// Prepare sret destination (either direct Dest or scratch for HasErr / discarded result).
	var errResOff int32
	var sretTargetOff int32
	sretToDest := false
	if t.HasErr {
		rsz, ral := g.sizeAlign(ns.result)
		errResOff = fe.allocTemp(max(rsz, 24), max(ral, 8))
		sretTargetOff = errResOff
	} else if ns.sret {
		dr := g.reprOf(destT)
		if dr.kind != rZero && !placeHasDerefOrIndex(fe.b, t.Dest) && t.Dest.Proj.Len == 0 {
			sretToDest = true
			sretTargetOff = fe.locals[t.Dest.Local].off
		} else {
			rsz, ral := g.sizeAlign(ns.result)
			sretTargetOff = fe.allocTemp(max(rsz, 8), max(ral, 8))
			errResOff = sretTargetOff
		}
	}

	// Copy stack/byval arguments into [rsp + stkOff] first.
	for i, loc := range ns.pLocs {
		switch loc.slot.Kind {
		case abi.Ignore:
		case abi.Indirect:
			if loc.byval {
				a.lea(RDI, RSP, loc.bvOff)
				a.lea(RSI, RBP, -argTmp[i])
				fe.copyBytes(RDI, 0, RSI, 0, loc.slot.Size)
			} else if !loc.partInReg[0] {
				a.lea(RAX, RBP, -argTmp[i])
				a.movStore(8, RSP, loc.stkOff[0], RAX)
			}
		case abi.Direct:
			for pi := range loc.slot.Parts {
				if !loc.partInReg[pi] {
					a.movLoad(8, RAX, RBP, -argTmp[i]+int32(pi*8))
					a.movStore(8, RSP, loc.stkOff[pi], RAX)
				}
			}
		}
	}

	// Load register arguments last before the call.
	var sseUsed uint64
	if ns.sret {
		a.lea(ns.sretReg, RBP, -sretTargetOff)
	}
	for i, loc := range ns.pLocs {
		if loc.slot.Kind == abi.Ignore {
			continue
		}
		if loc.slot.Kind == abi.Indirect {
			if loc.partInReg[0] {
				a.lea(loc.gpRegs[0], RBP, -argTmp[i])
			}
			continue
		}
		for pi, part := range loc.slot.Parts {
			if !loc.partInReg[pi] {
				continue
			}
			pOff := int32(pi * 8)
			if loc.isXMM[pi] {
				sseUsed++
				a.movXMMLoad(part.Bytes == 8, loc.xmmReg[pi], RBP, -argTmp[i]+pOff)
				if fe.win && ns.s.Variadic {
					// Win64 variadic floats travel in both XMM and GP shadow reg.
					a.movLoad(8, winGPRegs[int(loc.xmmReg[pi])], RBP, -argTmp[i]+pOff)
				}
			} else {
				w := int(part.Bytes)
				if w != 1 && w != 2 && w != 4 {
					w = 8
				}
				switch loc.slot.Ext {
				case abi.SignExt:
					a.movsxLoad(w, loc.gpRegs[pi], RBP, -argTmp[i]+pOff)
				default:
					a.movLoad(w, loc.gpRegs[pi], RBP, -argTmp[i]+pOff)
				}
			}
		}
	}
	if !fe.win && ns.s.Variadic {
		a.movImm64(RAX, min(sseUsed, 8))
	}

	if indirect {
		a.movLoad(8, R11, fnSlotBase, fnSlotDisp[0])
		a.callReg(R11)
	} else {
		a.callSym(sym)
	}

	// Handle return value and branching.
	if ns.result == types.Never {
		a.ud2()
		return
	}
	if !t.HasErr {
		if ns.sret {
			if !sretToDest && g.reprOf(destT).kind != rZero {
				fe.placeAddrReg(t.Dest, RDI)
				a.lea(RSI, RBP, -sretTargetOff)
				fe.copyBytes(RDI, 0, RSI, 0, g.reprOf(destT).size)
			}
		} else if ns.s.Ret.Kind == abi.Direct && g.reprOf(destT).kind != rZero {
			fe.storeDirectReturn(ns.s.Ret, t.Dest, destT)
		}
		a.jmp(fe.labels[t.Target])
		return
	}

	// Fallible call: materialize E!T into errResOff, branch on tag == 0 vs != 0.
	if !ns.sret && ns.s.Ret.Kind == abi.Direct {
		fe.spillDirectReturn(ns.s.Ret, RBP, -errResOff)
	}
	l := g.layout(ns.result)
	a.movLoad(4, RAX, RBP, -errResOff+int32(l.Tag.Offset))
	errLbl := a.newLabel()
	a.testRR(32, RAX, RAX)
	a.jcc(CCNE, errLbl)

	if g.reprOf(destT).kind != rZero {
		okFields := l.Variants[0].Fields
		if len(okFields) == 1 {
			fe.placeAddrReg(t.Dest, RDI)
			a.lea(RSI, RBP, -errResOff+int32(okFields[0].Offset))
			fe.copyBytes(RDI, 0, RSI, 0, g.reprOf(destT).size)
		}
	}
	a.jmp(fe.labels[t.Target])

	a.bind(errLbl)
	eSlot := fe.locals[t.Err.Error]
	if eSlot.size > 0 {
		a.lea(RDI, RBP, -eSlot.off)
		a.lea(RSI, RBP, -errResOff)
		fe.copyBytes(RDI, 0, RSI, 0, min(l.Shape.Size, eSlot.size))
	}
	a.jmp(fe.labels[t.Err.Block])
}

func (fe *fnEmit) spillDirectReturn(sl abi.Slot, base Reg, disp int32) {
	a := fe.a
	gpRegs := [3]Reg{RAX, RDX, RCX}
	gpIdx, sseIdx := 0, 0
	for pi, part := range sl.Parts {
		off := disp + int32(pi*8)
		if part.Class == types.RegFloat || part.Class == types.RegVector {
			a.movXMMStore(part.Bytes == 8, base, off, XMM(sseIdx))
			sseIdx++
		} else {
			a.movStore(8, base, off, gpRegs[gpIdx])
			gpIdx++
		}
	}
}

func (fe *fnEmit) storeDirectReturn(sl abi.Slot, dest mir.Place, destT types.TypeID) {
	r := fe.pe.reprOf(destT)
	if r.kind == rScalar && len(sl.Parts) == 1 {
		fe.placeAddrReg(dest, RDI)
		if sl.Parts[0].Class == types.RegFloat {
			fe.a.movXMMStore(r.bytes == 8, RDI, 0, XMM0)
		} else {
			fe.a.movStore(r.bytes, RDI, 0, RAX)
		}
		return
	}
	tmp := fe.allocTemp(max(r.size, uint64(len(sl.Parts)*8)), max(r.align, 8))
	fe.spillDirectReturn(sl, RBP, -tmp)
	fe.placeAddrReg(dest, RDI)
	fe.a.lea(RSI, RBP, -tmp)
	fe.copyBytes(RDI, 0, RSI, 0, r.size)
}

func placeHasDerefOrIndex(b *mir.Body, p mir.Place) bool {
	for _, st := range b.Proj(p) {
		if st.Kind == mir.ProjDeref || st.Kind == mir.ProjIndex {
			return true
		}
	}
	return false
}

func (fe *fnEmit) spanOf(id mir.SpanID) source.Span {
	if int(id) < len(fe.b.Spans) {
		return fe.b.Spans[id]
	}
	return source.Span{}
}
