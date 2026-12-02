// Why: cast conversion/range checks, aggregate/repeat builders, slice bounds and
// UTF-8 boundary traps, discriminant extraction, error widening, and panic
// call emission form the aggregate and trap half of MIR function lowering.
//
// What: emitCast, convertScalar, checkedCastChecks, trapIf, emitAggregate,
// emitRepeat, emitDiscriminant, emitSlice, widenErrors, and emitPanicCall.
//
// How: scalar casts lower to SSE2/GP conversions preceded by runtime bounds
// traps, composites build in non-aliasing stack temporaries using types.Layout
// offsets, and traps call std.rt/std.panic PanicAt/PanicMsg/PanicErr with a
// static Site row before ud2.

package native

import (
	"math"
	"math/big"
	"strconv"

	"mk/internal/abi"
	"mk/internal/mir"
	"mk/internal/types"
)

func (fe *fnEmit) emitCast(dst mir.Place, dt types.TypeID, dr *repr, rv *mir.Rvalue) {
	a, g := fe.a, fe.pe
	at := fe.operandType(rv.A)
	ar := g.reprOf(at)
	if rv.Cast == mir.CastNarrow {
		return
	}
	if rv.Cast == mir.CastWidenErrors {
		fe.widenErrors(dst, dt, rv.A)
		return
	}
	fe.loadScalarOperand(rv.A, RAX)
	if rv.Cast == mir.CastChecked {
		ar = fe.checkedCastChecks(ar, dr, at)
	}
	fe.convertScalar(ar, dr)
	fe.placeAddrReg(dst, RDI)
	if dr.class == sFloat {
		a.movXMMStore(dr.bytes == 8, RDI, 0, XMM0)
	} else {
		a.movStore(dr.bytes, RDI, 0, RAX)
	}
}

func (fe *fnEmit) convertScalar(sr, dr *repr) {
	a := fe.a
	switch {
	case sr.class == sFloat && dr.class == sFloat:
		if sr.bytes == dr.bytes {
			return
		}
		if dr.bytes == 8 {
			a.cvtF32ToF64(XMM0, XMM0)
		} else {
			a.cvtF64ToF32(XMM0, XMM0)
		}
	case sr.class == sFloat:
		// Float in XMM0 -> int in RAX.
		signed := dr.signed && (dr.class == sInt || dr.class == sTag)
		if !signed && dr.bytes == 8 {
			// u64: handle values >= 2^63 cleanly.
			thresh := uint64(0x43E0000000000000) // 2^63 as f64
			if sr.bytes == 4 {
				thresh = 0x5F000000 // 2^63 as f32
			}
			a.movImm64(RCX, thresh)
			a.movXMMFromGP(sr.bytes == 8, XMM1, RCX)
			a.ucomis(sr.bytes == 8, XMM0, XMM1)
			bigLbl, done := a.newLabel(), a.newLabel()
			a.jcc(CCAE, bigLbl)
			a.cvttfp2si(sr.bytes == 8, RAX, XMM0)
			a.jmp(done)
			a.bind(bigLbl)
			a.sseBin(sr.bytes == 8, 0x5C, XMM0, XMM1)
			a.cvttfp2si(sr.bytes == 8, RAX, XMM0)
			a.movImm64(RCX, 1<<63)
			a.orRR(RAX, RCX)
			a.bind(done)
			return
		}
		a.cvttfp2si(sr.bytes == 8, RAX, XMM0)
	case dr.class == sFloat:
		signed := sr.signed && (sr.class == sInt || sr.class == sTag)
		if signed {
			a.extS(sr.bytes*8, RAX, RAX)
			a.cvtsi2fp(dr.bytes == 8, XMM0, RAX)
		} else if sr.bytes < 8 {
			a.extZ(sr.bytes*8, RAX, RAX)
			a.cvtsi2fp(dr.bytes == 8, XMM0, RAX)
		} else {
			// u64 -> float: handle top bit set cleanly.
			bigLbl, done := a.newLabel(), a.newLabel()
			a.testRR(64, RAX, RAX)
			a.jcc(CCS, bigLbl)
			a.cvtsi2fp(dr.bytes == 8, XMM0, RAX)
			a.jmp(done)
			a.bind(bigLbl)
			a.movRR(RCX, RAX)
			a.shiftImm(64, 5, RAX, 1) // shr 1
			a.aluImm(64, 4, RCX, 1)   // and 1
			a.orRR(RAX, RCX)
			a.cvtsi2fp(dr.bytes == 8, XMM0, RAX)
			a.sseBin(dr.bytes == 8, 0x58, XMM0, XMM0)
			a.bind(done)
		}
	default:
		signed := sr.signed && (sr.class == sInt || sr.class == sTag)
		if signed {
			a.extS(sr.bytes*8, RAX, RAX)
		} else {
			a.extZ(sr.bytes*8, RAX, RAX)
		}
	}
}

// checkedCastChecks emits the traps of Cast[dr] on the value of type sr in
// RAX or XMM0 and returns the repr of the value it leaves there: sr itself,
// or, for a char or enum destination, the integer it has already converted
// the value to, so the caller converts only from that integer.
func (fe *fnEmit) checkedCastChecks(sr, dr *repr, at types.TypeID) *repr {
	a := fe.a
	switch {
	case dr.class == sChar:
		u32 := &repr{kind: rScalar, class: sInt, bytes: 4, signed: false}
		fe.checkedCastChecks(sr, u32, at)
		fe.convertScalar(sr, u32)
		a.extZ(32, RAX, RAX)
		a.cmpImm(32, RAX, 0x10FFFF)
		fe.trapIf(CCA, types.PanicCast)
		a.movRR(RCX, RAX)
		a.aluImm(32, 5, RCX, 0xD800) // sub ecx, 0xD800
		a.cmpImm(32, RCX, 0x800)
		fe.trapIf(CCB, types.PanicCast)
		return u32
	case dr.class == sTag:
		tag := &repr{kind: rScalar, class: sInt, bytes: dr.bytes, signed: dr.signed}
		fe.checkedCastChecks(sr, tag, at)
		fe.convertScalar(sr, tag)
		bits := dr.bytes * 8
		mask := ^uint64(0)
		if bits < 64 {
			mask = (uint64(1) << bits) - 1
		}
		okLbl := a.newLabel()
		for _, d := range dr.discrs {
			dv := d & mask
			if bits == 64 && (int64(dv) < -0x80000000 || int64(dv) > 0x7FFFFFFF) {
				a.movImm64(RCX, dv)
				a.cmpRR(64, RAX, RCX)
			} else {
				a.cmpImm(bits, RAX, int32(dv))
			}
			a.jcc(CCE, okLbl)
		}
		fe.emitPanicCall(types.PanicCast, RegNone, 0, false, false)
		a.bind(okLbl)
		return tag
	case sr.class == sFloat && dr.class == sFloat:
		if dr.bytes < sr.bytes {
			// f64 -> f32: panic when finite value rounds to Inf (|bits| in [0x47EFFFFFF0000000, 0x7FF0000000000000)).
			a.movGPFromXMM(true, RAX, XMM0)
			a.movImm64(RCX, 0x7FFFFFFFFFFFFFFF)
			a.andRR(RAX, RCX)
			a.movImm64(RCX, 0x47EFFFFFF0000000)
			a.cmpRR(64, RAX, RCX)
			okLbl := a.newLabel()
			a.jcc(CCB, okLbl)
			a.movImm64(RCX, 0x7FF0000000000000)
			a.cmpRR(64, RAX, RCX)
			fe.trapIf(CCB, types.PanicCast)
			a.bind(okLbl)
		}
	case sr.class == sFloat:
		n := dr.bytes * 8
		signed := dr.signed && (dr.class == sInt || dr.class == sTag)
		upper := math.Ldexp(1, n)
		if signed {
			upper = math.Ldexp(1, n-1)
		}
		var loVal float64
		switch {
		case !signed:
			loVal = -1
		case sr.bytes == 8 && n <= 32 || sr.bytes == 4 && n <= 16:
			loVal = -math.Ldexp(1, n-1) - 1
		default:
			loVal = -math.Ldexp(1, n-1)
		}
		loadFC := func(x float64) {
			if sr.bytes == 4 {
				a.movImm64(RCX, uint64(math.Float32bits(float32(x))))
			} else {
				a.movImm64(RCX, math.Float64bits(x))
			}
			a.movXMMFromGP(sr.bytes == 8, XMM1, RCX)
		}
		// Upper: trap if NaN (PF) or XMM0 >= upper (AE).
		loadFC(upper)
		a.ucomis(sr.bytes == 8, XMM0, XMM1)
		fe.trapIf(CCP, types.PanicCast)
		fe.trapIf(CCAE, types.PanicCast)
		// Lower: trap if XMM0 <= loVal (or XMM0 < loVal for exact -2^(n-1)).
		loadFC(loVal)
		a.ucomis(sr.bytes == 8, XMM1, XMM0) // compare loVal with v: v <= loVal <=> loVal >= v <=> CCAE; v < loVal <=> loVal > v <=> CCA
		if !signed || sr.bytes == 8 && n <= 32 || sr.bytes == 4 && n <= 16 {
			fe.trapIf(CCAE, types.PanicCast)
		} else {
			fe.trapIf(CCA, types.PanicCast)
		}
	case dr.class == sFloat:
		// All <= 64-bit ints fit in f32/f64 range.
	default:
		sb, ss := sr.bytes*8, sr.signed && (sr.class == sInt || sr.class == sTag)
		tb, ts := dr.bytes*8, dr.signed && (dr.class == sInt || dr.class == sTag)
		bound := func(bits int, signed, hi bool) *big.Int {
			x := new(big.Int)
			switch {
			case signed && hi:
				x.Lsh(big.NewInt(1), uint(bits-1)).Sub(x, big.NewInt(1))
			case signed:
				x.Lsh(big.NewInt(1), uint(bits-1)).Neg(x)
			case hi:
				x.Lsh(big.NewInt(1), uint(bits)).Sub(x, big.NewInt(1))
			}
			return x
		}
		smax, smin := bound(sb, ss, true), bound(sb, ss, false)
		tmax, tmin := bound(tb, ts, true), bound(tb, ts, false)
		if smax.Cmp(tmax) > 0 {
			hi := tmax.Uint64()
			if sb == 64 && hi > 0x7FFFFFFF {
				a.movImm64(RCX, hi)
				a.cmpRR(sb, RAX, RCX)
			} else {
				a.cmpImm(sb, RAX, int32(hi))
			}
			if ss {
				fe.trapIf(CCG, types.PanicCast)
			} else {
				fe.trapIf(CCA, types.PanicCast)
			}
		}
		if smin.Cmp(tmin) < 0 {
			lo := tmin.Int64()
			if sb == 64 && (lo < -0x80000000 || lo > 0x7FFFFFFF) {
				a.movImm64(RCX, uint64(lo))
				a.cmpRR(64, RAX, RCX)
			} else {
				a.cmpImm(sb, RAX, int32(lo))
			}
			fe.trapIf(CCL, types.PanicCast)
		}
	}
	return sr
}

func (fe *fnEmit) trapIf(cc CC, code types.PanicCode) {
	a := fe.a
	cont := a.newLabel()
	trap := a.newLabel()
	a.jcc(cc, trap)
	a.jmp(cont)
	a.bind(trap)
	fe.emitPanicCall(code, RegNone, 0, false, false)
	a.bind(cont)
}

func (fe *fnEmit) emitAggregate(dst mir.Place, dt types.TypeID, dr *repr, rv *mir.Rvalue) {
	a, g := fe.a, fe.pe
	ops := fe.b.Operands[rv.Ops.Start:rv.Ops.End()]
	if dr.kind == rZero {
		return
	}
	if dr.kind == rScalar {
		switch rv.Agg {
		case mir.AggEnum:
			l := g.layout(dt)
			if l.HasTag && l.Tag.Niche {
				if len(ops) == 0 {
					a.xorRR32(RAX, RAX)
				} else {
					fe.loadScalarOperand(ops[0], RAX)
				}
			} else {
				a.movImm64(RAX, l.Variants[rv.Variant].Discr)
			}
		case mir.AggSome:
			fe.loadScalarOperand(ops[0], RAX)
		case mir.AggNone:
			a.xorRR32(RAX, RAX)
		}
		fe.placeAddrReg(dst, RDI)
		a.movStore(dr.bytes, RDI, 0, RAX)
		return
	}

	// Materialize into a temporary buffer so operands cannot alias dst.
	bufOff := fe.allocTemp(dr.size, dr.align)
	putFields := func(fields []types.FieldLayout) {
		for i, o := range ops {
			fe.storeOperandToSlot(o, RBP, -bufOff+int32(fields[i].Offset))
		}
	}
	setTag := func(bits uint64) {
		l := g.layout(dt)
		w := int(l.Tag.Size)
		if bits <= 0x7FFFFFFF && w <= 8 {
			a.movStoreImm(w, RBP, -bufOff+int32(l.Tag.Offset), bits)
			return
		}
		a.movImm64(RAX, bits)
		a.movStore(w, RBP, -bufOff+int32(l.Tag.Offset), RAX)
	}
	switch rv.Agg {
	case mir.AggStruct, mir.AggRecord:
		putFields(g.layout(dt).Fields)
	case mir.AggEnum:
		l := g.layout(dt)
		v := l.Variants[rv.Variant]
		if l.Tag.Niche {
			if len(v.Fields) == 0 {
				fe.zeroBytes(RBP, -bufOff, l.Shape.Size)
			} else {
				putFields(v.Fields)
			}
		} else {
			setTag(v.Discr)
			putFields(v.Fields)
		}
	case mir.AggError:
		l := g.layout(dt)
		v := l.Variants[0]
		setTag(v.Discr)
		putFields(v.Fields)
	case mir.AggArray:
		es, _ := g.sizeAlign(g.tt.Get(dt).Elem)
		for i, o := range ops {
			fe.storeOperandToSlot(o, RBP, -bufOff+int32(uint64(i)*es))
		}
	case mir.AggSome:
		l := g.layout(dt)
		if !l.Tag.Niche {
			setTag(1)
		}
		putFields(l.Variants[1].Fields)
	case mir.AggNone:
		fe.zeroBytes(RBP, -bufOff, dr.size)
	case mir.AggOk:
		l := g.layout(dt)
		setTag(0)
		putFields(l.Variants[0].Fields)
	case mir.AggErr:
		srcOff := fe.allocTemp(max(g.sizeAlignUint(fe.operandType(ops[0])), 8), 8)
		fe.storeOperandToSlot(ops[0], RBP, -srcOff)
		sz := min(dr.size, g.sizeAlignUint(fe.operandType(ops[0])))
		a.lea(RDI, RBP, -bufOff)
		a.lea(RSI, RBP, -srcOff)
		fe.copyBytes(RDI, 0, RSI, 0, sz)
	}
	fe.placeAddrReg(dst, RDI)
	a.lea(RSI, RBP, -bufOff)
	fe.copyBytes(RDI, 0, RSI, 0, dr.size)
}

func (g *packEmit) sizeAlignUint(t types.TypeID) uint64 {
	s, _ := g.sizeAlign(t)
	return s
}

func (fe *fnEmit) emitRepeat(dst mir.Place, dt types.TypeID, dr *repr, rv *mir.Rvalue) {
	if dr.kind == rZero {
		return
	}
	a, g := fe.a, fe.pe
	et := g.tt.Get(dt).Elem
	es, ea := g.sizeAlign(et)
	if es == 0 {
		return
	}
	cv := g.consts.Get(rv.Len.Value)
	count := types.LoadUint(cv.Bytes, len(cv.Bytes))
	if count == 0 {
		return
	}
	elemTmp := fe.allocTemp(max(es, 8), max(ea, 8))
	fe.storeOperandToSlot(rv.A, RBP, -elemTmp)
	fe.placeAddrReg(dst, RDI)
	dstSave := fe.allocTemp(8, 8)
	a.movStore(8, RBP, -dstSave, RDI)
	idxOff := fe.allocTemp(8, 8)
	a.movStoreImm(8, RBP, -idxOff, 0)

	loop, done := a.newLabel(), a.newLabel()
	a.bind(loop)
	a.movLoad(8, R11, RBP, -idxOff)
	a.movImm64(RCX, count)
	a.cmpRR(64, R11, RCX)
	a.jcc(CCAE, done)
	a.movImm64(RCX, es)
	a.imulRR(64, R11, RCX)
	a.movLoad(8, RDI, RBP, -dstSave)
	a.addRR(RDI, R11)
	a.lea(RSI, RBP, -elemTmp)
	fe.copyBytes(RDI, 0, RSI, 0, es)
	a.movLoad(8, R11, RBP, -idxOff)
	a.addImm(R11, 1)
	a.movStore(8, RBP, -idxOff, R11)
	a.jmp(loop)
	a.bind(done)
}

func (fe *fnEmit) emitDiscriminant(dst mir.Place, p mir.Place) {
	a, g := fe.a, fe.pe
	t := fe.b.PlaceType(p)
	r := g.reprOf(t)
	fe.placeAddrReg(p, RSI)
	if r.kind == rScalar {
		switch r.class {
		case sTag, sBool:
			// The tag's bit pattern, zero-extended: Discr values are masked
			// to the tag width, so a negative tag of a signed enum must not
			// be sign-extended here (convertScalar does that for widening
			// casts).
			a.movLoad(r.bytes, RAX, RSI, 0)
		case sRaw:
			fe.emitNicheDiscr(g.layout(t), RSI)
		}
		fe.placeAddrReg(dst, RDI)
		a.movStore(8, RDI, 0, RAX)
		return
	}
	l := g.layout(t)
	if l.Tag.Offset != 0 {
		fe.addConst64(RSI, l.Tag.Offset)
	}
	if l.Tag.Niche {
		fe.emitNicheDiscr(l, RSI)
	} else {
		a.movLoad(int(l.Tag.Size), RAX, RSI, 0)
	}
	fe.placeAddrReg(dst, RDI)
	a.movStore(8, RDI, 0, RAX)
}

func (fe *fnEmit) emitNicheDiscr(l *types.Layout, ptrReg Reg) {
	a := fe.a
	a.movLoad(8, R10, ptrReg, 0)
	ed, cd := uint64(0), uint64(1)
	if empty, carry, ok := l.NicheVariants(); ok {
		ed, cd = l.Variants[empty].Discr, l.Variants[carry].Discr
	}
	a.movImm64(RAX, ed)
	a.movImm64(RCX, cd)
	a.testRR(64, R10, R10)
	a.cmov(CCNE, RAX, RCX)
}

func (fe *fnEmit) emitSlice(dst mir.Place, rv *mir.Rvalue) {
	a, g := fe.a, fe.pe
	srcT := fe.b.PlaceType(rv.Place)
	ty := g.tt.Get(srcT)

	baseOff := fe.allocTemp(8, 8)
	nOff := fe.allocTemp(8, 8)
	loOff := fe.allocTemp(8, 8)
	hiOff := fe.allocTemp(8, 8)

	fe.placeAddrReg(rv.Place, RSI)
	var elem types.TypeID
	if ty.Kind == types.KArray {
		a.movStore(8, RBP, -baseOff, RSI)
		cv := g.consts.Get(ty.Len.Value)
		a.movImm64(RAX, types.LoadUint(cv.Bytes, len(cv.Bytes)))
		a.movStore(8, RBP, -nOff, RAX)
		elem = ty.Elem
	} else {
		a.movLoad(8, RAX, RSI, 0)
		a.movStore(8, RBP, -baseOff, RAX)
		a.movLoad(8, RAX, RSI, 8)
		a.movStore(8, RBP, -nOff, RAX)
		if ty.Kind == types.KStr {
			elem = types.U8
		} else {
			elem = ty.Elem
		}
	}
	if rv.HasLo {
		fe.loadIndex64(rv.A, RAX)
	} else {
		a.xorRR32(RAX, RAX)
	}
	a.movStore(8, RBP, -loOff, RAX)
	if rv.HasHi {
		fe.loadIndex64(rv.B, RAX)
	} else {
		a.movLoad(8, RAX, RBP, -nOff)
	}
	a.movStore(8, RBP, -hiOff, RAX)

	if ty.Kind == types.KStr {
		for _, off := range []int32{loOff, hiOff} {
			a.movLoad(8, RAX, RBP, -off)
			a.movLoad(8, RCX, RBP, -nOff)
			a.cmpRR(64, RAX, RCX)
			okLbl := a.newLabel()
			a.jcc(CCAE, okLbl)
			a.movLoad(8, RSI, RBP, -baseOff)
			a.addRR(RSI, RAX)
			a.movLoad(1, RDX, RSI, 0)
			a.aluImm(8, 4, RDX, int32(0xC0)-256) // and dl, 0xC0
			a.cmpImm(8, RDX, int32(0x80)-256)    // cmp dl, 0x80
			fe.trapIf(CCE, types.PanicStrBoundary)
			a.bind(okLbl)
		}
	}

	es, _ := g.sizeAlign(elem)
	a.movLoad(8, RAX, RBP, -baseOff)
	if es > 0 {
		a.movLoad(8, RCX, RBP, -loOff)
		a.movImm64(RDX, es)
		a.imulRR(64, RCX, RDX)
		a.addRR(RAX, RCX)
	}
	a.movLoad(8, RCX, RBP, -hiOff)
	a.movLoad(8, RDX, RBP, -loOff)
	a.subRR(RCX, RDX)

	fe.placeAddrReg(dst, RDI)
	a.movStore(8, RDI, 0, RAX)
	a.movStore(8, RDI, 8, RCX)
}

func (fe *fnEmit) loadIndex64(o mir.Operand, dst Reg) {
	ir := fe.pe.reprOf(fe.operandType(o))
	fe.loadScalarOperand(o, dst)
	if ir.signed {
		fe.a.extS(ir.bytes*8, dst, dst)
	} else {
		fe.a.extZ(ir.bytes*8, dst, dst)
	}
}

func (fe *fnEmit) widenErrors(dst mir.Place, dt types.TypeID, src mir.Operand) {
	a, g := fe.a, fe.pe
	srcT := fe.operandType(src)
	ls, ld := g.layout(srcT), g.layout(dt)
	srcTmp := fe.allocTemp(max(ls.Shape.Size, 8), max(ls.Shape.Align, 8))
	dstTmp := fe.allocTemp(max(ld.Shape.Size, 8), max(ld.Shape.Align, 8))
	fe.storeOperandToSlot(src, RBP, -srcTmp)
	same := ls.Tag.Offset == ld.Tag.Offset && ls.Tag.Size == ld.Tag.Size
	for _, v := range ls.Variants {
		found := false
		for _, w := range ld.Variants {
			if w.Discr == v.Discr && len(w.Fields) == len(v.Fields) {
				found = true
				for i := range v.Fields {
					found = found && w.Fields[i].Offset == v.Fields[i].Offset
				}
			}
		}
		same = same && found
	}
	if same {
		fe.placeAddrReg(dst, RDI)
		a.lea(RSI, RBP, -srcTmp)
		fe.copyBytes(RDI, 0, RSI, 0, min(ls.Shape.Size, ld.Shape.Size))
		return
	}
	a.movLoad(4, RAX, RBP, -srcTmp+int32(ls.Tag.Offset))
	a.movStore(4, RBP, -dstTmp+int32(ld.Tag.Offset), RAX)
	done := a.newLabel()
	for _, v := range ls.Variants {
		arm := a.newLabel()
		a.movImm64(RCX, v.Discr)
		a.cmpRR(32, RAX, RCX)
		a.jcc(CCE, arm)
		next := a.newLabel()
		a.jmp(next)
		a.bind(arm)
		var to types.VariantLayout
		for _, w := range ld.Variants {
			if w.Discr == v.Discr {
				to = w
				break
			}
		}
		for i, f := range v.Fields {
			fsz, _ := g.sizeAlign(f.Type)
			a.lea(RDI, RBP, -dstTmp+int32(to.Fields[i].Offset))
			a.lea(RSI, RBP, -srcTmp+int32(f.Offset))
			fe.copyBytes(RDI, 0, RSI, 0, fsz)
		}
		a.jmp(done)
		a.bind(next)
	}
	a.bind(done)
	fe.placeAddrReg(dst, RDI)
	a.lea(RSI, RBP, -dstTmp)
	fe.copyBytes(RDI, 0, RSI, 0, ld.Shape.Size)
}

func (fe *fnEmit) panicCallSetup(name string, params []types.TypeID) (string, *nativeSig, string) {
	g := fe.pe
	hm := g.hookModule()
	sym := "mk." + hm + "." + name
	var ns *nativeSig
	if id, ok := g.items.ByKey(types.ItemKey(hm, name)); ok {
		if fi, ok := g.findFunc(id, nil); ok {
			sym = g.unit.Funcs[fi].Symbol
			ns = g.funcSigOf(fi)
		}
	}
	if ns == nil {
		ns = g.lowerSig(params, len(params), false, types.Never)
	}
	g.markExtern(sym)
	fe.needOut(ns.outSize)
	cand := "mk.pos." + fe.f.Symbol + "." + strconv.Itoa(fe.nsite)
	siteSym := g.siteRowSym(fe.spanOf(fe.span), cand)
	if siteSym == cand {
		fe.nsite++
	}
	return sym, ns, siteSym
}

func (fe *fnEmit) passPanicStr(loc paramLoc, base Reg, disp int32) {
	a := fe.a
	if loc.slot.Kind == abi.Indirect {
		if loc.partInReg[0] {
			a.lea(loc.gpRegs[0], base, disp)
			return
		}
		a.lea(RAX, base, disp)
		a.movStore(8, RSP, loc.stkOff[0], RAX)
		return
	}
	for pi := range loc.slot.Parts {
		if loc.partInReg[pi] {
			a.movLoad(8, loc.gpRegs[pi], base, disp+int32(pi*8))
		} else {
			a.movLoad(8, RAX, base, disp+int32(pi*8))
			a.movStore(8, RSP, loc.stkOff[pi], RAX)
		}
	}
}

func (fe *fnEmit) emitPanicCall(code types.PanicCode, extraBase Reg, extraDisp int32, hasStr bool, hasCode bool) {
	a, g := fe.a, fe.pe
	name := "PanicAt"
	params := []types.TypeID{types.U32, g.siteRefType()}
	if hasStr {
		name = "PanicMsg"
		params = append(params, types.Str)
	} else if hasCode {
		name = "PanicErr"
		params = append(params, types.U32)
	}
	sym, ns, siteSym := fe.panicCallSetup(name, params)
	a.movImm64(ns.pLocs[0].gpRegs[0], uint64(code))
	a.leaSym(ns.pLocs[1].gpRegs[0], siteSym, g.symRelocKind(siteSym), 0)
	if hasStr {
		fe.passPanicStr(ns.pLocs[2], extraBase, extraDisp)
	} else if hasCode {
		a.movLoad(4, ns.pLocs[2].gpRegs[0], extraBase, extraDisp)
	}
	a.callSym(sym)
	a.ud2()
}

func (g *packEmit) siteRefType() types.TypeID {
	if id, ok := g.items.ByKey(types.ItemKey(g.hookModule(), "Site")); ok {
		return g.tt.Ref(g.tt.Named(id, nil))
	}
	return g.tt.Ref(types.U8)
}

func (fe *fnEmit) emitPanicCallCodeInRAX(msgBase Reg, msgDisp int32, hasStr bool) {
	a, g := fe.a, fe.pe
	tmp := fe.allocTemp(8, 8)
	a.movStore(4, RBP, -tmp, RAX)
	name := "PanicAt"
	params := []types.TypeID{types.U32, g.siteRefType()}
	if hasStr {
		name = "PanicMsg"
		params = append(params, types.Str)
	}
	sym, ns, siteSym := fe.panicCallSetup(name, params)
	a.movLoad(4, ns.pLocs[0].gpRegs[0], RBP, -tmp)
	a.leaSym(ns.pLocs[1].gpRegs[0], siteSym, g.symRelocKind(siteSym), 0)
	if hasStr {
		fe.passPanicStr(ns.pLocs[2], msgBase, msgDisp)
	}
	a.callSym(sym)
	a.ud2()
}
