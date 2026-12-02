// Why: verifies algebraic boundary summary extraction, anchored must-end
// proof, caller reconstruction, >64-parameter bitsets, 64-path cap, and
// BoundaryCoversFnType checks directly at the borrow package boundary.
//
// What: unit tests in summary_test.go for Pick, Set, field paths, >64 params,
// local escape preservation, global writes, MustEndOnSuccess, and E0608 cover.
//
// How: builds hand-crafted MIR bodies with kit and runs InferMustEnd,
// InferSummary, Check(InferBoundary), caller Check, and BoundaryCoversFnType.

package borrow

import (
	"fmt"
	"slices"
	"testing"

	"mk/internal/diag"
	"mk/internal/mir"
	"mk/internal/types"
)

func TestSummaryPickAndCallerReconstruction(t *testing.T) {
	t.Parallel()
	k := newKit(t)
	ri := refI32(k)
	s := k.fn("Pick", []types.Param{k.param("a", ri), k.param("b", ri), k.param("first", types.Bool)}, ri, types.EmptyErrors)
	m := k.body(s)
	tArm, fArm := m.block(), m.block()
	m.branch(cp(m.local(3)), tArm, fArm)
	m.at(tArm)
	m.set(0, use(cp(m.local(1))))
	m.ret(mir.ExitNormal)
	m.at(fArm)
	m.set(0, use(cp(m.local(2))))
	m.ret(mir.ExitNormal)

	env := k.env(s)
	env.InferBoundary = true
	res := Check(m.b, env)
	if len(res.Diags) != 0 {
		t.Fatalf("unexpected diags: %v", res.Diags)
	}
	bs := res.Boundary
	if bs == nil || res.HasLocalEscape {
		t.Fatalf("Pick Boundary=%v HasLocalEscape=%v", bs, res.HasLocalEscape)
	}
	if len(bs.Returns) != 1 || !bs.Returns[0].Whole {
		t.Fatalf("Pick Returns = %+v, want whole row", bs.Returns)
	}
	pair := bs.Returns[0].OriginPair
	if !pair.Shared.Has(bs.HeldOrigin(1)) || !pair.Shared.Has(bs.HeldOrigin(2)) {
		t.Fatalf("Pick missing H(1)/H(2): %+v", pair)
	}
	s.Boundary = bs

	// Caller passes &left and &right, writes left while Pick's result is still used.
	c := k.body(k.fn("Caller", nil, types.Void, types.EmptyErrors))
	left := c.user("left", types.I32, true)
	right := c.user("right", types.I32, true)
	c.set(left, use(imm(types.I32, 1)))
	c.set(right, use(imm(types.I32, 2)))
	ra := c.temp(ri)
	rb := c.temp(ri)
	c.set(ra, ref(c.local(left)))
	c.set(rb, ref(c.local(right)))
	out := c.user("out", ri, false)
	next := c.block()
	c.call(k.item("Pick"), nil, []mir.Arg{argCopy(c.local(ra)), argCopy(c.local(rb)), {Mode: mir.ArgCopy, Operand: imm(types.Bool, 1)}}, c.local(out), next)
	c.at(next)
	c.end(rb, ra)
	bad := c.set(left, use(imm(types.I32, 99))) // <- E0502 because out holds H(1) | H(2)
	c.callv("Use", []types.TypeID{types.I32}, argCopy(c.local(out)))
	c.end(out, right, left)
	c.ret(mir.ExitNormal)
	c.expect(t, c.check(t), diag.E0502, bad)
}

func TestSummarySetWritePathAndCallerLifetime(t *testing.T) {
	t.Parallel()
	k := newKit(t)
	ri := refI32(k)
	mri := k.tab.Mut(ri)
	k.structItem(k.main, "Slot", 0, false, false, field("r", mri))
	slotT := k.named("Slot")
	ms := k.tab.Mut(slotT)

	setSig := k.fn("Set", []types.Param{k.param("s", ms), k.param("v", ri)}, types.Void, types.EmptyErrors)
	m := k.body(setSig)
	m.assign(m.pl(1, deref(slotT), fld(0, mri), deref(ri)), use(cp(m.local(2))))
	m.ret(mir.ExitNormal)

	env := k.env(setSig)
	env.InferBoundary = true
	res := Check(m.b, env)
	if len(res.Diags) != 0 {
		t.Fatalf("unexpected Set diags: %v", res.Diags)
	}
	bs := res.Boundary
	if bs == nil || len(bs.Writes) != 1 || bs.Writes[0].Param != 1 || !slices.Equal(bs.Writes[0].Path, []uint32{0}) || !bs.Writes[0].Shared.Has(bs.HeldOrigin(2)) {
		t.Fatalf("Set Writes = %+v, want Write(1, [0]) <- H(2)", bs.Writes)
	}
	setSig.Boundary = bs

	// Caller puts a shorter-lived local referent into a longer-lived slot.
	c := k.body(k.fn("Caller", nil, types.Void, types.EmptyErrors))
	base := c.user("base", types.I32, false)
	c.set(base, use(imm(types.I32, 0)))
	tgt := c.user("tgt", ri, true)
	c.set(tgt, ref(c.local(base)))
	r0 := c.temp(mri)
	c.set(r0, mutRef(c.local(tgt)))
	sl := c.user("sl", slotT, true)
	c.set(sl, c.agg(mir.AggStruct, k.item("Slot"), slotT, mv(c.local(r0))))
	c.end(r0)
	v := c.user("v", types.I32, false)
	c.set(v, use(imm(types.I32, 7)))
	psl := c.temp(ms)
	pv := c.temp(ri)
	c.set(psl, mutRef(c.local(sl)))
	bad := c.set(pv, ref(c.local(v))) // <- E0505: &v outlives v when stored into sl.r
	c.callv("Set", nil, argMove(c.local(psl)), argCopy(c.local(pv)))
	c.end(pv, psl, v)
	c.callv("UseMut", []types.TypeID{slotT}, argMove(c.local(sl)))
	c.end(sl, tgt, base)
	c.ret(mir.ExitNormal)
	c.expect(t, c.check(t), diag.E0505, bad)
}

func TestSummaryDictionaryWideArityAndPathBudget(t *testing.T) {
	t.Parallel()
	k := newKit(t)
	ri := refI32(k)
	// 70 parameters (>64) test multi-word OriginBits round-trip and projection.
	params := make([]types.Param, 70)
	for i := range params {
		params[i] = k.param(fmt.Sprintf("p%d", i+1), ri)
	}
	sig := k.fn("Last70", params, ri, types.EmptyErrors)
	m := k.body(sig)
	m.set(0, use(cp(m.local(70))))
	m.ret(mir.ExitNormal)

	res := InferSummary(m.b, k.env(sig))
	if res.Boundary == nil || len(res.Boundary.Returns) != 1 || !res.Boundary.Returns[0].Shared.Has(res.Boundary.HeldOrigin(70)) {
		t.Fatalf("Last70 Boundary = %+v, want H(70)", res.Boundary)
	}

	// Build a struct with 40 2-step fields so 2*(40 fields) > 64 path budget.
	k.structItem(k.main, "Leaf", 0, false, false, field("a", ri), field("b", ri))
	leaf := k.named("Leaf")
	var flds []fieldSpec
	for i := range 40 {
		flds = append(flds, field(fmt.Sprintf("f%d", i), leaf))
	}
	k.structItem(k.main, "Big", 0, false, false, flds...)
	bigT := k.named("Big")
	wideSig := k.fn("WideDict", []types.Param{k.param("b", k.tab.Ref(bigT))}, ri, types.EmptyErrors)
	dict := InitBoundaryDictionary(k.env(wideSig))
	if len(dict.PathOrigins) != types.MaxBoundaryPathOrigins {
		t.Fatalf("PathOrigins len = %d, want %d cap", len(dict.PathOrigins), types.MaxBoundaryPathOrigins)
	}
}

func TestSummaryLocalEscapePreservedAndMustEndGrounded(t *testing.T) {
	t.Parallel()
	k := newKit(t)
	ri := refI32(k)
	// Returning a local stack reference keeps OriginIDLocal and triggers E0603.
	escSig := k.fn("Esc", nil, ri, types.EmptyErrors)
	em := k.body(escSig)
	n := em.user("n", types.I32, false)
	em.set(n, use(imm(types.I32, 1)))
	bad := em.set(0, ref(em.local(n)))
	em.end(n)
	em.ret(mir.ExitNormal)

	env := k.env(escSig)
	env.InferBoundary = true
	res := Check(em.b, env)
	if !res.HasLocalEscape || len(res.Boundary.Returns) != 1 || !res.Boundary.Returns[0].Shared.Has(types.OriginIDLocal) {
		t.Fatalf("expected OriginIDLocal in Esc summary, got HasLocal=%v Returns=%+v", res.HasLocalEscape, res.Boundary)
	}
	em.expect(t, res, diag.E0603, bad)

	// Anchored MustEndOnSuccess: Close wrapper proves ends(1), while ungrounded branch does not.
	closeSig := k.method("Res", "FreeIt", types.ByValue, k.Res, nil, types.Void, types.EmptyErrors)
	closeSig.Flows.Ends = []types.ParamIndex{1}
	wrapSig := k.fn("Wrap", []types.Param{k.param("r", k.Res)}, types.Void, types.EmptyErrors)
	wm := k.body(wrapSig)
	wm.callv("Res.FreeIt", nil, argMove(wm.local(1)))
	wm.ret(mir.ExitNormal)
	if got := InferMustEnd(wm.b, k.env(wrapSig)); !slices.Equal(got, []types.ParamIndex{1}) {
		t.Fatalf("InferMustEnd(Wrap) = %v, want [1]", got)
	}

	// Self-recursive without grounded non-cyclic path stays empty.
	recSig := k.fn("Rec", []types.Param{k.param("r", k.Res), k.param("c", types.Bool)}, types.Void, types.EmptyErrors)
	rm := k.body(recSig)
	tB, fB := rm.block(), rm.block()
	rm.branch(cp(rm.local(2)), tB, fB)
	rm.at(tB)
	rm.callv("Res.FreeIt", nil, argMove(rm.local(1)))
	rm.ret(mir.ExitNormal)
	rm.at(fB)
	rm.callv("Rec", nil, argMove(rm.local(1)), mir.Arg{Mode: mir.ArgCopy, Operand: imm(types.Bool, 0)})
	rm.ret(mir.ExitNormal)
	if got := InferMustEnd(rm.b, k.env(recSig)); len(got) != 0 {
		t.Fatalf("InferMustEnd(Rec) = %v, want empty on ungrounded recursive branch", got)
	}
}

func TestBoundaryCoversFnType(t *testing.T) {
	t.Parallel()
	k := newKit(t)
	ri := refI32(k)
	sig := k.fn("Helper", []types.Param{k.param("a", ri), k.param("b", ri)}, ri, types.EmptyErrors)
	bs := &types.BoundarySummary{NumParams: 2}
	bs.EnsureReturn(true, 0).Shared.Set(bs.HeldOrigin(1))
	bs.Canonicalize()

	fnNone := &types.FnType{Params: []types.FnParam{{Type: ri}, {Type: ri}}, Result: ri}
	fnFromA := &types.FnType{Params: []types.FnParam{{Type: ri}, {Type: ri}}, Result: ri, Sources: []types.Source{{Param: 1}}}
	facts := k.env(sig).Facts
	if BoundaryCoversFnType(k.tab, facts, sig, bs, nil, fnNone) {
		t.Fatal("BoundaryCoversFnType accepted H(1) into empty fn type")
	}
	if !BoundaryCoversFnType(k.tab, facts, sig, bs, nil, fnFromA) {
		t.Fatal("BoundaryCoversFnType rejected H(1) into from a fn type")
	}
	// WriteGlobal is never representable in any fn type.
	bsGlobal := &types.BoundarySummary{NumParams: 1}
	bsGlobal.WriteGlobal.Shared.Set(types.OriginIDStaticRO)
	if BoundaryCoversFnType(k.tab, facts, sig, bsGlobal, nil, nil) {
		t.Fatal("BoundaryCoversFnType accepted WriteGlobal into fn value")
	}
}

func TestSummaryRawViewGlobalAndSelfReachInference(t *testing.T) {
	t.Parallel()
	k := newKit(t)
	ri := refI32(k)
	mtxOpt := k.tab.Named(k.known.Mutex, []types.GenericArg{types.TypeArg(k.tab.Optional(ri))})
	k.mutViewStruct(k.main, "V", 0, false, field("p", k.tab.RawPtr(mtxOpt)))
	vT := k.named("V")

	// Constructing a mut view holding raw storage in an unannotated private
	// function with no raw parameter conservatively projects OriginIDGlobalWritable.
	mkVSig := k.fn("MakeV", nil, vT, types.EmptyErrors)
	vm := k.body(mkVSig)
	vm.set(0, vm.agg(mir.AggStruct, k.item("V"), vT, imm(k.tab.RawPtr(mtxOpt), 0)))
	vm.ret(mir.ExitNormal)
	vEnv := k.env(mkVSig)
	vEnv.InferBoundary = true
	vRes := Check(vm.b, vEnv)
	if len(vRes.Diags) != 0 {
		t.Fatalf("unexpected MakeV diags: %v", vRes.Diags)
	}
	if !boundaryHasGlobalWritable(vRes.Boundary) {
		t.Fatalf("MakeV Boundary = %+v, want OriginIDGlobalWritable", vRes.Boundary)
	}

	// Returning a safe parameter carrier (&Cell[&i32]) does not trigger resultGlobal.
	cellRef := k.tab.Ref(k.tab.Named(k.known.Cell, []types.GenericArg{types.TypeArg(ri)}))
	pickSig := k.fn("PickCell", []types.Param{k.param("c", cellRef)}, cellRef, types.EmptyErrors)
	pm := k.body(pickSig)
	pm.set(0, use(cp(pm.local(1))))
	pm.ret(mir.ExitNormal)
	pRes := InferSummary(pm.b, k.env(pickSig))
	pickSig.Boundary = pRes.Boundary
	if boundaryHasGlobalWritable(pickSig.Boundary) {
		t.Fatalf("PickCell Boundary = %+v, unexpected OriginIDGlobalWritable", pickSig.Boundary)
	}
	usePickSig := k.fn("UsePickCell", []types.Param{k.param("c", cellRef)}, cellRef, types.EmptyErrors)
	callerCell := k.body(usePickSig)
	dst := callerCell.user("dst", cellRef, false)
	next := callerCell.block()
	callerCell.call(k.item("PickCell"), nil, []mir.Arg{argCopy(callerCell.local(1))}, callerCell.local(dst), next)
	callerCell.at(next)
	cc := newChecker(callerCell.b, k.env(usePickSig))
	cc.setup()
	for bi := range callerCell.b.Blocks {
		if tTerm := &callerCell.b.Blocks[bi].Term; isCall(tTerm) {
			if cc.resultGlobal(tTerm, cc.peekFlows(tTerm)) {
				t.Fatal("resultGlobal(PickCell) = true, want false")
			}
		}
	}

	// Self-reach (csrConst) during InferBoundary records into inferSum without E0604.
	mi := k.tab.Mut(ri)
	k.structItem(k.main, "Pair", 0, false, false, field("a", mi), field("b", ri))
	pairT := k.named("Pair")
	optPair := k.tab.Optional(pairT)
	sinkSig := k.fn("HoldPair", []types.Param{k.param("h", k.tab.Mut(optPair)), k.param("x", pairT)}, types.Void, types.EmptyErrors)
	sinkSig.Params[1].Into = 1
	wrapSig := k.fn("WrapPair", []types.Param{k.param("a", mi), k.param("b", ri)}, types.Void, types.EmptyErrors)
	wm := k.body(wrapSig)
	cellLocal := wm.user("c", optPair, true)
	cellRefArg := wm.temp(k.tab.Mut(optPair))
	wm.set(cellLocal, wm.agg(mir.AggNone, types.NoItem, optPair))
	wm.set(cellRefArg, mutRef(wm.local(cellLocal)))
	tmp := wm.user("s", pairT, false)
	wm.set(tmp, wm.agg(mir.AggStruct, k.item("Pair"), pairT, mv(wm.local(1)), cp(wm.local(2))))
	wm.callv("HoldPair", nil, argMove(wm.local(cellRefArg)), argMove(wm.local(tmp)))
	wm.end(cellRefArg, cellLocal)
	wm.ret(mir.ExitNormal)
	wEnv := k.env(wrapSig)
	wEnv.InferBoundary = true
	wRes := Check(wm.b, wEnv)
	if len(wRes.Diags) != 0 {
		t.Fatalf("WrapPair unexpected diags under InferBoundary: %v", wRes.Diags)
	}
	if wRes.Boundary == nil || len(wRes.Boundary.Writes) == 0 || !wRes.Boundary.Writes[0].Shared.Has(wRes.Boundary.HeldOrigin(2)) {
		t.Fatalf("WrapPair Boundary = %+v, want inferred self-reach write H(2) -> 1", wRes.Boundary)
	}
}
