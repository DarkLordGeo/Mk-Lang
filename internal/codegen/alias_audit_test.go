// Why: !noalias, !invariant.load, readonly, and !nonnull/!align/niche lowering
// directly drive LLVM -O3 and ThinLTO optimizations; any unsound metadata on
// mut view structs, interior-mutable Cells, error variants, array-indexed
// headers, shared KeepRef[T] bodies, or empty niche carriers can silently
// miscompile programs under -O3 / ThinLTO.
//
// What: TestAliasAuditSoundnessNegative, TestAliasAuditAdversarialRuntimeO3,
// TestKeepRefSharedBoundsAudit, and TestNicheOptionalAndBothVariantOrdersAudit.
//
// How: builds MIR units covering MutView/Arena/Scope/dyn.Ref, Cell, ErrorSet,
// headerHeld array writes/reborrows, KeepRef[u64]+KeepRef[bool]+KeepRef[Empty],
// and 16B ?str/?[]T + 2-variant pointer niche enums in both variant orders;
// verifies emitted IR metadata and runs linked -O0 / -O3 / ThinLTO binaries.

package codegen

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/source"
	"mk/internal/types"
)

func emitEnv(t *testing.T, env Env, u *Unit, target types.Target, profile types.Profile) string {
	t.Helper()
	var b bytes.Buffer
	for _, f := range u.Funcs {
		if f.Body != nil {
			if err := f.Body.Validate(&mir.Env{Types: env.Table()}); err != nil {
				t.Fatalf("%s: %v", f.Symbol, err)
			}
		}
	}
	if _, err := EmitPack(u, 0, env, Config{Target: target, Profile: profile}, &b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

type auditFactsEnv struct {
	*testEnv
	custom map[types.TypeID]types.Facts
}

func newAuditFactsEnv() *auditFactsEnv {
	return &auditFactsEnv{
		testEnv: newTestEnv(),
		custom:  map[types.TypeID]types.Facts{},
	}
}

func (a *auditFactsEnv) Facts(t types.TypeID) types.Facts {
	if f, ok := a.custom[t]; ok {
		return f
	}
	return a.testEnv.Facts(t)
}

func assertParamNoNoaliasReadonly(t *testing.T, name, fnIR string, paramIdx int) {
	t.Helper()
	head := fnIR[:strings.IndexByte(fnIR, '\n')]
	lpar := strings.IndexByte(head, '(')
	rpar := strings.LastIndexByte(head, ')')
	if lpar < 0 || rpar <= lpar {
		t.Fatalf("%s malformed signature:\n%s", name, head)
	}
	args := strings.Split(head[lpar+1:rpar], ", ")
	if paramIdx >= len(args) {
		t.Fatalf("%s missing param %d in:\n%s", name, paramIdx, head)
	}
	if strings.Contains(args[paramIdx], "noalias") || strings.Contains(args[paramIdx], "readonly") {
		t.Errorf("%s param %d unexpectedly carries noalias/readonly:\n%s\nfull: %s", name, paramIdx, args[paramIdx], head)
	}
}

func assertNoScopedOrInvariantMD(t *testing.T, name, fnIR string) {
	t.Helper()
	for _, bad := range []string{"!alias.scope", "!noalias", "noalias.scope.decl", "!invariant.load"} {
		if strings.Contains(fnIR, bad) {
			t.Errorf("%s emitted forbidden metadata %q:\n%s", name, bad, fnIR)
		}
	}
}

func TestAliasAuditSoundnessNegative(t *testing.T) {
	t.Parallel()
	ae := newAuditFactsEnv()
	e := ae.testEnv

	// 1. mut view struct (with MutView facts & Freeze=true edge simulation!)
	mutViewT := viewStructT(e, "ArenaLike", true, false, types.I64, e.tt.MutSlice(types.U8))
	ae.custom[mutViewT] = types.Facts{Freeze: true, Carrier: true, View: true, MutView: true, LoanInterior: true, Interior: true, Allocator: true}

	// 2. Scope-like & dyn.Ref-like (LoanInterior=true even if Freeze=true)
	scopeLikeT := viewStructT(e, "ScopeLike", false, false, types.I64)
	ae.custom[scopeLikeT] = types.Facts{Freeze: true, Carrier: true, View: true, LoanInterior: true, Interior: true}

	// 3. Bare mut []MutView and []Cell slices (NO struct params in fn!)
	cellT := e.structT("CellI64", types.I64)
	e.noFreeze[cellT] = true
	ae.custom[cellT] = types.Facts{Freeze: false, Interior: true}

	// 4. ErrorSet containing CellI64 in error payload
	cellErrItem := e.errItem("CellErr", cellT)
	cellErrSet := e.tt.ErrorSet([]types.ErrorMember{{Item: cellErrItem}})
	euCellT := e.tt.ReturnType(types.I64, cellErrSet)
	wrapErrStruct := e.structT("WrapErrCell", euCellT, e.tt.MutSlice(types.U8))

	// 5. Inline [2]mut []u8 inside struct (ProjIndex on KArray MUST mark headerHeld!)
	c2 := types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, 2), Type: types.Int}
	arrMutSl := e.tt.Array(c2, e.tt.MutSlice(types.U8))
	arrStruct := e.structT("ArrSlices", arrMutSl, e.tt.MutSlice(types.U8))

	// Build negative kernels
	fMV := e.body(e.fn("RefMutView", []types.TypeID{e.tt.Ref(mutViewT), e.tt.Mut(types.I64)}, types.I64, 0))
	{
		sp := fMV.at(1, 1)
		fp := fMV.b.Place(1, mir.Projection{Kind: mir.ProjDeref, Type: mutViewT}, mir.Projection{Kind: mir.ProjField, A: 0, Type: types.I64})
		fMV.assign(fMV.b.Place(2, mir.Projection{Kind: mir.ProjDeref, Type: types.I64}), use(mir.Imm(types.I64, 7)), sp)
		fMV.assign(place(0), use(mir.Copy(fp)), sp)
		fMV.ret(sp)
	}

	fSc := e.body(e.fn("RefScope", []types.TypeID{e.tt.Ref(scopeLikeT), e.tt.Mut(types.I64)}, types.I64, 0))
	{
		sp := fSc.at(2, 1)
		fp := fSc.b.Place(1, mir.Projection{Kind: mir.ProjDeref, Type: scopeLikeT}, mir.Projection{Kind: mir.ProjField, A: 0, Type: types.I64})
		fSc.assign(fSc.b.Place(2, mir.Projection{Kind: mir.ProjDeref, Type: types.I64}), use(mir.Imm(types.I64, 8)), sp)
		fSc.assign(place(0), use(mir.Copy(fp)), sp)
		fSc.ret(sp)
	}

	// Bare mut []CellI64 + mut []CellI64 (previously !hasStruct skipped inlineFreezeSafe for KMutSlice!).
	fBareCell := e.body(e.fn("BareMutCells", []types.TypeID{e.tt.MutSlice(cellT), e.tt.MutSlice(cellT)}, types.I64, 0))
	{
		sp := fBareCell.at(3, 1)
		zeroIdx := fBareCell.local(types.Int)
		fBareCell.assign(place(zeroIdx), use(mir.Imm(types.Int, 0)), sp)
		pA := fBareCell.b.Place(1, mir.Projection{Kind: mir.ProjIndex, A: uint32(zeroIdx), Type: cellT}, mir.Projection{Kind: mir.ProjField, A: 0, Type: types.I64})
		pB := fBareCell.b.Place(2, mir.Projection{Kind: mir.ProjIndex, A: uint32(zeroIdx), Type: cellT}, mir.Projection{Kind: mir.ProjField, A: 0, Type: types.I64})
		fBareCell.assign(pB, use(mir.Imm(types.I64, 11)), sp)
		fBareCell.assign(place(0), use(mir.Copy(pA)), sp)
		fBareCell.ret(sp)
	}

	// Struct holding E!i64 with CellErr payload!
	fWrapErr := e.body(e.fn("WrapErrMut", []types.TypeID{e.tt.Mut(wrapErrStruct), e.tt.MutSlice(types.U8)}, types.U8, 0))
	{
		sp := fWrapErr.at(4, 1)
		zeroIdx := fWrapErr.local(types.Int)
		fWrapErr.assign(place(zeroIdx), use(mir.Imm(types.Int, 0)), sp)
		slB := fWrapErr.b.Place(1, mir.Projection{Kind: mir.ProjDeref, Type: wrapErrStruct},
			mir.Projection{Kind: mir.ProjField, A: 1, Type: e.tt.MutSlice(types.U8)},
			mir.Projection{Kind: mir.ProjIndex, A: uint32(zeroIdx), Type: types.U8})
		fWrapErr.assign(slB, use(mir.Imm(types.U8, 1)), sp)
		fWrapErr.assign(place(0), use(mir.Copy(fWrapErr.b.Place(2, mir.Projection{Kind: mir.ProjIndex, A: uint32(zeroIdx), Type: types.U8}))), sp)
		fWrapErr.ret(sp)
	}

	// Mut struct holding inline [2]mut []u8 where v.arr[idx] = s mutates header!
	fArrHold := e.body(e.fn("HeaderHeldKArrayWrite", []types.TypeID{e.tt.Mut(arrStruct), e.tt.MutSlice(types.U8)}, types.U8, 0))
	{
		sp := fArrHold.at(5, 1)
		idx := fArrHold.local(types.Int)
		fArrHold.assign(place(idx), use(mir.Imm(types.Int, 0)), sp)
		elemArr := fArrHold.b.Place(1, mir.Projection{Kind: mir.ProjDeref, Type: arrStruct},
			mir.Projection{Kind: mir.ProjField, A: 0, Type: arrMutSl},
			mir.Projection{Kind: mir.ProjIndex, A: uint32(idx), Type: e.tt.MutSlice(types.U8)})
		fArrHold.assign(elemArr, use(mir.Copy(place(2))), sp)
		slOut := fArrHold.b.Place(1, mir.Projection{Kind: mir.ProjDeref, Type: arrStruct},
			mir.Projection{Kind: mir.ProjField, A: 1, Type: e.tt.MutSlice(types.U8)},
			mir.Projection{Kind: mir.ProjIndex, A: uint32(idx), Type: types.U8})
		fArrHold.assign(place(0), use(mir.Copy(slOut)), sp)
		fArrHold.ret(sp)
	}

	u := unitOf(e, []*mir.Body{fMV.b, fSc.b, fBareCell.b, fWrapErr.b, fArrHold.b})
	for _, target := range []types.Target{types.X86_64Windows, types.X86_64Linux} {
		ll := emitEnv(t, ae, u, target, types.Release)
		for _, fnName := range []string{"mk.main.RefMutView", "mk.main.RefScope", "mk.main.BareMutCells", "mk.main.WrapErrMut", "mk.main.HeaderHeldKArrayWrite"} {
			txt := fnText(ll, fnName)
			assertNoScopedOrInvariantMD(t, target.Name+" "+fnName, txt)
		}
		assertParamNoNoaliasReadonly(t, target.Name+" RefMutView", fnText(ll, "mk.main.RefMutView"), 0)
		assertParamNoNoaliasReadonly(t, target.Name+" RefScope", fnText(ll, "mk.main.RefScope"), 0)
	}
}

func TestAliasAuditAdversarialRuntimeO3(t *testing.T) {
	t.Parallel()
	// Deliberately pass aliased &MutViewRaw + &Cell64 and aliased []Cell64 + []Cell64
	// sharing backing memory under clang -O3 and ThinLTO; verify interior writes via
	// raw.Write are observed cleanly without hoisted reload or readonly/noalias/invariant!
	ae := newAuditFactsEnv()
	e := ae.testEnv

	cellT := e.structT("Cell64", types.I64)
	e.noFreeze[cellT] = true
	ae.custom[cellT] = types.Facts{Freeze: false, Interior: true}

	mutViewT := viewStructT(e, "MutViewRaw", true, false, e.tt.RawPtr(types.I64))
	ae.custom[mutViewT] = types.Facts{Freeze: true, View: true, MutView: true, LoanInterior: true, Interior: true}
	rawWrite := e.fnIn("std.raw", "", "Write", []types.TypeID{e.tt.RawPtr(types.I64), types.I64}, types.Void, true)
	rawRead := e.fnIn("std.raw", "", "Read", []types.TypeID{e.tt.RawPtr(types.I64)}, types.I64, true)
	rawOfRef := e.fnIn("std.raw", "", "Of", []types.TypeID{e.tt.Ref(types.I64)}, e.tt.RawPtr(types.I64), true)

	// Part A: &MutViewRaw + &Cell64 aliasing the same Cell64 storage.
	advFn := e.body(e.fn("AdvMutViewAlias", []types.TypeID{e.tt.Ref(mutViewT), e.tt.Ref(cellT)}, types.I64, 0))
	{
		sp := advFn.at(1, 1)
		rp := advFn.b.Place(1, mir.Projection{Kind: mir.ProjDeref, Type: mutViewT}, mir.Projection{Kind: mir.ProjField, A: 0, Type: e.tt.RawPtr(types.I64)})
		before := advFn.local(types.I64)
		advFn.callTo(direct(rawRead), place(before), mir.NoLocal, sp, mir.Copy(rp))
		refField := advFn.local(e.tt.Ref(types.I64))
		advFn.assign(place(refField), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Shared,
			Place: advFn.b.Place(2, mir.Projection{Kind: mir.ProjDeref, Type: cellT}, mir.Projection{Kind: mir.ProjField, A: 0, Type: types.I64})}, sp)
		rawField := advFn.local(e.tt.RawPtr(types.I64))
		advFn.callTo(direct(rawOfRef), place(rawField), mir.NoLocal, sp, mir.Copy(place(refField)))
		voidL := advFn.local(types.Void)
		advFn.callTo(direct(rawWrite), place(voidL), mir.NoLocal, sp, mir.Copy(place(rawField)), mir.Imm(types.I64, 77))
		after := advFn.local(types.I64)
		advFn.callTo(direct(rawRead), place(after), mir.NoLocal, sp, mir.Copy(rp))
		advFn.assign(place(0), bin(mir.AddWrap, mir.Copy(place(before)), mir.Copy(place(after))), sp)
		advFn.ret(sp)
	}

	// Part B: []Cell64 + []Cell64 aliasing the same [1]Cell64 slice!
	advSl := e.body(e.fn("AdvSliceCellAlias", []types.TypeID{e.tt.Slice(cellT), e.tt.Slice(cellT)}, types.I64, 0))
	{
		sp := advSl.at(2, 1)
		idx := advSl.local(types.Int)
		advSl.assign(place(idx), use(mir.Imm(types.Int, 0)), sp)
		p0f := advSl.b.Place(1, mir.Projection{Kind: mir.ProjIndex, A: uint32(idx), Type: cellT}, mir.Projection{Kind: mir.ProjField, A: 0, Type: types.I64})
		before := advSl.local(types.I64)
		advSl.assign(place(before), use(mir.Copy(p0f)), sp)
		p1f := advSl.b.Place(2, mir.Projection{Kind: mir.ProjIndex, A: uint32(idx), Type: cellT}, mir.Projection{Kind: mir.ProjField, A: 0, Type: types.I64})
		rf := advSl.local(e.tt.Ref(types.I64))
		advSl.assign(place(rf), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Shared, Place: p1f}, sp)
		rp := advSl.local(e.tt.RawPtr(types.I64))
		advSl.callTo(direct(rawOfRef), place(rp), mir.NoLocal, sp, mir.Copy(place(rf)))
		v := advSl.local(types.Void)
		advSl.callTo(direct(rawWrite), place(v), mir.NoLocal, sp, mir.Copy(place(rp)), mir.Imm(types.I64, 77))
		after := advSl.local(types.I64)
		advSl.assign(place(after), use(mir.Copy(p0f)), sp)
		advSl.assign(place(0), bin(mir.AddWrap, mir.Copy(place(before)), mir.Copy(place(after))), sp)
		advSl.ret(sp)
	}

	drv := e.fn("DriveAdv", nil, types.I64, 0)
	e.items.Get(drv).Decl.(*types.FuncDecl).Sig.Extern = true
	d := e.body(drv)
	{
		sp := d.at(3, 1)
		cells := d.local(e.tt.Array(types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, 1), Type: types.Int}, cellT))
		c0 := d.b.Place(cells, mir.Projection{Kind: mir.ProjField, A: 0, Type: cellT})
		d.assign(c0, mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(cellT).Item, Ops: d.b.AddOperands(mir.Imm(types.I64, 11)), Type: cellT}, sp)
		sl1 := d.local(e.tt.Slice(cellT))
		d.assign(place(sl1), mir.Rvalue{Kind: mir.RvSlice, Borrow: mir.Shared, Place: place(cells)}, sp)
		sl2 := d.local(e.tt.Slice(cellT))
		d.assign(place(sl2), mir.Rvalue{Kind: mir.RvSlice, Borrow: mir.Shared, Place: place(cells)}, sp)
		resSl := d.local(types.I64)
		d.callTo(direct(advSl.item), place(resSl), mir.NoLocal, sp, mir.Copy(place(sl1)), mir.Copy(place(sl2))) // 11 + 77 = 88

		// Reset cell[0].f0 = 11 via rawWrite, then call AdvMutViewAlias(&mv, &cells[0])
		f0 := d.b.Place(cells, mir.Projection{Kind: mir.ProjField, A: 0, Type: cellT}, mir.Projection{Kind: mir.ProjField, A: 0, Type: types.I64})
		refF := d.local(e.tt.Ref(types.I64))
		d.assign(place(refF), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Shared, Place: f0}, sp)
		rp := d.local(e.tt.RawPtr(types.I64))
		d.callTo(direct(rawOfRef), place(rp), mir.NoLocal, sp, mir.Copy(place(refF)))
		v := d.local(types.Void)
		d.callTo(direct(rawWrite), place(v), mir.NoLocal, sp, mir.Copy(place(rp)), mir.Imm(types.I64, 11))

		mv := d.local(mutViewT)
		d.assign(place(mv), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(mutViewT).Item, Ops: d.b.AddOperands(mir.Copy(place(rp))), Type: mutViewT}, sp)
		rmv := d.local(e.tt.Ref(mutViewT))
		d.assign(place(rmv), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Shared, Place: place(mv)}, sp)
		rc := d.local(e.tt.Ref(cellT))
		d.assign(place(rc), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Shared, Place: c0}, sp)
		resMV := d.local(types.I64)
		d.callTo(direct(advFn.item), place(resMV), mir.NoLocal, sp, mir.Copy(place(rmv)), mir.Copy(place(rc))) // 11 + 77 = 88

		sum := d.local(types.I64)
		d.assign(place(sum), bin(mir.AddWrap, mir.Copy(place(resSl)), mir.Copy(place(resMV))), sp) // 176
		d.assign(place(0), bin(mir.SubWrap, mir.Copy(place(sum)), mir.Imm(types.I64, 176)), sp)
		d.ret(sp)
	}

	u := unitOf(e, []*mir.Body{advFn.b, advSl.b, d.b})
	for _, target := range runTargets {
		for _, releaseLTO := range []bool{false, true} {
			name := fmt.Sprintf("%s-lto=%v", target.Name, releaseLTO)
			t.Run(name, func(t *testing.T) {
				ll := emitEnv(t, ae, u, target, types.Release)
				dir := t.TempDir()
				osIR, kernel := harnessOS(target)
				harness := osIR + `
declare i64 @"mk.main.DriveAdv"() nounwind
define void @"mk.std.task.Start"(ptr %sp) noreturn nounwind {
  %r = call i64 @"mk.main.DriveAdv"()
  %ok = icmp eq i64 %r, 0
  br i1 %ok, label %pass, label %fail
pass:
  call void @h_exit(i32 0)
  unreachable
fail:
  %c = trunc i64 %r to i32
  call void @h_exit(i32 %c)
  unreachable
}
`
				sup := clangC(t, target, dir, "sup", supportLL(t, target), "-O2")
				mkOpt := "-O3"
				if releaseLTO {
					mkOpt = "-O3 -flto=thin"
				}
				mkObj := clangC(t, target, dir, "mk", ll, mkOpt)
				hObj := clangC(t, target, dir, "h", harness, "-O0")
				exe := linkExe(t, target, dir, []string{sup, mkObj, hObj}, linkOpts{kernel: kernel, release: releaseLTO})
				if _, code := runExe(t, target, exe, ""); code != 0 {
					t.Fatalf("adversarial alias failed (%s): exit %d", name, code)
				}
			})
		}
	}
}

func TestKeepRefSharedBoundsAudit(t *testing.T) {
	t.Parallel()
	// Canonical Funcs[0] is KeepRef[u64] (size 8, align 8); siblings KeepRef[bool] (size 1, align 1)
	// and KeepRef[Empty] (size 0, align 1) share Alias = 1!
	// Signature & body pointer loads MUST weaken align -> 1 and drop dereferenceable(8)!
	e := newTestEnv()
	emptyT := e.structT("Empty")
	fnU64 := e.item("KeepRef", types.KindFunc, &types.FuncDecl{Sig: types.Signature{
		Generics: []types.GenericParam{{Name: e.in.Intern("T")}},
		Params:   []types.Param{{Name: e.in.Intern("p"), Type: e.tt.Ref(e.tt.Param(0))}},
		Result:   e.tt.Ref(e.tt.Param(0)),
	}})
	canonB := mir.NewBody(fnU64, source.Span{File: 1, Start: 0, End: 1}, e.tt.Ref(types.U64))
	canonB.AddParam(e.tt.Ref(types.U64), e.in.Intern("p"), 0)
	canonB.AddBlock(mir.OriginBody, mir.NoDefer)
	tmp := canonB.AddLocal(mir.Local{Type: e.tt.Ref(types.U64), Kind: mir.LocalTemp})
	canonB.Blocks[0].Stmts = append(canonB.Blocks[0].Stmts,
		mir.Statement{Kind: mir.StAssign, Place: place(tmp), Rvalue: use(mir.Copy(place(1)))},
		mir.Statement{Kind: mir.StAssign, Place: place(0), Rvalue: use(mir.Copy(place(tmp)))},
	)
	canonB.Blocks[0].Term = mir.Terminator{Kind: mir.TermReturn}

	caller := e.fn("CallKeepRefs", nil, types.I64, 0)
	e.items.Get(caller).Decl.(*types.FuncDecl).Sig.Extern = true
	cb := e.body(caller)
	sp := cb.at(2, 1)
	vBool := cb.local(types.Bool)
	vEmpty := cb.local(emptyT)
	vU64 := cb.local(types.U64)
	rBool := cb.local(e.tt.Ref(types.Bool))
	rEmpty := cb.local(e.tt.Ref(emptyT))
	rU64 := cb.local(e.tt.Ref(types.U64))
	outB := cb.local(e.tt.Ref(types.Bool))
	outE := cb.local(e.tt.Ref(emptyT))
	outU := cb.local(e.tt.Ref(types.U64))
	cb.assign(place(vBool), use(mir.Imm(types.Bool, 1)), sp)
	cb.assign(place(vEmpty), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(emptyT).Item, Type: emptyT}, sp)
	cb.assign(place(vU64), use(mir.Imm(types.U64, 1234)), sp)
	cb.assign(place(rBool), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Shared, Place: place(vBool)}, sp)
	cb.assign(place(rEmpty), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Shared, Place: place(vEmpty)}, sp)
	cb.assign(place(rU64), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Shared, Place: place(vU64)}, sp)

	callKR := func(argTy types.TypeID, inL, outL mir.LocalID) {
		nxt := cb.newBlock()
		cb.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: fnU64, Args: cb.b.AddGenericArgs(types.TypeArg(argTy))}},
			Args:   cb.b.AddArgs(mir.Arg{Operand: mir.Copy(place(inL))}),
			Dest:   place(outL), Target: nxt, Span: sp})
		cb.cur = nxt
	}
	callKR(types.Bool, rBool, outB)
	callKR(emptyT, rEmpty, outE)
	callKR(types.U64, rU64, outU)
	_ = outE
	ldU := cb.b.Place(outU, mir.Projection{Kind: mir.ProjDeref, Type: types.U64})
	ldB := cb.b.Place(outB, mir.Projection{Kind: mir.ProjDeref, Type: types.Bool})
	cond := cb.local(types.Bool)
	cb.assign(place(cond), use(mir.Copy(ldB)), sp)
	bOk, bBad := cb.newBlock(), cb.newBlock()
	cb.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(cond)),
		Cases: cb.b.AddCases(mir.SwitchCase{Value: 1, Target: bOk}), Default: bBad, Span: sp})
	cb.cur = bOk
	diff := cb.local(types.U64)
	cb.assign(place(diff), bin(mir.SubWrap, mir.Copy(ldU), mir.Imm(types.U64, 1234)), sp)
	cb.assign(place(0), mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastTrunc, A: mir.Copy(place(diff)), Type: types.I64}, sp)
	cb.ret(sp)
	cb.cur = bBad
	cb.assign(place(0), use(mir.Imm(types.I64, 99)), sp)
	cb.ret(sp)

	u := &Unit{
		Funcs: []Func{
			{Symbol: "mk.main.KeepRef[u64]", Key: "main.KeepRef[u64]", Item: fnU64, Args: []types.GenericArg{types.TypeArg(types.U64)}, Body: canonB, Pack: 0},
			{Symbol: "mk.main.KeepRef[bool]", Key: "main.KeepRef[bool]", Item: fnU64, Args: []types.GenericArg{types.TypeArg(types.Bool)}, Pack: -1, Alias: 1},
			{Symbol: "mk.main.KeepRef[Empty]", Key: "main.KeepRef[Empty]", Item: fnU64, Args: []types.GenericArg{types.TypeArg(emptyT)}, Pack: -1, Alias: 1},
			{Symbol: "mk.main.CallKeepRefs", Key: "main.CallKeepRefs", Item: caller, Body: cb.b, Pack: 0},
		},
		Packs: [][]int{{0, 3}},
	}
	ll := emit(t, e, u, types.X86_64Linux, types.Release)
	krTxt := fnText(ll, "mk.main.KeepRef[u64]")
	head := krTxt[:strings.IndexByte(krTxt, '\n')]
	if strings.Contains(head, "dereferenceable(8)") || strings.Contains(head, "align 8") {
		t.Errorf("shared KeepRef[u64] retained unsafe dereferenceable(8)/align 8 with KeepRef[Empty]/KeepRef[bool]:\n%s", head)
	}
	if strings.Contains(krTxt, "!align") {
		t.Errorf("shared KeepRef[u64] body loads retained !align metadata:\n%s", krTxt)
	}
	for _, target := range runTargets {
		t.Run(target.Name, func(t *testing.T) {
			llT := emit(t, e, u, target, types.Release)
			dir := t.TempDir()
			osIR, kernel := harnessOS(target)
			harness := osIR + `
declare i64 @"mk.main.CallKeepRefs"() nounwind
define void @"mk.std.task.Start"(ptr %sp) noreturn nounwind {
  %r = call i64 @"mk.main.CallKeepRefs"()
  %ok = icmp eq i64 %r, 0
  br i1 %ok, label %pass, label %fail
pass:
  call void @h_exit(i32 0)
  unreachable
fail:
  call void @h_exit(i32 1)
  unreachable
}
`
			sup := clangC(t, target, dir, "sup", supportLL(t, target), "-O2")
			mkObj := clangC(t, target, dir, "mk", llT, "-O3")
			hObj := clangC(t, target, dir, "h", harness, "-O0")
			exe := linkExe(t, target, dir, []string{sup, mkObj, hObj}, linkOpts{kernel: kernel, release: true})
			if _, code := runExe(t, target, exe, ""); code != 0 {
				t.Fatalf("KeepRef O3 execution failed: %d", code)
			}
		})
	}
}

func TestNicheOptionalAndBothVariantOrdersAudit(t *testing.T) {
	t.Parallel()
	// Proves 16B ?str, ?[]u8 (`some("")`, `some([])`, Zeroed == none, const empty)
	// AND 2-variant pointer niche enums in BOTH variant orders (Empty first vs Empty second)
	// never confuse empty slice (nonnull ptr, len 0) with Empty/none (null ptr)!
	e := newTestEnv()
	slU8 := e.tt.Slice(types.U8)
	optStr := e.tt.Optional(types.Str)
	optSl := e.tt.Optional(slU8)

	// 2-variant pointer niche enums in BOTH variant orders!
	makeNicheEnum := func(name string, emptyFirst bool) types.TypeID {
		vEmpty := types.VariantDecl{Name: e.in.Intern("Empty"), Discr: 0}
		vHas := types.VariantDecl{Name: e.in.Intern("Has"), Discr: 1, Fields: []types.FieldDecl{{Name: e.in.Intern("f0"), Type: slU8}}}
		if !emptyFirst {
			vHas.Discr = 0
			vEmpty.Discr = 1
		}
		vs := []types.VariantDecl{vEmpty, vHas}
		if !emptyFirst {
			vs = []types.VariantDecl{vHas, vEmpty}
		}
		d := &types.EnumDecl{Variants: vs}
		id := e.item(name, types.KindEnum, d)
		tid := e.tt.Named(id, nil)
		// Populate explicit Niche layout matching check/shape pass:
		emptyIdx, carryIdx := 0, 1
		ed, cd := uint64(0), uint64(1)
		if !emptyFirst {
			emptyIdx, carryIdx = 1, 0
			ed, cd = 1, 0
		}
		vLayouts := make([]types.VariantLayout, 2)
		vLayouts[emptyIdx] = types.VariantLayout{Discr: ed}
		vLayouts[carryIdx] = types.VariantLayout{Discr: cd, Fields: []types.FieldLayout{{Offset: 0, Type: slU8}}}
		e.layouts[tid] = &types.Layout{
			Shape:    types.Shape{Size: 16, Align: 8, Kind: types.Plain, Carrier: true, Freeze: true},
			HasTag:   true,
			Tag:      types.TagLayout{Offset: 0, Size: 8, Niche: true},
			Variants: vLayouts,
		}
		return tid
	}
	fwdEnum := makeNicheEnum("OptSlFwd", true)
	revEnum := makeNicheEnum("OptSlRev", false)

	// Const empty slice [] with null bytes (to verify nonnullBytes repairs it!).
	emptySlConst := e.consts.Intern(types.ConstValue{Type: slU8, Align: 8, Bytes: make([]byte, 16)})
	zeroed := e.fnIn("std.mem", "", "Zeroed", nil, optSl, true)

	checkFn := e.fn("CheckNiches", nil, types.I64, 0)
	e.items.Get(checkFn).Decl.(*types.FuncDecl).Sig.Extern = true
	f := e.body(checkFn)
	sp := f.at(1, 1)

	discrIs := func(val mir.LocalID, want uint64, failCode uint64) {
		dv := f.local(types.U64)
		f.assign(place(dv), mir.Rvalue{Kind: mir.RvDiscriminant, Place: place(val)}, sp)
		c := f.local(types.Bool)
		f.assign(place(c), bin(mir.Eq, mir.Copy(place(dv)), mir.Imm(types.U64, want)), sp)
		bOk, bBad := f.newBlock(), f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(c)),
			Cases: f.b.AddCases(mir.SwitchCase{Value: 1, Target: bOk}), Default: bBad, Span: sp})
		f.cur = bBad
		f.assign(place(0), use(mir.Imm(types.I64, failCode)), sp)
		f.ret(sp)
		f.cur = bOk
	}

	// 1. some("") -> tag == 1
	o1 := f.local(optStr)
	f.assign(place(o1), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggSome, Ops: f.b.AddOperands(strConst(e, "")), Type: optStr}, sp)
	discrIs(o1, 1, 1)

	// 2. none (?str) -> tag == 0
	o2 := f.local(optStr)
	f.assign(place(o2), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggNone, Type: optStr}, sp)
	discrIs(o2, 0, 2)

	// 3. some(const empty []u8) -> tag == 1 (repaired ptr != null!)
	o3 := f.local(optSl)
	f.assign(place(o3), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggSome, Ops: f.b.AddOperands(mir.Const(slU8, emptySlConst)), Type: optSl}, sp)
	discrIs(o3, 1, 3)

	// 4. Zeroed[?[]u8]() -> tag == 0 (none)
	o4 := f.local(optSl)
	f.callTo(mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: zeroed, Args: f.b.AddGenericArgs(types.TypeArg(optSl))}},
		place(o4), mir.NoLocal, sp)
	discrIs(o4, 0, 4)

	// 5. Fwd enum: Empty (variant 0, discr 0) and Has([]) (variant 1, discr 1)
	fwdItem := e.tt.Get(fwdEnum).Item
	fE := f.local(fwdEnum)
	f.assign(place(fE), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggEnum, Item: fwdItem, Variant: 0, Type: fwdEnum}, sp)
	discrIs(fE, 0, 5)
	fH := f.local(fwdEnum)
	f.assign(place(fH), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggEnum, Item: fwdItem, Variant: 1, Ops: f.b.AddOperands(mir.Const(slU8, emptySlConst)), Type: fwdEnum}, sp)
	discrIs(fH, 1, 6)

	// 6. Rev enum: Has([]) (variant 0, discr 0) and Empty (variant 1, discr 1)
	revItem := e.tt.Get(revEnum).Item
	rH := f.local(revEnum)
	f.assign(place(rH), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggEnum, Item: revItem, Variant: 0, Ops: f.b.AddOperands(mir.Const(slU8, emptySlConst)), Type: revEnum}, sp)
	discrIs(rH, 0, 7)
	rE := f.local(revEnum)
	f.assign(place(rE), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggEnum, Item: revItem, Variant: 1, Type: revEnum}, sp)
	discrIs(rE, 1, 8)

	f.assign(place(0), use(mir.Imm(types.I64, 0)), sp)
	f.ret(sp)

	u := unitOf(e, []*mir.Body{f.b}, zeroed)
	for _, target := range runTargets {
		for _, tc := range []struct {
			name string
			prof types.Profile
			opt  string
			lto  bool
		}{
			{"O0", types.Dev, "-O0", false},
			{"ReleaseNoLTO", types.Release, "-O3", false},
			{"ReleaseThinLTO", types.Release, "-O3 -flto=thin", true},
		} {
			t.Run(target.Name+"-"+tc.name, func(t *testing.T) {
				ll := emit(t, e, u, target, tc.prof)
				dir := t.TempDir()
				osIR, kernel := harnessOS(target)
				harness := osIR + `
declare i64 @"mk.main.CheckNiches"() nounwind
define void @"mk.std.task.Start"(ptr %sp) noreturn nounwind {
  %r = call i64 @"mk.main.CheckNiches"()
  %ok = icmp eq i64 %r, 0
  br i1 %ok, label %pass, label %fail
pass:
  call void @h_exit(i32 0)
  unreachable
fail:
  %c = trunc i64 %r to i32
  call void @h_exit(i32 %c)
  unreachable
}
`
				sup := clangC(t, target, dir, "sup", supportLL(t, target), "-O2")
				mkObj := clangC(t, target, dir, "mk", ll, tc.opt)
				hObj := clangC(t, target, dir, "h", harness, "-O0")
				exe := linkExe(t, target, dir, []string{sup, mkObj, hObj}, linkOpts{kernel: kernel, release: tc.lto})
				if _, code := runExe(t, target, exe, ""); code != 0 {
					t.Fatalf("niche optional/enum check failed (%s %s): exit %d", target.Name, tc.name, code)
				}
			})
		}
	}
}
