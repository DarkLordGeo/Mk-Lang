// Why: Win64 C ABI passes 9-16 byte slices, str, ?int, and 2-word structs
// through stack memory indirection and sret, triggering tail-call E0313 checks
// on modified slices/pairs and inhibiting register dispatch; meanwhile non-Windows
// x86_64 preserve_nonecc clones reserved r11 (limiting them to 10 GP slots) solely
// because inline-asm stack probing clobbers r11 on large frames.
//
// What: lowerSigTail / pnoneSigOf (abi.LowerTail signatures), pnoneEmitEntry
// (Win64 C-ABI wrapper <-> Direct pair marshalling), pnoneSmallStaticFrame /
// pnoneBodyAttrs / pnoneX64SysVMaxGPRegs (probe-stack stripping and 11-GP-slot
// unlocking), and pnoneVerifyTailABI.
//
// How: emits preserve_nonecc bodies and declarations under abi.LowerTail so
// 9-16 byte GP pairs travel in two GP registers on Win64 while C-ABI entry
// wrappers load Indirect inputs and store Direct pair returns into sret; strips
// probe-stack and stack-probe-size when static frame size < 4096 and align <=
// 4096 without dynamic stack operations, unlocking r11 on SysV x86_64.

package codegen

import (
	"mk/internal/abi"
	"mk/internal/llvm"
	"mk/internal/mir"
	"mk/internal/source"
	"mk/internal/types"
)

// fnSignatureTypes returns the concrete parameter and result types of Funcs[fi].
func (g *packGen) fnSignatureTypes(f *Func) ([]types.TypeID, types.TypeID) {
	if f.Body != nil {
		params := make([]types.TypeID, int(f.Body.ParamCount))
		for i := range params {
			params[i] = f.Body.Locals[i+1].Type
		}
		return params, f.Body.Locals[mir.ReturnLocal].Type
	}
	sig := g.declSig(f.Item)
	params := make([]types.TypeID, len(sig.Params))
	for i, p := range sig.Params {
		params[i] = p.Type
	}
	return params, sig.ReturnType(g.tt)
}

// pnoneSigOf is the preserve_nonecc lowered signature of Funcs[fi], lowered
// under abi.LowerTail so Win64 9-16 byte 2-scalar GP aggregates travel in two
// GP registers while >16-byte aggregates keep C-ABI indirect/sret handling.
func (g *packGen) pnoneSigOf(fi int) *lsig {
	if s, ok := g.pnonesigs[fi]; ok {
		return s
	}
	f := &g.u.Funcs[fi]
	params, result := g.fnSignatureTypes(f)
	s := g.withImmutParams(fi, g.lowerSigTail(params, result))
	if g.pnonesigs == nil {
		g.pnonesigs = map[int]*lsig{}
	}
	g.pnonesigs[fi] = s
	return s
}

// pnoneEmitEntry fills the C ABI wrapper of split Funcs[fi]: calls <sym>$pnone
// with preserve_nonecc (not musttail so callee-saved registers are saved once at
// the outer C ABI boundary), unpacking Win64 Indirect 9-16 byte inputs to Direct
// registers and storing Direct pair results back into C-ABI sret when needed.
func (g *packGen) pnoneEmitEntry(fi int) {
	w, body := g.defs[fi], g.pnoneDefs[fi]
	wsig := g.funcSigOf(fi)
	bsig := g.pnoneSigOf(fi)
	if !wsig.sret && bsig.sret {
		source.ICEf(source.Span{}, "codegen: %s wrapper lacks sret required by preserve_nonecc body", g.u.Funcs[fi].Symbol)
	}
	b := w.NewBlock("entry")
	args := make([]llvm.Value, 0, len(bsig.ltypes))
	if bsig.sret {
		args = append(args, w.Param(0))
	}
	for pi := range bsig.params {
		ws := wsig.s.Params[pi]
		bs := bsig.s.Params[pi]
		switch {
		case bs.Kind == abi.Ignore:
		case ws.Kind == abi.Indirect && bs.Kind == abi.Direct:
			if bsig.array[pi] {
				source.ICEf(source.Span{}, "codegen: unexpected array slot unpacking on parameter %d of %s", pi, g.u.Funcs[fi].Symbol)
			}
			srcPtr := w.Param(wsig.first[pi])
			parts := g.partTypes(bsig.params[pi], bs, false)
			stride := partStride(bs)
			for k, pt := range parts {
				off := stride * uint64(k)
				p := srcPtr
				if off != 0 {
					p = b.GEPBytes(srcPtr, g.m.ConstInt(g.m.I(64), off), true)
				}
				args = append(args, b.Load(pt, p, alignAt(ws.Align, off)))
			}
		default:
			end := len(wsig.ltypes)
			if pi+1 < len(wsig.first) {
				end = wsig.first[pi+1]
			}
			for idx := wsig.first[pi]; idx < end; idx++ {
				args = append(args, w.Param(idx))
			}
		}
	}
	sig := body.Sig()
	var argAttrs []llvm.Attrs
	if len(sig.ParamAttrs) != 0 {
		argAttrs = sig.ParamAttrs
	}
	attrs := llvm.Attrs{}.Flag("nounwind")
	if bsig.result == types.Never {
		attrs = attrs.Flag("noreturn")
	}
	r := b.CallCC(llvm.PreserveNoneCC, body.Type(), body.Ref(), args, argAttrs, sig.RetAttrs, attrs)
	switch {
	case bsig.result == types.Never:
		b.Unreachable()
	case wsig.sret && !bsig.sret:
		dstPtr := w.Param(0)
		parts := g.partTypes(bsig.result, bsig.s.Ret, true)
		stride := partStride(bsig.s.Ret)
		for k := range parts {
			val := r
			if len(parts) > 1 || bsig.retArray {
				val = b.ExtractValue(r, k)
			}
			off := stride * uint64(k)
			p := dstPtr
			if off != 0 {
				p = b.GEPBytes(dstPtr, g.m.ConstInt(g.m.I(64), off), true)
			}
			b.Store(val, p, alignAt(wsig.s.Ret.Align, off))
		}
		b.Ret(nil)
	case sig.Ret == g.m.Void():
		b.Ret(nil)
	default:
		b.Ret(&r)
	}
}

// pnoneStripProbeStack reports whether Funcs[fi]'s preserve_nonecc clone has a
// static stack frame strictly under 4096 bytes with alignment at most 4096 and
// no stack-modifying inline asm, making probe-stack unnecessary.
func (g *packGen) pnoneStripProbeStack(fi int) bool {
	if fi < 0 || fi >= len(g.u.Funcs) {
		return false
	}
	f := &g.u.Funcs[fi]
	b := f.Body
	if b == nil {
		return false
	}
	for i := range b.Asms {
		if b.Asms[i].Options&mir.AsmNostack == 0 {
			return false
		}
	}
	params, result := g.fnSignatureTypes(f)
	as := abi.LowerTail(g.tt, g.env.Layout, g.cfg.Target, params, result)
	var total uint64
	maxAlign := uint32(1)
	addSlot := func(sz uint64, al uint32) bool {
		if sz == 0 {
			return true
		}
		al = max(al, 1)
		if al > maxAlign {
			maxAlign = al
		}
		if al > pageBytes {
			return false
		}
		rem := total % uint64(al)
		if rem != 0 {
			total += uint64(al) - rem
		}
		total += sz
		return total < pageBytes
	}
	for li, l := range b.Locals {
		sz, al := g.pnoneTypeSizeAlign(l.Type)
		if sz == 0 {
			continue
		}
		if li == int(mir.ReturnLocal) {
			if as.Ret.Kind == abi.Indirect {
				continue
			}
			if as.Ret.Kind == abi.Direct {
				sz = max(sz, partBytes(as.Ret))
			}
		} else if li >= 1 && li <= int(b.ParamCount) {
			sl := as.Params[li-1]
			if sl.Kind == abi.Indirect {
				continue
			}
			if sl.Kind == abi.Direct {
				sz = max(sz, partBytes(sl))
			}
		}
		if !addSlot(sz, al) {
			return false
		}
	}
	// Account conservatively for call-site Indirect copies and aggregate temps.
	for bi := range b.Blocks {
		t := &b.Blocks[bi].Term
		if t.Kind != mir.TermCall {
			continue
		}
		if t.Spawn != mir.NoLocal {
			return false
		}
		for _, a := range b.Args[t.Args.Start:t.Args.End()] {
			at := g.pnoneOperandType(b, a.Operand)
			if at == types.NoType {
				continue
			}
			sz, al := g.pnoneTypeSizeAlign(at)
			if sz > 16 && !addSlot(sz, al) {
				return false
			}
		}
	}
	return maxAlign <= pageBytes && total < pageBytes
}

func (g *packGen) pnoneTypeSizeAlign(t types.TypeID) (uint64, uint32) {
	pb := uint64(g.cfg.Target.PointerBytes)
	if pb == 0 {
		pb = 8
	}
	ty := g.tt.Get(t)
	switch ty.Kind {
	case types.KVoid, types.KNever:
		return 0, 1
	case types.KBool:
		return 1, 1
	case types.KChar:
		return 4, 4
	case types.KInt:
		sz := uint64(ty.Bits) / 8
		return sz, uint32(max(sz, 1))
	case types.KIntPtr:
		return pb, uint32(pb)
	case types.KFloat:
		sz := uint64(ty.Bits) / 8
		return sz, uint32(sz)
	case types.KRef, types.KMut, types.KRawPtr, types.KFn:
		return pb, uint32(pb)
	case types.KOptional:
		if types.NicheOptional(g.tt.Kind(ty.Elem)) {
			return pb, uint32(pb)
		}
	case types.KStr, types.KSlice, types.KMutSlice:
		return 2 * pb, uint32(pb)
	}
	l := g.layout(t)
	return l.Shape.Size, max(l.Shape.Align, 1)
}

func (g *packGen) pnoneOperandType(b *mir.Body, o mir.Operand) types.TypeID {
	switch o.Kind {
	case mir.OpCopy, mir.OpMove:
		return b.PlaceType(o.Place)
	case mir.OpConst, mir.OpImm:
		return o.Type
	}
	return types.NoType
}

// pnoneBodyAttrs strips stack-probe attributes on preserve_nonecc clones with
// small static frames so SysV x86_64 does not clobber r11 in an inline probe.
func (g *packGen) pnoneBodyAttrs(fi int, attrs llvm.Attrs) llvm.Attrs {
	if g.pnoneStripProbeStack(fi) {
		return attrs.Without("probe-stack", "stack-probe-size")
	}
	return attrs
}

// pnoneX64SysVMaxGPRegs returns the maximum number of GP argument slots usable
// by Funcs[fi]'s preserve_nonecc clone on non-Windows x86_64: 11 when
// probe-stack is stripped (unlocking r11), else 10.
func (g *packGen) pnoneX64SysVMaxGPRegs(fi int) int {
	if g.pnoneStripProbeStack(fi) {
		return 11
	}
	return 10
}

// pnoneTailParamClassifier adapts abi.LowerTail into a mir.TailParamClassifier.
func (g *packGen) pnoneTailParamClassifier() mir.TailParamClassifier {
	return func(params []types.TypeID, result types.TypeID, i int) mir.TailParamKind {
		sig := abi.LowerTail(g.tt, g.env.Layout, g.cfg.Target, params, result)
		sl := sig.Params[i]
		if sl.Kind != abi.Indirect {
			return mir.TailParamDirect
		}
		if sl.Byval {
			return mir.TailParamByval
		}
		return mir.TailParamIndirect
	}
}

// pnoneVerifyTailABI checks that Funcs[fi]'s MIR body satisfies abi.LowerTail
// tail-call forwarding constraints before emitting preserve_nonecc codegen.
func (fg *fnGen) pnoneVerifyTailABI() {
	if err := fg.b.CheckTailABI(fg.g.pnoneTailParamClassifier()); err != nil {
		source.ICEf(fg.spanOf(0), "codegen: %s: %v", fg.f.Symbol, err)
	}
}
