// Why: Win64 C ABI passes 9-16 byte slices, str, ?int, and 2-word structs
// through stack memory indirection and sret, triggering tail-call E0313 checks
// on modified slices/pairs and inhibiting register dispatch. On System V
// x86_64 the inline stack probe uses r11 as scratch, and LLVM's inliner gives a
// body the probe of every callee it inlines, so r11 never carries an argument
// of a preserve_nonecc body there; on Win64 rax, which passes __chkstk the
// frame size, never does (pnoneX64MaxGPRegs).
//
// What: lowerSigTail / pnoneSigOf (abi.LowerTail signatures with the shared
// pointee bounds of alias siblings), pnoneEmitEntry (Win64 C-ABI wrapper <->
// Direct pair marshalling), pnoneStripProbeStack / pnoneBodyAttrs (probe-stack
// dropped only on small leaf clones), pnoneX64MaxGPRegs, and
// pnoneVerifyTailABI.
//
// How: emits preserve_nonecc bodies and declarations under abi.LowerTail so
// 9-16 byte GP pairs travel in two GP registers on Win64 while C-ABI entry
// wrappers load Indirect inputs and store Direct pair returns into sret; keeps
// probe-stack on every clone except a leaf (no non-tail call, no inline asm)
// whose locals, with a spill slot each, stay under half a page.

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
// Like the C ABI signature (funcSigOf), its pointer facts are those every
// alias sibling sharing the body satisfies.
func (g *packGen) pnoneSigOf(fi int) *lsig {
	if s, ok := g.pnonesigs[fi]; ok {
		return s
	}
	f := &g.u.Funcs[fi]
	params, result := g.fnSignatureTypes(f)
	s := g.withSharedPtrBounds(fi, g.withImmutParams(fi, g.lowerSigTail(params, result)))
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

// pnoneLeafFrameBytes bounds the estimated frame of a clone that drops its
// stack probe: half a page, so spill slots and temporaries beyond the
// estimate stay under the probe interval.
const pnoneLeafFrameBytes = pageBytes / 2

// pnoneStripProbeStack reports whether Funcs[fi]'s preserve_nonecc clone may
// drop its stack probe: a leaf (no non-tail call, so nothing inlined brings a
// frame, and no inline asm) whose locals and >16-byte tail-call arguments,
// each with an 8-byte spill slot and at alignment at most pnoneLeafFrameBytes,
// total under pnoneLeafFrameBytes.
func (g *packGen) pnoneStripProbeStack(fi int) bool {
	if fi < 0 || fi >= len(g.u.Funcs) {
		return false
	}
	b := g.u.Funcs[fi].Body
	if b == nil || len(b.Asms) != 0 {
		return false
	}
	var total uint64
	add := func(sz uint64, al uint32) bool {
		al = max(al, 1)
		if al > pnoneLeafFrameBytes {
			return false
		}
		if rem := total % uint64(al); rem != 0 {
			total += uint64(al) - rem
		}
		total += sz + 8
		return total < pnoneLeafFrameBytes
	}
	for bi := range b.Blocks {
		t := &b.Blocks[bi].Term
		switch t.Kind {
		case mir.TermCall:
			return false
		case mir.TermTailCall:
			for _, a := range b.Args[t.Args.Start:t.Args.End()] {
				at := g.pnoneOperandType(b, a.Operand)
				if at == types.NoType {
					continue
				}
				if sz, al := g.pnoneTypeSizeAlign(at); sz > 16 && !add(sz, al) {
					return false
				}
			}
		}
	}
	for _, l := range b.Locals {
		if sz, al := g.pnoneTypeSizeAlign(l.Type); !add(sz, al) {
			return false
		}
	}
	return true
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

// pnoneBodyAttrs drops the stack-probe attributes of a preserve_nonecc clone
// that pnoneStripProbeStack allows; every other clone keeps the C ABI
// function's probe.
func (g *packGen) pnoneBodyAttrs(fi int, attrs llvm.Attrs) llvm.Attrs {
	if g.pnoneStripProbeStack(fi) {
		return attrs.Without("probe-stack", "stack-probe-size")
	}
	return attrs
}

// pnoneX64MaxGPRegs is the number of GP argument slots a preserve_nonecc body
// may use on x86_64, of the convention's 12 (r12-r15, rdi, rsi, rdx, rcx, r8,
// r9, r11, rax). rax never carries one: a Win64 prologue passes __chkstk the
// frame size in rax and would push a live rax around the call with no unwind
// code, and on System V rax holds an indirect musttail's target. On System V
// r11 never carries one either: the inline stack probe, which any inlined
// callee may bring, uses r11 as scratch. Mk's __chkstk keeps r11 on Win64.
func pnoneX64MaxGPRegs(os types.OS) int {
	if os == types.OSWindows {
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
