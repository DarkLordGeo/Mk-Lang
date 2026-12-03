// Why: standard library intrinsics (std.raw.*, std.core.str, std.mem.*,
// std.math.*, std.rt.*, std.dl.Present) must lower inline identically to
// LLVM codegen when a pack compiles directly via the native x86-64 backend.
//
// What: supportedIntrinsic predicate and fnEmit.emitIntrinsicCall covering
// pointer/memory/slice/bit/float/atomic/overflow/metadata intrinsics.
//
// How: mirrors codegen's exact intrinsic semantics in direct x86-64 sequences
// or calls to linked runtime helpers (memcpy, memmove, memset, memcmp,
// MkLazyPresent), branching to the call terminator's continuation target.

package native

import (
	"mk/internal/mir"
	"mk/internal/source"
	"mk/internal/types"
)

func supportedIntrinsic(key string) bool {
	switch key {
	case "std.raw.Of", "std.raw.OfMut", "std.raw.PtrCast", "std.raw.FromAddr",
		"std.raw.Addr", "std.raw.Null", "std.raw.IsNull", "std.raw.Same", "std.raw.Offset",
		"std.raw.Read", "std.raw.ReadUnaligned", "std.raw.Write", "std.raw.WriteUnaligned",
		"std.raw.Copy", "std.raw.Move", "std.raw.Fill", "std.raw.Compare", "std.raw.Forget",
		"std.raw.Slice", "std.raw.SliceMut", "std.raw.Str", "std.raw.Data", "std.raw.DataMut", "std.raw.StrData",
		"std.raw.FnFromAddr", "std.raw.Fail", "std.raw.Fence", "std.raw.FenceOrd",
		"std.raw.Ctz64", "std.raw.Clz64", "std.raw.RotL64", "std.raw.Mul128",
		"std.raw.F64Bits", "std.raw.F64From", "std.raw.F32Bits", "std.raw.F32From", "std.raw.SqrtF64",
		"std.raw.Select", "std.raw.IsLinear", "std.raw.AtomicCopy", "std.raw.AtomicFill",
		"std.raw.Atomic:New", "std.raw.Atomic:Load", "std.raw.Atomic:LoadOrd",
		"std.raw.Atomic:Store", "std.raw.Atomic:StoreOrd",
		"std.raw.Atomic:Add", "std.raw.Atomic:AddOrd", "std.raw.Atomic:SubOrd",
		"std.raw.Atomic:AndOrd", "std.raw.Atomic:Swap", "std.raw.Atomic:SwapOrd",
		"std.raw.Atomic:Cas", "std.raw.Atomic:CasOrd",
		"std.core.str:Len", "std.core.str:AsBytes", "std.core.Slice:Len",
		"std.mem.OffsetOf", "std.mem.Prefetch", "std.mem.Zeroed", "std.mem.AsBytes", "std.mem.SliceAsBytes",
		"std.math.AddOverflow", "std.math.SubOverflow", "std.math.MulOverflow",
		"std.math.MulWide", "std.math.AddCarry", "std.math.SubBorrow",
		"std.runtime.Cold", "std.runtime.Likely", "std.runtime.Unlikely", "std.runtime.Cycles",
		"std.atomic.Pause",
		"std.rt.FramePointers", "std.rt.FramePointer", "std.rt.UsesTasks",
		"std.rt.ProfileTable", "std.rt.ProfileVPTable", "std.rt.ProfileVPTargets",
		"std.dl.Present", "std.sys.LazyPresent":
		return true
	}
	return false
}

func (fe *fnEmit) emitIntrinsicCall(key string, t *mir.Terminator, args []mir.Arg) error {
	a, g := fe.a, fe.pe
	destT := fe.b.PlaceType(t.Dest)
	dr := g.reprOf(destT)

	retScalar := func(reg Reg) {
		if dr.kind != rZero {
			fe.placeAddrReg(t.Dest, RDI)
			if dr.class == sFloat {
				a.movXMMStore(dr.bytes == 8, RDI, 0, XMM0)
			} else {
				a.movStore(dr.bytes, RDI, 0, reg)
			}
		}
		a.jmp(fe.labels[t.Target])
	}
	retSliceWords := func(pReg, nReg Reg) {
		fe.placeAddrReg(t.Dest, RDI)
		a.movStore(8, RDI, 0, pReg)
		a.movStore(8, RDI, 8, nReg)
		a.jmp(fe.labels[t.Target])
	}
	callC3 := func(sym string, arg0, arg1, arg2 Reg) {
		g.markExtern(sym)
		if fe.win {
			fe.needOut(32)
			a.movRR(RCX, arg0)
			a.movRR(RDX, arg1)
			a.movRR(R8, arg2)
		} else {
			fe.needOut(0)
			a.movRR(RDI, arg0)
			a.movRR(RSI, arg1)
			a.movRR(RDX, arg2)
		}
		a.callSym(sym)
	}

	if _, ok := scopeEntries[key]; ok {
		fe.emitScopeIntrinsic(key, t, args)
		return nil
	}
	switch key {
	case "std.raw.Of", "std.raw.OfMut", "std.raw.PtrCast", "std.raw.FromAddr", "std.raw.Addr", "std.raw.FnFromAddr":
		fe.loadScalarOperand(args[0].Operand, RAX)
		retScalar(RAX)
		return nil

	case "std.raw.Null":
		a.xorRR32(RAX, RAX)
		retScalar(RAX)
		return nil

	case "std.raw.IsNull":
		fe.loadScalarOperand(args[0].Operand, RAX)
		a.testRR(64, RAX, RAX)
		a.setcc(CCE, RAX)
		a.extZ(8, RAX, RAX)
		retScalar(RAX)
		return nil

	case "std.raw.Same":
		bTmp := fe.allocTemp(8, 8)
		fe.storeOperandToSlot(args[1].Operand, RBP, -bTmp)
		fe.loadScalarOperand(args[0].Operand, RAX)
		a.movLoad(8, RCX, RBP, -bTmp)
		a.cmpRR(64, RAX, RCX)
		a.setcc(CCE, RAX)
		a.extZ(8, RAX, RAX)
		retScalar(RAX)
		return nil

	case "std.raw.Offset":
		bTmp := fe.allocTemp(8, 8)
		fe.storeOperandToSlot(args[1].Operand, RBP, -bTmp)
		fe.loadScalarOperand(args[0].Operand, RAX)
		a.movLoad(8, RCX, RBP, -bTmp)
		es, _ := g.sizeAlign(g.tt.Get(fe.operandType(args[0].Operand)).Elem)
		a.movImm64(RDX, es)
		a.imulRR(64, RCX, RDX)
		a.addRR(RAX, RCX)
		retScalar(RAX)
		return nil

	case "std.raw.Read", "std.raw.ReadUnaligned":
		fe.loadScalarOperand(args[0].Operand, RSI)
		if dr.kind != rZero {
			fe.placeAddrReg(t.Dest, RDI)
			fe.copyBytes(RDI, 0, RSI, 0, dr.size)
		}
		a.jmp(fe.labels[t.Target])
		return nil

	case "std.raw.Write", "std.raw.WriteUnaligned":
		sr := g.reprOf(fe.operandType(args[1].Operand))
		if sr.kind != rZero {
			tmp := fe.allocTemp(sr.size, sr.align)
			fe.storeOperandToSlot(args[1].Operand, RBP, -tmp)
			fe.loadScalarOperand(args[0].Operand, RDI)
			a.lea(RSI, RBP, -tmp)
			fe.copyBytes(RDI, 0, RSI, 0, sr.size)
		}
		a.jmp(fe.labels[t.Target])
		return nil

	case "std.raw.Copy", "std.raw.Move":
		es, _ := g.sizeAlign(g.tt.Get(fe.operandType(args[0].Operand)).Elem)
		p0 := fe.allocTemp(8, 8)
		p1 := fe.allocTemp(8, 8)
		n2 := fe.allocTemp(8, 8)
		fe.storeOperandToSlot(args[0].Operand, RBP, -p0)
		fe.storeOperandToSlot(args[1].Operand, RBP, -p1)
		fe.storeOperandToSlot(args[2].Operand, RBP, -n2)
		a.movLoad(8, R9, RBP, -n2)
		a.movImm64(R10, es)
		a.imulRR(64, R9, R10)
		a.movLoad(8, R10, RBP, -p0)
		a.movLoad(8, R11, RBP, -p1)
		fnName := "memcpy"
		if key == "std.raw.Move" {
			fnName = "memmove"
		}
		callC3(fnName, R10, R11, R9)
		a.jmp(fe.labels[t.Target])
		return nil

	case "std.raw.Fill":
		p0 := fe.allocTemp(8, 8)
		v1 := fe.allocTemp(8, 8)
		n2 := fe.allocTemp(8, 8)
		fe.storeOperandToSlot(args[0].Operand, RBP, -p0)
		fe.storeOperandToSlot(args[1].Operand, RBP, -v1)
		fe.storeOperandToSlot(args[2].Operand, RBP, -n2)
		a.movLoad(8, R10, RBP, -p0)
		a.movLoad(1, R11, RBP, -v1)
		a.movLoad(8, R9, RBP, -n2)
		callC3("memset", R10, R11, R9)
		a.jmp(fe.labels[t.Target])
		return nil

	case "std.raw.Compare":
		p0 := fe.allocTemp(8, 8)
		p1 := fe.allocTemp(8, 8)
		n2 := fe.allocTemp(8, 8)
		fe.storeOperandToSlot(args[0].Operand, RBP, -p0)
		fe.storeOperandToSlot(args[1].Operand, RBP, -p1)
		fe.storeOperandToSlot(args[2].Operand, RBP, -n2)
		a.movLoad(8, R10, RBP, -p0)
		a.movLoad(8, R11, RBP, -p1)
		a.movLoad(8, R9, RBP, -n2)
		callC3("memcmp", R10, R11, R9)
		a.extS(32, RAX, RAX)
		retScalar(RAX)
		return nil

	case "std.raw.Slice", "std.raw.SliceMut", "std.raw.Str":
		p0 := fe.allocTemp(8, 8)
		n1 := fe.allocTemp(8, 8)
		fe.storeOperandToSlot(args[0].Operand, RBP, -p0)
		fe.storeOperandToSlot(args[1].Operand, RBP, -n1)
		a.movLoad(8, RAX, RBP, -p0)
		a.movLoad(8, RCX, RBP, -n1)
		retSliceWords(RAX, RCX)
		return nil

	case "std.raw.Data", "std.raw.DataMut", "std.raw.StrData":
		tmp := fe.allocTemp(16, 8)
		fe.storeOperandToSlot(args[0].Operand, RBP, -tmp)
		a.movLoad(8, RAX, RBP, -tmp)
		retScalar(RAX)
		return nil

	case "std.core.str:Len":
		tmp := fe.allocTemp(16, 8)
		fe.storeOperandToSlot(args[0].Operand, RBP, -tmp)
		a.movLoad(8, RAX, RBP, -tmp+8)
		retScalar(RAX)
		return nil

	case "std.core.str:AsBytes":
		tmp := fe.allocTemp(16, 8)
		fe.storeOperandToSlot(args[0].Operand, RBP, -tmp)
		a.movLoad(8, RAX, RBP, -tmp)
		a.movLoad(8, RCX, RBP, -tmp+8)
		retSliceWords(RAX, RCX)
		return nil

	case "std.core.Slice:Len":
		fe.loadScalarOperand(args[0].Operand, RSI)
		self := g.tt.Get(fe.operandType(args[0].Operand)).Elem
		if ty := g.tt.Get(self); ty.Kind == types.KArray {
			cv := g.consts.Get(ty.Len.Value)
			a.movImm64(RAX, types.LoadUint(cv.Bytes, len(cv.Bytes)))
		} else {
			a.movLoad(8, RAX, RSI, 8)
		}
		retScalar(RAX)
		return nil

	case "std.raw.Forget", "std.mem.Prefetch", "std.runtime.Cold":
		a.jmp(fe.labels[t.Target])
		return nil

	case "std.rt.FramePointers":
		v := uint64(0)
		if g.cfg.FramePointers {
			v = 1
		}
		a.movImm64(RAX, v)
		retScalar(RAX)
		return nil

	case "std.rt.FramePointer":
		a.movRR(RAX, RBP)
		retScalar(RAX)
		return nil

	case "std.rt.UsesTasks":
		a.movImm64(RAX, 1)
		retScalar(RAX)
		return nil

	case "std.rt.ProfileTable", "std.rt.ProfileVPTable", "std.rt.ProfileVPTargets":
		a.movImm64(RAX, 8)
		a.xorRR32(RCX, RCX)
		retSliceWords(RAX, RCX)
		return nil

	case "std.raw.IsLinear":
		ga := fe.b.GenericArgs[t.Callee.Fn.Args.Start]
		v := uint64(0)
		if g.env.Facts(ga.Type).Kind == types.Linear {
			v = 1
		}
		a.movImm64(RAX, v)
		retScalar(RAX)
		return nil

	case "std.raw.Fail":
		tmpMsg := fe.allocTemp(16, 8)
		fe.storeOperandToSlot(args[1].Operand, RBP, -tmpMsg)
		fe.loadScalarOperand(args[0].Operand, RAX)
		fe.emitPanicCallCodeInRAX(RBP, -tmpMsg, true)
		return nil

	case "std.raw.Fence", "std.raw.FenceOrd":
		a.mfence()
		a.jmp(fe.labels[t.Target])
		return nil

	case "std.atomic.Pause":
		a.pause()
		a.jmp(fe.labels[t.Target])
		return nil

	case "std.runtime.Cycles":
		// rdtsc -> (rdx << 32) | eax
		a.u8(0x0F)
		a.u8(0x31)
		a.shiftImm(64, 4, RDX, 32)
		a.orRR(RAX, RDX)
		retScalar(RAX)
		return nil

	case "std.runtime.Likely", "std.runtime.Unlikely":
		fe.loadScalarOperand(args[0].Operand, RAX)
		retScalar(RAX)
		return nil

	case "std.raw.F64Bits", "std.raw.F32Bits":
		fe.loadScalarOperand(args[0].Operand, RAX)
		a.movGPFromXMM(key == "std.raw.F64Bits", RAX, XMM0)
		retScalar(RAX)
		return nil

	case "std.raw.F64From", "std.raw.F32From":
		fe.loadScalarOperand(args[0].Operand, RAX)
		a.movXMMFromGP(key == "std.raw.F64From", XMM0, RAX)
		retScalar(RAX)
		return nil

	case "std.raw.SqrtF64":
		fe.loadScalarOperand(args[0].Operand, RAX)
		a.sseBin(true, 0x51, XMM0, XMM0)
		retScalar(RAX)
		return nil

	case "std.raw.Ctz64":
		fe.loadScalarOperand(args[0].Operand, RCX)
		a.bsf64(RAX, RCX)
		a.movImm64(RDX, 64)
		a.cmov(CCE, RAX, RDX)
		retScalar(RAX)
		return nil

	case "std.raw.Clz64":
		fe.loadScalarOperand(args[0].Operand, RCX)
		a.testRR(64, RCX, RCX)
		zLbl, done := a.newLabel(), a.newLabel()
		a.jcc(CCE, zLbl)
		a.bsr64(RAX, RCX)
		a.movImm64(RDX, 63)
		a.subRR(RDX, RAX)
		a.movRR(RAX, RDX)
		a.jmp(done)
		a.bind(zLbl)
		a.movImm64(RAX, 64)
		a.bind(done)
		retScalar(RAX)
		return nil

	case "std.raw.RotL64":
		bTmp := fe.allocTemp(8, 8)
		fe.storeOperandToSlot(args[1].Operand, RBP, -bTmp)
		fe.loadScalarOperand(args[0].Operand, RAX)
		a.movLoad(8, RCX, RBP, -bTmp)
		a.shiftCL(64, 0, RAX) // rol rax, cl
		retScalar(RAX)
		return nil

	case "std.raw.Mul128", "std.math.MulWide":
		bTmp := fe.allocTemp(8, 8)
		fe.storeOperandToSlot(args[1].Operand, RBP, -bTmp)
		fe.loadScalarOperand(args[0].Operand, RAX)
		a.movLoad(8, RCX, RBP, -bTmp)
		a.mul1(64, false, RCX) // RDX:RAX = hi:lo
		fe.storeRecordFields(t.Dest, []recordFieldVal{
			{name: "hi", reg: RDX, bytes: 8},
			{name: "lo", reg: RAX, bytes: 8},
		})
		a.jmp(fe.labels[t.Target])
		return nil

	case "std.raw.Select":
		// Select(cond, a, b): return a if cond else b (works for both scalar and aggregate).
		sr := g.reprOf(destT)
		cTmp := fe.allocTemp(8, 8)
		fe.storeOperandToSlot(args[0].Operand, RBP, -cTmp)
		if sr.kind == rZero {
			a.jmp(fe.labels[t.Target])
			return nil
		}
		aTmp := fe.allocTemp(sr.size, sr.align)
		bTmp := fe.allocTemp(sr.size, sr.align)
		fe.storeOperandToSlot(args[1].Operand, RBP, -aTmp)
		fe.storeOperandToSlot(args[2].Operand, RBP, -bTmp)
		a.movLoad(1, RAX, RBP, -cTmp)
		a.testRR(8, RAX, RAX)
		useB, done := a.newLabel(), a.newLabel()
		a.jcc(CCE, useB)
		fe.placeAddrReg(t.Dest, RDI)
		a.lea(RSI, RBP, -aTmp)
		fe.copyBytes(RDI, 0, RSI, 0, sr.size)
		a.jmp(done)
		a.bind(useB)
		fe.placeAddrReg(t.Dest, RDI)
		a.lea(RSI, RBP, -bTmp)
		fe.copyBytes(RDI, 0, RSI, 0, sr.size)
		a.bind(done)
		a.jmp(fe.labels[t.Target])
		return nil

	case "std.mem.OffsetOf":
		return fe.emitOffsetOf(t, args)

	case "std.mem.Zeroed":
		if dr.kind != rZero {
			fe.placeAddrReg(t.Dest, RDI)
			fe.zeroBytes(RDI, 0, dr.size)
		}
		a.jmp(fe.labels[t.Target])
		return nil

	case "std.mem.AsBytes":
		fe.loadScalarOperand(args[0].Operand, RAX)
		sz, _ := g.sizeAlign(g.tt.Get(fe.operandType(args[0].Operand)).Elem)
		a.movImm64(RCX, sz)
		retSliceWords(RAX, RCX)
		return nil

	case "std.mem.SliceAsBytes":
		tmp := fe.allocTemp(16, 8)
		fe.storeOperandToSlot(args[0].Operand, RBP, -tmp)
		a.movLoad(8, RAX, RBP, -tmp)
		a.movLoad(8, RCX, RBP, -tmp+8)
		es, _ := g.sizeAlign(g.tt.Get(fe.operandType(args[0].Operand)).Elem)
		a.movImm64(RDX, es)
		a.imulRR(64, RCX, RDX)
		retSliceWords(RAX, RCX)
		return nil

	case "std.math.AddOverflow", "std.math.SubOverflow", "std.math.MulOverflow":
		return fe.emitOverflowIntrinsic(key, t, args)

	case "std.math.AddCarry", "std.math.SubBorrow":
		return fe.emitCarryIntrinsic(key == "std.math.AddCarry", t, args)

	case "std.raw.Atomic:New", "std.raw.Atomic:Load", "std.raw.Atomic:LoadOrd",
		"std.raw.Atomic:Store", "std.raw.Atomic:StoreOrd",
		"std.raw.Atomic:Add", "std.raw.Atomic:AddOrd", "std.raw.Atomic:SubOrd",
		"std.raw.Atomic:AndOrd", "std.raw.Atomic:Swap", "std.raw.Atomic:SwapOrd",
		"std.raw.Atomic:Cas", "std.raw.Atomic:CasOrd":
		return fe.emitAtomicIntrinsic(key, t, args)

	case "std.raw.AtomicCopy", "std.raw.AtomicFill":
		return fe.emitAtomicBulk(key == "std.raw.AtomicCopy", t, args)

	case "std.dl.Present", "std.sys.LazyPresent":
		return fe.emitPresent(t)
	}
	source.ICEf(fe.spanOf(t.Span), "native: unhandled intrinsic %s", key)
	return nil
}

func (fe *fnEmit) emitOffsetOf(t *mir.Terminator, args []mir.Arg) error {
	g := fe.pe
	ga := fe.b.GenericArgs[t.Callee.Fn.Args.Start]
	cv := g.consts.Get(args[0].Operand.Const)
	name := ""
	if len(cv.Bytes) >= 16 && len(cv.Relocs) == 1 && cv.Relocs[0].Kind == types.RelocData {
		n := types.LoadUint(cv.Bytes[8:], 8)
		data := g.consts.Get(cv.Relocs[0].Data).Bytes
		if n > 0 && uint64(len(data)) >= n {
			name = string(data[:n])
		}
	}
	names := g.fieldNames(ga.Type)
	l := g.layout(ga.Type)
	off := uint64(0)
	for i, fnName := range names {
		if fnName == name && i < len(l.Fields) {
			off = l.Fields[i].Offset
			break
		}
	}
	fe.a.movImm64(RAX, off)
	fe.placeAddrReg(t.Dest, RDI)
	fe.a.movStore(8, RDI, 0, RAX)
	fe.a.jmp(fe.labels[t.Target])
	return nil
}

func (fe *fnEmit) emitOverflowIntrinsic(key string, t *mir.Terminator, args []mir.Arg) error {
	a, g := fe.a, fe.pe
	opT := fe.operandType(args[0].Operand)
	r := g.reprOf(opT)
	bits := r.bytes * 8
	bTmp := fe.allocTemp(8, 8)
	fe.storeOperandToSlot(args[1].Operand, RBP, -bTmp)
	fe.loadScalarOperand(args[0].Operand, RAX)
	a.movLoad(r.bytes, RCX, RBP, -bTmp)
	switch key {
	case "std.math.AddOverflow":
		a.aluRR(bits, 0x01, RAX, RCX)
	case "std.math.SubOverflow":
		a.aluRR(bits, 0x29, RAX, RCX)
	case "std.math.MulOverflow":
		a.mul1(bits, r.signed, RCX)
	}
	a.setcc(overflowCC(r.signed), RDX)
	fe.storeRecordFields(t.Dest, []recordFieldVal{
		{name: "value", reg: RAX, bytes: r.bytes},
		{name: "overflow", reg: RDX, bytes: 1},
	})
	a.jmp(fe.labels[t.Target])
	return nil
}

func (fe *fnEmit) emitCarryIntrinsic(isAdd bool, t *mir.Terminator, args []mir.Arg) error {
	a := fe.a
	a0 := fe.allocTemp(8, 8)
	a1 := fe.allocTemp(8, 8)
	a2 := fe.allocTemp(8, 8)
	fe.storeOperandToSlot(args[0].Operand, RBP, -a0)
	fe.storeOperandToSlot(args[1].Operand, RBP, -a1)
	fe.storeOperandToSlot(args[2].Operand, RBP, -a2)
	a.movLoad(8, RAX, RBP, -a0)
	a.movLoad(8, RCX, RBP, -a1)
	a.movLoad(8, RDX, RBP, -a2)
	if isAdd {
		a.aluRR(64, 0x01, RAX, RCX)
		a.setcc(CCB, R8)
		a.aluRR(64, 0x01, RAX, RDX)
		a.setcc(CCB, R9)
		a.aluRR(8, 0x09, R8, R9)
	} else {
		a.aluRR(64, 0x29, RAX, RCX)
		a.setcc(CCB, R8)
		a.aluRR(64, 0x29, RAX, RDX)
		a.setcc(CCB, R9)
		a.aluRR(8, 0x09, R8, R9)
	}
	a.extZ(8, R8, R8)
	valName, flagName := "sum", "carry"
	if !isAdd {
		valName, flagName = "diff", "borrow"
	}
	fe.storeRecordFields(t.Dest, []recordFieldVal{
		{name: valName, reg: RAX, bytes: 8},
		{name: flagName, reg: R8, bytes: 8},
	})
	a.jmp(fe.labels[t.Target])
	return nil
}

type recordFieldVal struct {
	name  string
	reg   Reg
	bytes int
}

func (fe *fnEmit) storeRecordFields(dest mir.Place, vals []recordFieldVal) {
	a, g := fe.a, fe.pe
	destT := fe.b.PlaceType(dest)
	fs := g.layout(destT).Fields
	names := g.fieldNames(destT)
	fe.placeAddrReg(dest, RDI)
	for i, name := range names {
		if i >= len(fs) {
			break
		}
		for _, v := range vals {
			if v.name == name {
				a.movStore(v.bytes, RDI, int32(fs[i].Offset), v.reg)
				break
			}
		}
	}
}

func (fe *fnEmit) emitAtomicIntrinsic(key string, t *mir.Terminator, args []mir.Arg) error {
	a, g := fe.a, fe.pe
	if key == "std.raw.Atomic:New" {
		sr := g.reprOf(fe.operandType(args[0].Operand))
		fe.loadScalarOperand(args[0].Operand, RAX)
		fe.placeAddrReg(t.Dest, RDI)
		a.movStore(sr.bytes, RDI, 0, RAX)
		a.jmp(fe.labels[t.Target])
		return nil
	}
	destT := fe.b.PlaceType(t.Dest)
	var valT types.TypeID
	if key == "std.raw.Atomic:Load" || key == "std.raw.Atomic:LoadOrd" {
		valT = destT
	} else {
		valT = fe.operandType(args[1].Operand)
	}
	r := g.reprOf(valT)
	bytes := r.bytes
	if key == "std.raw.Atomic:Load" || key == "std.raw.Atomic:LoadOrd" {
		fe.loadScalarOperand(args[0].Operand, RSI)
		a.movLoad(bytes, RAX, RSI, 0)
		fe.placeAddrReg(t.Dest, RDI)
		a.movStore(bytes, RDI, 0, RAX)
		a.jmp(fe.labels[t.Target])
		return nil
	}
	if key == "std.raw.Atomic:Store" || key == "std.raw.Atomic:StoreOrd" {
		vTmp := fe.allocTemp(8, 8)
		fe.storeOperandToSlot(args[1].Operand, RBP, -vTmp)
		fe.loadScalarOperand(args[0].Operand, RDI)
		a.movLoad(bytes, RAX, RBP, -vTmp)
		a.xchgMem(bytes, RDI, 0, RAX)
		a.jmp(fe.labels[t.Target])
		return nil
	}
	if key == "std.raw.Atomic:Cas" || key == "std.raw.Atomic:CasOrd" {
		exp := fe.allocTemp(8, 8)
		des := fe.allocTemp(8, 8)
		fe.storeOperandToSlot(args[1].Operand, RBP, -exp)
		fe.storeOperandToSlot(args[2].Operand, RBP, -des)
		fe.loadScalarOperand(args[0].Operand, RDI)
		a.movLoad(bytes, RAX, RBP, -exp)
		a.movLoad(bytes, RCX, RBP, -des)
		a.lockCmpxchgMem(bytes, RDI, 0, RCX)
		a.setcc(CCE, RDX)
		if key == "std.raw.Atomic:Cas" {
			fe.placeAddrReg(t.Dest, RDI)
			a.movStore(1, RDI, 0, RDX)
		} else {
			fe.storeRecordFields(t.Dest, []recordFieldVal{
				{name: "ok", reg: RDX, bytes: 1},
				{name: "value", reg: RAX, bytes: bytes},
			})
		}
		a.jmp(fe.labels[t.Target])
		return nil
	}
	// Add, Sub, And, Swap
	vTmp := fe.allocTemp(8, 8)
	fe.storeOperandToSlot(args[1].Operand, RBP, -vTmp)
	fe.loadScalarOperand(args[0].Operand, RDI)
	a.movLoad(bytes, RAX, RBP, -vTmp)
	switch key {
	case "std.raw.Atomic:Add", "std.raw.Atomic:AddOrd":
		a.lockXaddMem(bytes, RDI, 0, RAX)
	case "std.raw.Atomic:SubOrd":
		a.negR(bytes*8, RAX)
		a.lockXaddMem(bytes, RDI, 0, RAX)
	case "std.raw.Atomic:Swap", "std.raw.Atomic:SwapOrd":
		a.xchgMem(bytes, RDI, 0, RAX)
	case "std.raw.Atomic:AndOrd":
		// lock cmpxchg loop returning old value in RAX
		loop := a.newLabel()
		a.movLoad(bytes, RAX, RDI, 0)
		a.bind(loop)
		a.movRR(RDX, RAX)
		a.movLoad(bytes, RCX, RBP, -vTmp)
		a.andRR(RDX, RCX)
		a.lockCmpxchgMem(bytes, RDI, 0, RDX)
		a.jcc(CCNE, loop)
	}
	fe.placeAddrReg(t.Dest, RDI)
	a.movStore(bytes, RDI, 0, RAX)
	a.jmp(fe.labels[t.Target])
	return nil
}

func (fe *fnEmit) emitAtomicBulk(isCopy bool, t *mir.Terminator, args []mir.Arg) error {
	a, g := fe.a, fe.pe
	p0 := fe.allocTemp(8, 8)
	p1 := fe.allocTemp(8, 8)
	n2 := fe.allocTemp(8, 8)
	fe.storeOperandToSlot(args[0].Operand, RBP, -p0)
	fe.storeOperandToSlot(args[1].Operand, RBP, -p1)
	fe.storeOperandToSlot(args[2].Operand, RBP, -n2)
	et := g.tt.Get(fe.operandType(args[0].Operand)).Elem
	es, _ := g.sizeAlign(et)
	eb := int(es)
	a.movLoad(8, R8, RBP, -n2) // count
	a.testRR(64, R8, R8)
	done := a.newLabel()
	a.jcc(CCLE, done)
	a.movLoad(8, RDI, RBP, -p0) // dst
	if isCopy {
		a.movLoad(8, RSI, RBP, -p1) // src
		a.cmpRR(64, RDI, RSI)
		fwd, bwd := a.newLabel(), a.newLabel()
		a.jcc(CCBE, fwd)
		// Backward: i = count - 1 down to 0
		a.movRR(RCX, R8)
		a.bind(bwd)
		a.subImm(RCX, 1)
		a.movLoadIdx(eb, RAX, RSI, RCX, uint8(eb), 0)
		a.movStoreIdx(eb, RDI, RCX, uint8(eb), 0, RAX)
		a.testRR(64, RCX, RCX)
		a.jcc(CCNE, bwd)
		a.jmp(done)
		// Forward: i = 0 .. count
		a.bind(fwd)
		a.xorRR32(RCX, RCX)
		fwdLoop := a.newLabel()
		a.bind(fwdLoop)
		a.movLoadIdx(eb, RAX, RSI, RCX, uint8(eb), 0)
		a.movStoreIdx(eb, RDI, RCX, uint8(eb), 0, RAX)
		a.addImm(RCX, 1)
		a.cmpRR(64, RCX, R8)
		a.jcc(CCB, fwdLoop)
	} else {
		a.movLoad(eb, RAX, RBP, -p1)
		a.xorRR32(RCX, RCX)
		fillLoop := a.newLabel()
		a.bind(fillLoop)
		a.movStoreIdx(eb, RDI, RCX, uint8(eb), 0, RAX)
		a.addImm(RCX, 1)
		a.cmpRR(64, RCX, R8)
		a.jcc(CCB, fillLoop)
	}
	a.bind(done)
	a.jmp(fe.labels[t.Target])
	return nil
}

func (fe *fnEmit) emitPresent(t *mir.Terminator) error {
	a, g := fe.a, fe.pe
	args := fe.b.Args[t.Args.Start:t.Args.End()]
	var item types.ItemID
	var gargs []types.GenericArg
	op := args[0].Operand
	switch op.Kind {
	case mir.OpCopy, mir.OpMove:
		// Find RvFnRef assignment of op.Place.Local
		for bi := range fe.b.Blocks {
			for si := range fe.b.Blocks[bi].Stmts {
				st := &fe.b.Blocks[bi].Stmts[si]
				if st.Kind == mir.StAssign && st.Place.Local == op.Place.Local && st.Rvalue.Kind == mir.RvFnRef {
					item = st.Rvalue.Fn.Item
					gargs = fe.b.GenericArgs[st.Rvalue.Fn.Args.Start:st.Rvalue.Fn.Args.End()]
				}
			}
		}
	case mir.OpConst:
		cv := g.consts.Get(op.Const)
		if len(cv.Relocs) == 1 && cv.Relocs[0].Kind == types.RelocFn {
			item = cv.Relocs[0].Fn.Item
			gargs = cv.Relocs[0].Fn.Args
		}
	}
	sym := g.unit.Funcs[g.funcIndex(item, gargs)].Symbol
	if g.cfg.Lazy[sym] {
		slot := "__mk_lazy_" + sym
		g.markExtern(slot)
		g.markExtern("MkLazyPresent")
		argReg := RDI
		if fe.win {
			fe.needOut(32)
			argReg = RCX
		}
		a.leaSym(argReg, slot, g.symRelocKind(slot), 0)
		a.callSym("MkLazyPresent")
		a.extZ(8, RAX, RAX)
	} else {
		a.movImm64(RAX, 1)
	}
	fe.placeAddrReg(t.Dest, RDI)
	a.movStore(1, RDI, 0, RAX)
	a.jmp(fe.labels[t.Target])
	return nil
}
