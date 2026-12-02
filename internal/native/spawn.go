// Why: structured concurrency (scopes, s.go, the join at a scope's end and
// scope deadlines) compiles to calls of std.task's runtime; the native
// backend must emit them exactly as codegen does, block layout, thunk
// signature and error widening included, so a pack that spawns need not
// fall back to clang.
//
// What: spawnReason (what this backend cannot spawn), emitJoin (StJoin),
// emitSpawn (a TermCall with Spawn set), thunkFor and emitThunk (a spawned
// call's thunk), emitScopeIntrinsic (Io.Scope, Io.ScopeOf, Io.ScopeWith,
// Scope.Cancel, CancelAfter, Expired and Remaining) and widenErrSide.
//
// How: as codegen's spawn.go. A spawn stores the scope pointer and each
// argument in frame temporaries, calls std.task.SpawnAlloc(&s, size,
// align, site), copies each argument into the block at its natural
// alignment (a fn value first, for a call through one) and calls
// std.task.Spawn(&s, thunk, block). The thunk, of Mk type
// fn(*Io, *u8, *u8): bool, is a file-local function of the pack, one per
// (callee, scope error set); it copies the block's slots into temporaries,
// calls the callee and returns false, or, when the callee failed, widens
// the error into the scope's E!void at its third argument and returns true.
// As codegen's thunk subprogram, its line table is declared at the spawn
// that created it, and all its code is on that line (lines.go).

package native

import (
	"strconv"

	"mk/internal/mir"
	"mk/internal/source"
	"mk/internal/types"
)

// thunkKey identifies one thunk of a pack: a direct callee (fi >= 0) or a
// fn type (fi < 0), and the scope's error set.
type thunkKey struct {
	fi   int
	fn   types.TypeID
	errs types.ErrorSetID
}

// Scope intrinsics this backend lowers, by key, and the std.task entry
// each calls.
var scopeEntries = map[string]types.Key{
	"std.core.Io:Scope":          keyEnter,
	"std.core.Io:ScopeOf":        keyEnter,
	"std.core.Io:ScopeWith":      keyEnter,
	"std.core.Scope:Cancel":      keyCancel,
	"std.core.Scope:CancelAfter": keyCancelAfter,
	"std.core.Scope:Expired":     keyExpired,
	"std.core.Scope:Remaining":   keyRemaining,
}

// spawnReason is why this backend cannot lower spawn t, or "".
func (pe *packEmit) spawnReason(t *mir.Terminator) string {
	for _, k := range []types.Key{keySpawnAlloc, keySpawn} {
		if _, ok := pe.runtimeFunc(k); !ok {
			return "missing runtime entry " + k.String()
		}
	}
	switch t.Callee.Kind {
	case mir.CallDirect:
		it := pe.items.Get(t.Callee.Fn.Item)
		fd, ok := it.Decl.(*types.FuncDecl)
		if !ok {
			return "task spawn of a non-function"
		}
		if fd.Intrinsic {
			return "task spawn of an intrinsic"
		}
		if fd.Sig.Variadic {
			return "task spawn of a variadic function"
		}
	case mir.CallValue:
	default:
		return "task spawn of callee kind " + strconv.Itoa(int(t.Callee.Kind))
	}
	return ""
}

// scopePtrTo stores the address of scope local s's record into a new frame
// temporary: the local's own storage, or the pointer a &Scope local holds.
func (fe *fnEmit) scopePtrTo(s mir.LocalID) int32 {
	off := fe.allocTemp(8, 8)
	p := mir.LocalPlace(s)
	if fe.pe.tt.Kind(fe.b.Locals[s].Type) == types.KRef {
		fe.loadScalarOperand(mir.Copy(p), RAX)
	} else {
		fe.placeAddrReg(p, RAX)
	}
	fe.a.movStore(8, RBP, -off, RAX)
	return off
}

// scopeErrors is the error set E of Scope[E] (or &Scope[E]), EmptyErrors
// for the plain Scope.
func (pe *packEmit) scopeErrors(t types.TypeID) types.ErrorSetID {
	ty := pe.tt.Get(t)
	if ty.Kind == types.KRef {
		ty = pe.tt.Get(ty.Elem)
	}
	if ty.Kind == types.KNamed && len(ty.Args) == 1 && !ty.Args[0].IsConst && pe.tt.Kind(ty.Args[0].Type) == types.KErrorSet {
		return pe.tt.Get(ty.Args[0].Type).Errors
	}
	return types.EmptyErrors
}

// mustRuntime is runtimeFunc for an entry canEmitBody checked.
func (fe *fnEmit) mustRuntime(k types.Key) int {
	fi, ok := fe.pe.runtimeFunc(k)
	if !ok {
		source.ICEf(fe.spanOf(fe.span), "native: missing runtime entry %s", k)
	}
	return fi
}

// emitJoin lowers StJoin to std.task.Join(&s, cancel).
func (fe *fnEmit) emitJoin(st *mir.Statement) {
	sp := fe.scopePtrTo(st.Local)
	cancel := uint64(0)
	if st.Cancel {
		cancel = 1
	}
	fe.callStaged(fe.mustRuntime(keyJoin), []int32{sp, fe.stageImm(cancel)}, 0)
}

// emitSpawn lowers a TermCall with Spawn set (the file comment's steps). A
// spawned call has no error edge and no destination value.
func (fe *fnEmit) emitSpawn(t *mir.Terminator) {
	a, g := fe.a, fe.pe
	sp := fe.scopePtrTo(t.Spawn)
	key := thunkKey{fi: -1, errs: g.scopeErrors(fe.b.Locals[t.Spawn].Type)}
	var slots []types.TypeID
	var vals []mir.Operand
	args := fe.b.Args[t.Args.Start:t.Args.End()]
	switch t.Callee.Kind {
	case mir.CallDirect:
		cargs, _ := g.calleeArgs(fe.b, t)
		key.fi = g.funcIndex(t.Callee.Fn.Item, cargs)
		slots = g.funcSigOf(key.fi).params
	case mir.CallValue:
		key.fn = fe.operandType(t.Callee.Value)
		if g.tt.Kind(key.fn) != types.KFn {
			source.ICEf(fe.spanOf(t.Span), "native: s.go through %s", g.tt.TypeString(key.fn, nil))
		}
		slots = []types.TypeID{key.fn}
		for _, p := range g.tt.Get(key.fn).Fn.Params {
			slots = append(slots, p.Type)
		}
		vals = append(vals, t.Callee.Value)
	default:
		source.ICEf(fe.spanOf(t.Span), "native: s.go of callee kind %d", t.Callee.Kind)
	}
	for _, arg := range args {
		vals = append(vals, arg.Operand)
	}
	if len(vals) != len(slots) {
		source.ICEf(fe.spanOf(t.Span), "native: s.go with %d arguments for %d slots", len(vals), len(slots))
	}
	tmps := make([]int32, len(vals))
	for i, v := range vals {
		sz, al := g.sizeAlign(slots[i])
		tmps[i] = fe.allocTemp(max(sz, 8), max(al, 8))
		fe.storeOperandToSlot(v, RBP, -tmps[i])
	}
	offs, size, align := g.spawnBlock(slots)
	site := fe.stageAddr(fe.site())
	fe.callStaged(fe.mustRuntime(keySpawnAlloc), []int32{sp, fe.stageImm(size), fe.stageImm(uint64(align)), site}, 0)
	blk := fe.allocTemp(8, 8)
	a.movStore(8, RBP, -blk, RAX)
	for i := range vals {
		sz, _ := g.sizeAlign(slots[i])
		a.movLoad(8, R9, RBP, -blk)
		fe.copyBytes(R9, int32(offs[i]), RBP, -tmps[i], sz)
	}
	th := fe.stageAddr(fe.thunkFor(key, slots, offs))
	fe.callStaged(fe.mustRuntime(keySpawn), []int32{sp, th, blk}, 0)
	a.jmp(fe.labels[t.Target])
}

// spawnBlock is the layout of a spawned call's argument block: each slot
// in order at its natural alignment.
func (pe *packEmit) spawnBlock(ts []types.TypeID) (offs []uint64, size uint64, align uint32) {
	align = 1
	for _, t := range ts {
		s, a := pe.sizeAlign(t)
		a = max(a, 1)
		size = (size + uint64(a) - 1) / uint64(a) * uint64(a)
		offs = append(offs, size)
		size += s
		align = max(align, a)
	}
	return offs, size, align
}

// thunkFor is the symbol of the pack's thunk for key, emitted on first use.
// Its name is codegen's: the callee's symbol (or mk.go.fn) and ".go", with a
// counter for a scope error set, a fn value, or a name already taken.
func (fe *fnEmit) thunkFor(key thunkKey, slots []types.TypeID, offs []uint64) string {
	pe := fe.pe
	if sym, ok := pe.thunks[key]; ok {
		return sym
	}
	base := "mk.go.fn"
	if key.fi >= 0 {
		base = pe.unit.Funcs[key.fi].Symbol + ".go"
	}
	name := base
	n := len(pe.thunkSyms)
	if key.errs != types.EmptyErrors || key.fi < 0 {
		n++
		name = base + "." + strconv.Itoa(n)
	}
	for pe.defSyms[name] || pe.extSyms[name] {
		n++
		name = base + "." + strconv.Itoa(n)
	}
	pe.defSyms[name] = true
	if pe.thunks == nil {
		pe.thunks = map[thunkKey]string{}
	}
	pe.thunks[key] = name
	pe.thunkSyms = append(pe.thunkSyms, fe.emitThunk(name, key, slots, offs))
	return name
}

// thunkSig is the lowered signature of fn(*Io, *u8, *u8): bool.
func (pe *packEmit) thunkSig() *nativeSig {
	io := types.U8
	if id, ok := pe.items.ByKey(types.ItemKey("std.core", "Io")); ok {
		io = pe.tt.Named(id, nil)
	}
	return pe.lowerSig([]types.TypeID{pe.tt.RawPtr(io), pe.tt.RawPtr(types.U8), pe.tt.RawPtr(types.U8)}, 3, false, types.Bool)
}

// calleeFallible reports whether the thunk's callee can fail: its declared
// error set, or the fn type's, is not empty.
func (pe *packEmit) calleeFallible(key thunkKey, ns *nativeSig) bool {
	if pe.tt.Kind(ns.result) != types.KErrorUnion {
		return false
	}
	if key.fi < 0 {
		return pe.tt.Get(key.fn).Fn.Errors != types.EmptyErrors
	}
	fd, ok := pe.items.Get(pe.unit.Funcs[key.fi].Item).Decl.(*types.FuncDecl)
	return ok && fd.Sig.Errors != types.EmptyErrors
}

// emitThunk assembles the thunk name for key (the file comment's body).
func (fe *fnEmit) emitThunk(name string, key thunkKey, slots []types.TypeID, offs []uint64) *FuncSym {
	g := fe.pe
	tf := &Func{Symbol: name, Key: name, Item: fe.f.Item, Pack: g.p}
	te := &fnEmit{pe: g, f: tf, fi: -1, b: fe.b, sig: g.thunkSig(), a: newX64Asm(), win: fe.win, span: fe.span}
	if te.win {
		te.maxOut = 32
		te.localsEnd = win64SavedBytes
	}
	te.localsEnd = alignUp32Signed(te.localsEnd, 16)
	te.curTemp, te.maxTemp = te.localsEnd, te.localsEnd
	a := te.a

	blk := te.allocTemp(8, 8)
	errp := te.allocTemp(8, 8)
	a.movStore(8, RBP, -blk, te.sig.pLocs[1].gpRegs[0])
	a.movStore(8, RBP, -errp, te.sig.pLocs[2].gpRegs[0])

	var ns *nativeSig
	sym := ""
	fnOff := int32(0)
	first := 0
	if key.fi >= 0 {
		ns = g.funcSigOf(key.fi)
		sym = g.unit.Funcs[key.fi].Symbol
		g.markExtern(sym)
	} else {
		ft := g.tt.Get(key.fn)
		params := make([]types.TypeID, len(ft.Fn.Params))
		for i, p := range ft.Fn.Params {
			params[i] = p.Type
		}
		ns = g.lowerSig(params, len(params), false, g.tt.ReturnType(ft.Fn.Result, ft.Fn.Errors))
		fnOff = te.allocTemp(8, 8)
		a.movLoad(8, R9, RBP, -blk)
		a.movLoad(8, RAX, R9, int32(offs[0]))
		a.movStore(8, RBP, -fnOff, RAX)
		first = 1
	}
	argTmp := make([]int32, len(ns.pLocs))
	for i := range ns.pLocs {
		st := slots[first+i]
		sz, al := g.sizeAlign(st)
		sl := ns.s.Params[i]
		argTmp[i] = te.allocTemp(max(sz, sl.Size, 8), max(al, sl.Align, 8))
		a.movLoad(8, R9, RBP, -blk)
		te.copyBytes(RBP, -argTmp[i], R9, int32(offs[first+i]), sz)
	}
	rsz, ral := g.sizeAlign(ns.result)
	res := te.allocTemp(max(rsz, 24), max(ral, 8))
	te.needOut(ns.outSize)
	te.passStaged(ns, argTmp, res)
	if key.fi >= 0 {
		a.callSym(sym)
	} else {
		a.movLoad(8, R11, RBP, -fnOff)
		a.callReg(R11)
	}
	switch {
	case ns.result == types.Never:
		a.ud2()
	case !g.calleeFallible(key, ns):
		te.retBool(false)
	default:
		if !ns.sret {
			te.spillDirectReturn(ns.s.Ret, RBP, -res)
		}
		l := g.layout(ns.result)
		okLbl := a.newLabel()
		a.movLoad(4, RAX, RBP, -res+int32(l.Tag.Offset))
		a.testRR(32, RAX, RAX)
		a.jcc(CCE, okLbl)
		if key.errs != types.EmptyErrors {
			te.widenErrSide(errp, g.tt.ErrorUnion(key.errs, types.Void), ns.result, res)
		}
		te.retBool(true)
		a.bind(okLbl)
		te.retBool(false)
	}
	code, relocs, prologLen, shift := te.assemble()
	return &FuncSym{
		Name:      name,
		Code:      code,
		Relocs:    relocs,
		Align:     16,
		Hidden:    true,
		Local:     true,
		PrologLen: prologLen,
		HasFrame:  true,
		RowKind:   rowOther,
		RowSym:    "mk.fr." + name,
		Lines:     te.linesAt(fe.spanOf(fe.span), shift),
	}
}

// retBool returns the bool constant b and leaves the frame.
func (fe *fnEmit) retBool(b bool) {
	a := fe.a
	v := uint64(0)
	if b {
		v = 1
	}
	a.movImm64(RAX, v)
	if fe.win {
		a.movLoad(8, RDI, RBP, -8)
		a.movLoad(8, RSI, RBP, -16)
	}
	a.leave()
	a.ret()
}

// widenErrSide writes the error of the E1!T at rbp - srcOff (srcT, its tag
// not 0) into the E!void dt the pointer in frame slot dstPtr addresses: its
// tag and the matching variant's fields, at dt's offsets, as codegen's
// widenErrorSide does.
func (fe *fnEmit) widenErrSide(dstPtr int32, dt, srcT types.TypeID, srcOff int32) {
	a, g := fe.a, fe.pe
	ls, ld := g.layout(srcT), g.layout(dt)
	errVariant := func(v types.VariantLayout) bool { return v.Discr != 0 }
	same := ls.Tag.Offset == ld.Tag.Offset && ls.Tag.Size == ld.Tag.Size
	for _, v := range ls.Variants {
		if !errVariant(v) {
			continue
		}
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
		a.movLoad(8, R9, RBP, -dstPtr)
		fe.copyBytes(R9, 0, RBP, -srcOff, min(ls.Shape.Size, ld.Shape.Size))
		return
	}
	a.movLoad(4, RAX, RBP, -srcOff+int32(ls.Tag.Offset))
	a.movLoad(8, R9, RBP, -dstPtr)
	a.movStore(4, R9, int32(ld.Tag.Offset), RAX)
	done := a.newLabel()
	for _, v := range ls.Variants {
		if !errVariant(v) {
			continue
		}
		var to types.VariantLayout
		for _, w := range ld.Variants {
			if w.Discr == v.Discr {
				to = w
			}
		}
		if len(to.Fields) != len(v.Fields) {
			source.ICEf(fe.spanOf(fe.span), "native: %s does not hold every error of %s", g.tt.TypeString(dt, nil), g.tt.TypeString(srcT, nil))
		}
		next := a.newLabel()
		a.movLoad(4, RAX, RBP, -srcOff+int32(ls.Tag.Offset))
		a.movImm64(RCX, v.Discr)
		a.cmpRR(32, RAX, RCX)
		a.jcc(CCNE, next)
		for i, f := range v.Fields {
			fsz, _ := g.sizeAlign(f.Type)
			a.movLoad(8, R9, RBP, -dstPtr)
			fe.copyBytes(R9, int32(to.Fields[i].Offset), RBP, -srcOff+int32(f.Offset), fsz)
		}
		a.jmp(done)
		a.bind(next)
	}
	a.bind(done)
}

// emitScopeIntrinsic lowers Io.Scope, Io.ScopeOf[E] and Io.ScopeWith to
// std.task.Enter(&dest, io, limit, stack, err_size, site), and the other
// scope intrinsics (Cancel, CancelAfter, Expired, Remaining) to a call of
// the std.task entry of the same name with the same arguments, its result
// into Dest. Enter's limit is 0 for Scope and ScopeOf, and for ScopeWith
// l.tasks when it is at least 1, else -1 (Enter panics); err_size is the
// size of E!void for Scope[E], else 0.
func (fe *fnEmit) emitScopeIntrinsic(key string, t *mir.Terminator, args []mir.Arg) {
	a, g := fe.a, fe.pe
	fi := fe.mustRuntime(scopeEntries[key])
	if scopeEntries[key] != keyEnter {
		ns := g.funcSigOf(fi)
		sym := g.unit.Funcs[fi].Symbol
		g.markExtern(sym)
		fe.invokeCall(ns, sym, false, RegNone, args, t, fe.b.PlaceType(t.Dest))
		return
	}
	ns := g.funcSigOf(fi)
	if len(ns.params) != 6 {
		source.ICEf(fe.spanOf(t.Span), "native: std.task.Enter has %d parameters, want 6", len(ns.params))
	}
	dest := fe.allocTemp(8, 8)
	fe.placeAddrReg(t.Dest, RAX)
	a.movStore(8, RBP, -dest, RAX)
	ioT := ns.params[1]
	isz, ial := g.sizeAlign(ioT)
	io := fe.allocTemp(max(isz, ns.s.Params[1].Size, 8), max(ial, 8))
	fe.storeOperandToSlot(args[0].Operand, RBP, -io)

	stackT := ns.params[3]
	ssz, sal := g.sizeAlign(stackT)
	stack := fe.allocTemp(max(ssz, ns.s.Params[3].Size, 8), max(sal, 8))
	limit := fe.allocTemp(8, 8)
	if key == "std.core.Io:ScopeWith" {
		lt := fe.operandType(args[1].Operand)
		lsz, lal := g.sizeAlign(lt)
		lim := fe.allocTemp(max(lsz, 8), max(lal, 8))
		fe.storeOperandToSlot(args[1].Operand, RBP, -lim)
		fs := g.layout(lt).Fields
		if len(fs) != 2 {
			source.ICEf(fe.spanOf(t.Span), "native: Limits has %d fields, want tasks and stack", len(fs))
		}
		// limit = tasks >= 1 ? tasks : -1
		a.movLoad(8, RAX, RBP, -lim+int32(fs[0].Offset))
		a.movImm64(RCX, ^uint64(0))
		a.cmpImm(64, RAX, 1)
		a.cmov(CCL, RAX, RCX)
		a.movStore(8, RBP, -limit, RAX)
		fe.copyBytes(RBP, -stack, RBP, -lim+int32(fs[1].Offset), ssz)
	} else {
		a.movStoreImm(8, RBP, -limit, 0)
		// StackSize.Default: variant 0's tag, the rest zero.
		fe.zeroBytes(RBP, -stack, max(ssz, 8))
		l := g.layout(stackT)
		if r := g.reprOf(stackT); r.kind == rScalar {
			a.movImm64(RAX, l.Variants[0].Discr)
			a.movStore(r.bytes, RBP, -stack, RAX)
		} else {
			a.movImm64(RAX, l.Variants[0].Discr)
			a.movStore(int(l.Tag.Size), RBP, -stack+int32(l.Tag.Offset), RAX)
		}
	}
	errSize := uint64(0)
	if es := g.scopeErrors(fe.b.PlaceType(t.Dest)); es != types.EmptyErrors {
		errSize, _ = g.sizeAlign(g.tt.ErrorUnion(es, types.Void))
	}
	site := fe.stageAddr(fe.site())
	fe.callStaged(fi, []int32{dest, io, limit, stack, fe.stageImm(errSize), site}, 0)
	a.jmp(fe.labels[t.Target])
}
