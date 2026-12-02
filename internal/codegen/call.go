// Why: every Mk call follows its lowered ABI (C ABI or internal ABI), so
// an argument's IR form depends on how internal/abi classifies its type,
// and a fallible call's result needs a cold-weighted branch on its error code;
// this file turns a TermCall into that IR.
//
// What: callTerm (a TermCall), callLowered, calleeArgs, checkArgs,
// finishCall (direct register unpacking and error/ok edges) and copyErr.
//
// How: a Direct argument's parts are loaded from it; an Indirect argument
// is a fresh copy per call, never the caller's own storage; byval passes an
// address; sret writes into the destination. A fallible call with a Direct
// return inspects the tag and payload directly from returned registers
// without a stack temporary or memcpy when error offsets match; sret
// falls back to a temporary.

package codegen

import (
	"mk/internal/abi"
	"mk/internal/llvm"
	"mk/internal/mir"
	"mk/internal/source"
	"mk/internal/types"
)

// callLowered calls callee of LLVM type fnTy under the lowered signature ls
// with Mk argument values, storing the result into dest (nil discards it).
func (fg *fnGen) callLowered(callee llvm.Value, fnTy llvm.Type, ls *lsig, args []value, dest *addr, fnAttrs llvm.Attrs, md ...llvm.Attach) {
	g := fg.g
	res := fg.callRaw(callee, fnTy, ls, args, dest, fnAttrs, md...)
	if ls.s.Ret.Kind != abi.Direct || dest == nil {
		return
	}
	parts := fg.extractParts(res, ls, false)
	r := g.reprOf(ls.result)
	if pb := partBytes(ls.s.Ret); pb > r.size && r.kind != rScalar {
		tmp := fg.tempBytes(pb, r.align)
		fg.storeParts(tmp, ls.result, ls.s.Ret, ls.retArray, parts)
		fg.memcpy(*dest, tmp, r.size)
		return
	}
	fg.storeParts(*dest, ls.result, ls.s.Ret, ls.retArray, parts)
}

func (fg *fnGen) callRaw(callee llvm.Value, fnTy llvm.Type, ls *lsig, args []value, dest *addr, fnAttrs llvm.Attrs, md ...llvm.Attach) llvm.Value {
	g := fg.g
	var largs []llvm.Value
	type slotLife struct {
		size uint64
		ptr  llvm.Value
	}
	var callLives []slotLife
	if ls.sret {
		var sretDst addr
		if dest != nil {
			sretDst = *dest
		} else {
			sz, _ := g.sizeAlign(ls.result)
			sz = max(sz, 1)
			sretDst = fg.temp(ls.result)
			fg.lifetimeStart(sz, sretDst.v)
			callLives = append(callLives, slotLife{size: sz, ptr: sretDst.v})
		}
		largs = append(largs, sretDst.v)
	}
	if len(args) != len(ls.s.Params) {
		source.ICEf(fg.spanOf(fg.span), "codegen: call with %d arguments for %d parameters", len(args), len(ls.s.Params))
	}
	for i, v := range args {
		sl := ls.s.Params[i]
		switch sl.Kind {
		case abi.Ignore:
		case abi.Indirect:
			if sl.Byval {
				largs = append(largs, fg.addrOf(v).v)
				continue
			}
			// A fresh copy per call, never the caller's own storage.
			sz := max(sl.Size, 1)
			tmp := fg.tempBytes(sz, sl.Align)
			fg.lifetimeStart(sz, tmp.v)
			callLives = append(callLives, slotLife{size: sz, ptr: tmp.v})
			if v.kind == rAgg && g.tt.Get(v.t).IsSliceLike() {
				// A []T, mut []T or str is copied by an llvm.memcpy of
				// its two words, not storeSlice's two stores, because
				// MemCpyOpt's processImmutArgument matches only a memcpy
				// that fills the whole argument alloca. Where the callee's
				// parameter is readonly and captures(none) (immutarg.go)
				// and LLVM proves the source unchanged until
				// the call returns, it then passes the source instead of
				// the copy; elsewhere the copy stays.
				size, _ := g.sizeAlign(v.t)
				fg.memcpyAligned(tmp, v.a, size)
			} else {
				fg.store(tmp, v)
			}
			largs = append(largs, tmp.v)
		case abi.Direct:
			r := g.reprOf(v.t)
			if r.kind == rScalar && len(sl.Parts) == 1 && !ls.array[i] {
				largs = append(largs, v.v)
				continue
			}
			a := fg.addrOf(v)
			spillSz := uint64(0)
			if pb := partBytes(sl); pb > r.size {
				tmp := fg.tempBytes(pb, r.align)
				fg.lifetimeStart(pb, tmp.v)
				fg.store(tmp, v)
				a = tmp
				spillSz = pb
			}
			largs = append(largs, fg.loadParts(a, ls.params[i], sl, ls.array[i], false)...)
			if spillSz > 0 {
				fg.lifetimeEnd(spillSz, a.v)
			}
		}
	}
	var res llvm.Value
	if ls.cc != llvm.CCC {
		res = fg.cur.CallCC(ls.cc, fnTy, callee, largs, ls.lattrs, ls.rattrs, fnAttrs, md...)
	} else {
		res = fg.cur.Call(fnTy, callee, largs, ls.lattrs, ls.rattrs, fnAttrs, md...)
	}
	if ls.result != types.Never {
		for _, cl := range callLives {
			fg.lifetimeEnd(cl.size, cl.ptr)
		}
	}
	return res
}

func (fg *fnGen) extractParts(res llvm.Value, ls *lsig, flattenArray bool) []llvm.Value {
	n := len(fg.g.partTypes(ls.result, ls.s.Ret, true))
	if !ls.retArray {
		if n == 1 {
			return []llvm.Value{res}
		}
		parts := make([]llvm.Value, n)
		for k := range parts {
			parts[k] = fg.cur.ExtractValue(res, k)
		}
		return parts
	}
	if !flattenArray {
		return []llvm.Value{res}
	}
	parts := make([]llvm.Value, n)
	for k := range parts {
		parts[k] = fg.cur.ExtractValue(res, k)
	}
	return parts
}

// addrOf is the address of a value, spilling a scalar to a temporary.
func (fg *fnGen) addrOf(v value) addr {
	if v.kind == rAgg {
		return v.a
	}
	tmp := fg.temp(v.t)
	fg.store(tmp, v)
	return tmp
}

// callTerm emits a TermCall.
func (fg *fnGen) callTerm(t *mir.Terminator) {
	g := fg.g
	if t.Spawn != mir.NoLocal {
		fg.spawn(t)
		return
	}
	var args []value
	for _, a := range fg.b.Args[t.Args.Start:t.Args.End()] {
		args = append(args, fg.operand(a.Operand))
	}
	destT := fg.b.PlaceType(t.Dest)
	switch t.Callee.Kind {
	case mir.CallDirect:
		// An intrinsic is recognized by its item, so a generic one
		// (Io.ScopeOf[E], raw.Read[T]) needs no Funcs entry per instance;
		// the support-pack bodies are called by symbol.
		if fd, ok := g.items.Get(t.Callee.Fn.Item).Decl.(*types.FuncDecl); ok && fd.Intrinsic &&
			!supportBodies[g.items.Get(t.Callee.Fn.Item).Key.String()] {
			fg.intrinsicCall(t.Callee.Fn.Item, t, args)
			return
		}
		if fg.hwMathCall(t, args) { // the instruction under its feature
			return
		}
		fi := fg.callIndex(t) // the variant for this function's features
		if f := &g.u.Funcs[fi]; f.Body == nil {
			if fd, ok := g.items.Get(f.Item).Decl.(*types.FuncDecl); ok && fd.Intrinsic {
				if !g.cfg.PGOGen && isProfileTableKey(g.items.Get(f.Item).Key) {
					fg.emptyProfileTable(t) // the tables are empty outside --pgo-gen (deadentry.go)
					return
				}
				fg.supportCall(fi, t, args)
				return
			}
		}
		fn := g.funcDecl(fi)
		ls := g.callSig(fi, args)
		fg.checkArgs(ls, args)
		if g.externOutsideStd(&g.u.Funcs[fi]) {
			if ss, ok := g.systemStackItem(); ok {
				fg.systemStackCall(t, fi, ls, args, destT, ss)
				return
			}
		}
		if fg.trapCallable(fi, ls) { // trapform.go: a call of a never function with no parameter
			fg.trapCall(fn)
			return
		}
		fg.finishCall(t, fn.Ref(), fn.Type(), ls, args, destT, fg.coldCallAttrs(fg.soleCallAttr(t, fi, callAttrs(fn))))
	case mir.CallValue:
		fv := fg.operand(t.Callee.Value)
		ft := g.tt.Get(fv.t)
		if ft.Kind != types.KFn && !(ft.Kind == types.KOptional) {
			source.ICEf(fg.spanOf(fg.span), "codegen: call through %s", g.tt.TypeString(fv.t, nil))
		}
		var params []types.TypeID
		for _, p := range ft.Fn.Params {
			params = append(params, p.Type)
		}
		ls := g.lowerSig(params, len(params), false, g.tt.ReturnType(ft.Fn.Result, ft.Fn.Errors))
		fnTy := g.m.FuncType(ls.ret, ls.ltypes, false)
		fg.recordVP(fv.v)
		fg.finishCall(t, fv.v, fnTy, ls, args, destT, fg.coldCallAttrs(llvm.Attrs{}.Flag("nounwind")), fg.vpWeights()...)
	case mir.CallBuiltin:
		if t.Callee.Builtin == mir.BuiltinEvalArena {
			msg := fg.strValue("EvalArena outside compile-time evaluation")
			fg.panicCall(types.PanicExplicit, &msg)
			return
		}
		source.ICEf(fg.spanOf(fg.span), "codegen: builtin %d at run time", t.Callee.Builtin)
	default:
		source.ICEf(fg.spanOf(fg.span), "codegen: callee kind %d in an instance body", t.Callee.Kind)
	}
}

// calleeArgs are the arguments mono keyed the callee with: the FnRef's
// generic arguments, then one CAValue per const value parameter.
func (fg *fnGen) calleeArgs(t *mir.Terminator) []types.GenericArg {
	g := fg.g
	f := t.Callee.Fn
	args := append([]types.GenericArg(nil), fg.b.GenericArgs[f.Args.Start:f.Args.End()]...)
	sig := g.declSig(f.Item)
	cargs := fg.b.Args[t.Args.Start:t.Args.End()]
	for pi, p := range sig.Params {
		if !p.Const {
			continue
		}
		o := cargs[pi].Operand
		var c types.ConstID
		switch o.Kind {
		case mir.OpConst:
			c = o.Const
		case mir.OpImm:
			size, align := g.immSizeAlign(o.Type)
			b := make([]byte, size)
			types.StoreUint(b, int(size), o.Bits)
			c = g.env.Consts().Intern(types.ConstValue{Type: o.Type, Align: align, Bytes: b})
		default:
			source.ICEf(fg.spanOf(fg.span), "codegen: const parameter %d of %s is not a constant (the driver's Unit.Lookup over mono resolves this form, M-3)",
				pi+1, g.items.Get(f.Item).Key)
		}
		args = append(args, types.ConstGenericArg(types.ConstArg{Kind: types.CAValue, Value: c}))
	}
	return args
}

// immSizeAlign is the size and alignment of an immediate's type (mir's
// OpImm: an integer, bool or char), as reprOf gives them, read without
// the LLVM module: calleeArgs also runs under PackFacts (packfacts.go,
// through smallfn.go's smallCalls and callIndex), whose packGen has none,
// and reprOf there dereferenced the nil module. That panic stopped the
// unit's small-function set inside its sync.Once, so a build with a cache
// lost every alwaysinline mark a --no-cache build kept
// (TestConstImmArgPackKeyed). Any other type reads its layout, as
// computeRepr does for a named type (a tag-only enum's tag fills it).
func (g *packGen) immSizeAlign(t types.TypeID) (uint64, uint32) {
	ty := g.tt.Get(t)
	switch ty.Kind {
	case types.KBool:
		return 1, 1
	case types.KChar:
		return 4, 4
	case types.KInt:
		return uint64(ty.Bits) / 8, uint32(ty.Bits) / 8
	case types.KIntPtr:
		return 8, 8
	}
	l := g.layout(t)
	return l.Shape.Size, max(l.Shape.Align, 1)
}

// checkArgs raises an ICE when an argument's ABI differs from the callee
// parameter's: a type mismatch lower or mono let through would otherwise
// miscompile silently (see lower's note on receivers).
func (fg *fnGen) checkArgs(ls *lsig, args []value) {
	g := fg.g
	for i, v := range args {
		if i >= len(ls.params) {
			return
		}
		as, aa := g.sizeAlign(v.t)
		ps, pa := g.sizeAlign(ls.params[i])
		if as != ps || aa != pa || g.reprOf(v.t).kind != g.reprOf(ls.params[i]).kind {
			source.ICEf(fg.spanOf(fg.span), "codegen: argument %d is %s, the parameter %s", i+1,
				g.tt.TypeString(v.t, nil), g.tt.TypeString(ls.params[i], nil))
		}
	}
}

func (fg *fnGen) coldCallAttrs(attrs llvm.Attrs) llvm.Attrs {
	if !fg.coldBlock[mir.BlockID(fg.bi)] {
		return attrs
	}
	attrs = attrs.Without("alwaysinline")
	if !attrs.Has("cold") {
		attrs = attrs.Flag("cold")
	}
	return attrs
}

// finishCall makes the call and continues at the target. A fallible call
// checks the returned error code (preferring the ok branch statically when
// PGO data is absent): Direct returns read the tag and payload directly from
// returned registers without a stack temporary or memcpy when error offsets
// match, while sret falls back to a temporary. A never call is followed by
// unreachable.
func (fg *fnGen) finishCall(t *mir.Terminator, callee llvm.Value, fnTy llvm.Type, ls *lsig, args []value, destT types.TypeID, attrs llvm.Attrs, md ...llvm.Attach) {
	g, m := fg.g, fg.g.m
	if ls.result == types.Never {
		fg.callLowered(callee, fnTy, ls, args, nil, attrs, md...)
		fg.cur.Unreachable()
		return
	}
	if !t.HasErr {
		d, _ := fg.placeAddr(t.Dest)
		if g.reprOf(ls.result).kind == rZero {
			fg.callLowered(callee, fnTy, ls, args, nil, attrs, md...)
		} else {
			fg.callLowered(callee, fnTy, ls, args, &d, attrs, md...)
		}
		fg.cur.Br(fg.blocks[t.Target])
		return
	}
	l := g.layout(ls.result)
	directRet := ls.s.Ret.Kind == abi.Direct && !ls.sret && l.HasTag && l.Tag.Offset == 0 && l.Tag.Size == 4
	var rawRes llvm.Value
	var parts []llvm.Value
	var tmp addr
	var code llvm.Value
	if directRet {
		rawRes = fg.callRaw(callee, fnTy, ls, args, nil, attrs, md...)
		parts = fg.extractParts(rawRes, ls, true)
		if len(parts) > 0 && parts[0].Ty != m.Float() && parts[0].Ty != m.Double() && parts[0].Ty != m.Ptr() && parts[0].Ty.Bits() >= 32 {
			code = parts[0]
			if code.Ty.Bits() > 32 {
				code = fg.cur.Cast(llvm.Trunc, code, m.I(32))
			}
		} else {
			directRet = false
			tmp = fg.spillParts(ls.result, ls.s.Ret, ls.retArray, rawRes, parts)
			code = fg.cur.Load(m.I(32), fg.gep(tmp.v, l.Tag.Offset), alignAt(tmp.align, l.Tag.Offset), m.Metadata().NoUndef())
		}
	} else {
		tmp = fg.temp(ls.result)
		fg.callLowered(callee, fnTy, ls, args, &tmp, attrs, md...)
		code = fg.cur.Load(m.I(32), fg.gep(tmp.v, l.Tag.Offset), alignAt(tmp.align, l.Tag.Offset), m.Metadata().NoUndef())
	}
	counts := fg.edgeCounts(2)
	if counts == nil {
		counts = []uint64{2000, 1}
	}
	hasOk := g.reprOf(destT).kind != rZero
	okB := fg.edge(0, fg.blocks[t.Target])
	if hasOk {
		okB = fg.newBlock()
	}
	errB := fg.newBlock()
	// The error split's successors are Target (ok), then Err.Block.
	fg.cur.CondBr(fg.cur.ICmp(llvm.IEQ, code, m.ConstInt(m.I(32), 0)), okB, errB, fg.weights(counts)...)
	if hasOk {
		fg.cur = okB
		fg.bumpEdge(0)
		d, _ := fg.placeAddr(t.Dest)
		ok := g.variant(ls.result, 0)
		if len(ok.Fields) == 1 {
			off := ok.Fields[0].Offset
			if directRet {
				fg.storeOkFromParts(d, destT, off, ls.s.Ret, parts)
			} else {
				fg.store(d, fg.loadAt(addr{v: fg.gep(tmp.v, off), align: alignAt(tmp.align, off)}, destT))
			}
		}
		fg.cur.Br(fg.blocks[t.Target])
	}
	fg.cur = errB
	fg.bumpEdge(1)
	ea := fg.localAddr(t.Err.Error)
	et := fg.b.Locals[t.Err.Error].Type
	if directRet {
		fg.copyErrFromParts(ea, et, ls.result, ls.s.Ret, ls.retArray, rawRes, parts)
	} else {
		fg.copyErr(ea, et, tmp, ls.result)
	}
	fg.cur.Br(fg.blocks[t.Err.Block])
}

// partBitBytes is the width in bytes of a register part of LLVM type ty:
// iN, float, double, ptr or a vector such as <2 x float>.
func partBitBytes(m *llvm.Module, ty llvm.Type) uint64 {
	switch {
	case ty == m.Ptr() || ty == m.Double():
		return 8
	case ty == m.Float():
		return 4
	case ty.IsVector():
		return ty.Len() * partBitBytes(m, ty.Elem(0))
	}
	return uint64(ty.Bits()) / 8
}

// toIntPart is part v as an integer of its width, to shift and truncate.
func (fg *fnGen) toIntPart(v llvm.Value) llvm.Value {
	m := fg.g.m
	switch {
	case v.Ty == m.Ptr():
		return fg.cur.Cast(llvm.PtrToInt, v, m.I(64))
	case v.Ty == m.Float() || v.Ty == m.Double() || v.Ty.IsVector():
		return fg.cur.Cast(llvm.BitCast, v, m.I(8*int(partBitBytes(m, v.Ty))))
	}
	return v
}

func (fg *fnGen) spillParts(t types.TypeID, sl abi.Slot, retArray bool, res llvm.Value, parts []llvm.Value) addr {
	r := fg.g.reprOf(t)
	tmp := fg.tempBytes(max(r.size, partBytes(sl)), r.align)
	if retArray {
		fg.storeParts(tmp, t, sl, true, []llvm.Value{res})
	} else {
		fg.storeParts(tmp, t, sl, false, parts)
	}
	return tmp
}

func (fg *fnGen) storeOkFromParts(d addr, destT types.TypeID, off uint64, sl abi.Slot, parts []llvm.Value) {
	g, m := fg.g, fg.g.m
	stride := partStride(sl)
	r := g.reprOf(destT)
	if r.kind == rScalar {
		fg.storeScalar(d, r, fg.loadScalarFromParts(r, off, stride, parts))
		return
	}
	if g.tt.Get(destT).IsSliceLike() && off == stride && len(parts) >= 3 {
		md := fg.aliasMD(d)
		p := parts[1]
		if p.Ty != m.Ptr() {
			p = fg.cur.Cast(llvm.IntToPtr, fg.intTo(fg.toIntPart(p), false, m.I(64)), m.Ptr())
		}
		n := fg.intTo(fg.toIntPart(parts[2]), false, m.I(64))
		fg.cur.Store(p, d.v, alignAt(d.align, 0), md...)
		fg.cur.Store(n, fg.gep(d.v, 8), alignAt(d.align, 8), md...)
		return
	}
	fg.storeSliceOfParts(d, r.size, off, stride, parts)
}

func (fg *fnGen) loadScalarFromParts(r *repr, off, stride uint64, parts []llvm.Value) llvm.Value {
	m := fg.g.m
	k := 0
	remOff := off
	if stride > 0 {
		k = int(off / stride)
		remOff = off % stride
	}
	p := parts[k]
	if remOff == 0 && p.Ty == r.ssa {
		return p
	}
	iv := fg.toIntPart(p)
	if remOff != 0 {
		iv = fg.cur.Bin(llvm.LShr, iv, m.ConstInt(iv.Ty, 8*remOff), 0)
	}
	switch r.ssa {
	case m.Ptr():
		return fg.cur.Cast(llvm.IntToPtr, fg.intTo(iv, false, m.I(64)), m.Ptr())
	case m.Float():
		return fg.cur.Cast(llvm.BitCast, fg.intTo(iv, false, m.I(32)), m.Float())
	case m.Double():
		return fg.cur.Cast(llvm.BitCast, fg.intTo(iv, false, m.I(64)), m.Double())
	}
	if r.ssa.Bits() == 0 {
		return fg.cur.Cast(llvm.BitCast, fg.intTo(iv, false, m.I(8*int(r.size))), r.ssa)
	}
	return fg.intTo(iv, false, r.ssa)
}

func (fg *fnGen) storeSliceOfParts(d addr, dstSize, off, stride uint64, parts []llvm.Value) {
	m := fg.g.m
	md := fg.aliasMD(d)
	for k, p := range parts {
		pBytes := partBitBytes(m, p.Ty)
		pStart := stride * uint64(k)
		lo := max(pStart, off)
		hi := min(pStart+pBytes, off+dstSize)
		if lo >= hi {
			continue
		}
		chunkBytes := hi - lo
		dstOff := lo - off
		dstPtr := fg.gep(d.v, dstOff)
		dstAlign := alignAt(d.align, dstOff)
		if lo == pStart && chunkBytes == pBytes {
			fg.cur.Store(p, dstPtr, dstAlign, md...)
			continue
		}
		iv := fg.toIntPart(p)
		if lo > pStart {
			iv = fg.cur.Bin(llvm.LShr, iv, m.ConstInt(iv.Ty, 8*(lo-pStart)), 0)
		}
		if chunkBytes < pBytes {
			iv = fg.cur.Cast(llvm.Trunc, iv, m.I(8*int(chunkBytes)))
		}
		fg.cur.Store(iv, dstPtr, dstAlign, md...)
	}
}

func (fg *fnGen) copyErrFromParts(ea addr, et, u types.TypeID, sl abi.Slot, retArray bool, rawRes llvm.Value, parts []llvm.Value) {
	if fg.g.sameErrOffsets(u, et) {
		es, _ := fg.g.sizeAlign(et)
		fg.storeSliceOfParts(ea, es, 0, partStride(sl), parts)
		return
	}
	tmp := fg.spillParts(u, sl, retArray, rawRes, parts)
	fg.copyErr(ea, et, tmp, u)
}

func (g *packGen) sameErrOffsets(src, dst types.TypeID) bool {
	ls, ld := g.layout(src), g.layout(dst)
	if ls.Tag.Offset != ld.Tag.Offset || ls.Tag.Size != ld.Tag.Size {
		return false
	}
	for _, v := range ls.Variants {
		if v.Discr == 0 && g.tt.Kind(src) == types.KErrorUnion {
			continue
		}
		found := false
		for _, w := range ld.Variants {
			if w.Discr == v.Discr && len(w.Fields) == len(v.Fields) {
				found = true
				for i := range v.Fields {
					found = found && w.Fields[i].Offset == v.Fields[i].Offset
				}
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// loadAt reads a value of type t at a.
func (fg *fnGen) loadAt(a addr, t types.TypeID) value {
	r := fg.g.reprOf(t)
	v := value{t: t, kind: r.kind}
	switch r.kind {
	case rScalar:
		v.v = fg.loadScalar(a, r, false)
	case rAgg:
		v.a = a
	}
	return v
}

// copyErr copies the error side of the union at src (type u) into the
// error-set value at dst (type set): the code and the present error's
// payload, by one copy when every error sits at the same offsets in both,
// else per error after a switch on the code.
func (fg *fnGen) copyErr(dst addr, set types.TypeID, src addr, u types.TypeID) {
	fg.widenErrorSide(dst, set, value{t: u, kind: rAgg, a: src})
}
