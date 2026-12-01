// Why: generic specialization sharing must collapse phantom type parameters
// and identical-ABI non-carrier &T instances without compromising debug info,
// TypeKey, if-is type tests, carrier facts, or parallel determinism.
//
// What: TestPolymorphizePhantom, TestPolymorphizeNonCarrierRef,
// TestPolymorphizeRejections, TestPolymorphizeHopcroftCalleeSplit,
// TestMonoParallelDeterminism, and TestMonoEdgeProviderPrefetch.
//
// How: builds synthetic MIR worlds in internal/mono to exercise each sharing
// and rejection invariant and runs Collect across sequential, parallel, and
// edge-prefetching configurations.

package mono

import (
	"bytes"
	"fmt"
	"runtime"
	"slices"
	"sync"
	"testing"

	"mk/internal/diag"
	"mk/internal/iface"
	"mk/internal/mir"
	"mk/internal/source"
	"mk/internal/types"
)

func refLocal(mb *fb, elem types.TypeID) mir.Operand {
	v := mb.temp(elem)
	p := mb.temp(mb.w.tab.Ref(elem))
	mb.assign(p, mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Shared, Place: mb.b.Place(v)})
	return copyOf(mb.b, p)
}

type polyWorld struct {
	*world
	carrierTypes map[types.TypeID]bool
	shapes       map[types.TypeID]types.Shape
	edges        map[types.ItemID][]iface.CallEdge
	prefetched   []types.ItemID
	prefMu       sync.Mutex
}

func newPolyWorld() *polyWorld {
	return &polyWorld{
		world:        newWorld(),
		carrierTypes: map[types.TypeID]bool{},
		shapes:       map[types.TypeID]types.Shape{},
		edges:        map[types.ItemID][]iface.CallEdge{},
	}
}

func (p *polyWorld) Layout(t types.TypeID) *types.Layout {
	if s, ok := p.shapes[t]; ok {
		return &types.Layout{Shape: s}
	}
	base := p.world.Layout(t)
	ty := p.tab.Get(t)
	if ty.Kind == types.KRef || ty.Kind == types.KMut || ty.Kind == types.KSlice || ty.Kind == types.KMutSlice || ty.Kind == types.KStr || p.carrierTypes[t] {
		base.Shape.Carrier = true
		base.Shape.Kind = types.Unique
		return base
	}
	if ty.Kind == types.KNamed && ty.Item != types.NoItem && p.carrierTypes[t] {
		base.Shape.Carrier = true
		base.Shape.Kind = types.Unique
		return base
	}
	base.Shape.Kind = types.Plain
	base.Shape.Freeze = true
	base.Shape.Send = true
	base.Shape.Share = true
	if ty.Kind == types.KRef {
		base.Shape.Carrier = true
		base.Shape.ABI = types.AbiClass{Kind: types.AbiDirect, Count: 1}
	}
	return base
}

func (p *polyWorld) FuncEdges(id types.ItemID) ([]iface.CallEdge, bool) {
	es, ok := p.edges[id]
	return es, ok
}

func (p *polyWorld) Prefetch(ids []types.ItemID) {
	p.prefMu.Lock()
	p.prefetched = append(p.prefetched, ids...)
	p.prefMu.Unlock()
}

func TestPolymorphizePhantom(t *testing.T) {
	w := newPolyWorld()
	p0 := w.tab.Param(0)
	ph := w.fn("Phantom", 1, []types.TypeID{types.Int}, types.Int)
	fb := w.body(ph)
	fb.assign(mir.ReturnLocal, mir.Rvalue{Kind: mir.RvUse, A: mir.Imm(types.Int, 42)})
	fb.ret()

	takenFn := w.fn("TakeFn", 1, []types.TypeID{types.Int}, types.Int)
	tf := w.body(takenFn)
	tf.assign(mir.ReturnLocal, mir.Rvalue{Kind: mir.RvUse, A: copyOf(tf.b, 1)})
	tf.ret()

	main := w.fn("Main", 0, nil, types.Void)
	mb := w.body(main)
	retI := mb.temp(types.Int)
	for _, argTy := range []types.TypeID{types.I8, types.I64, types.Bool, types.Str, w.tab.Ref(types.Int)} {
		mb.call(ph, []types.GenericArg{ty(argTy)}, retI, arg(mir.Imm(types.Int, 1)))
	}
	// First instance direct call, second address-taken: canonical keeps AddrTaken.
	mb.call(takenFn, []types.GenericArg{ty(types.I8)}, retI, arg(mir.Imm(types.Int, 2)))
	fnTmp := mb.temp(w.tab.Fn(types.FnType{Params: []types.FnParam{{Type: types.Int}}, Result: types.Int}))
	mb.assign(fnTmp, mir.Rvalue{Kind: mir.RvFnRef, Fn: mir.FnRef{Item: takenFn, Args: mb.b.AddGenericArgs(ty(types.U64))}})
	mb.ret()

	in, ds := w.world.collect(t, Options{}, mainRoot(main))
	if len(ds) > 0 {
		t.Fatalf("unexpected diagnostics: %v", ds)
	}
	_ = in
	var inPoly *Instances
	if ie := source.Guard("poly", source.Span{}, func() { inPoly, ds = Collect(w, []Root{mainRoot(main)}, Options{Validate: true}) }); ie != nil {
		t.Fatal(ie)
	}
	if len(ds) > 0 {
		t.Fatalf("unexpected diagnostics: %v", ds)
	}

	var phantoms []*Instance
	var takens []*Instance
	for i := range inPoly.List {
		switch inPoly.List[i].Item {
		case ph:
			phantoms = append(phantoms, &inPoly.List[i])
		case takenFn:
			takens = append(takens, &inPoly.List[i])
		}
	}
	if len(phantoms) != 5 {
		t.Fatalf("want 5 Phantom instances in List, got %d", len(phantoms))
	}
	canonCount := 0
	for _, inst := range phantoms {
		if inst.ShareOf == 0 {
			canonCount++
		} else if inPoly.List[inst.ShareOf-1].Item != ph {
			t.Fatalf("Phantom ShareOf points to wrong item")
		}
	}
	if canonCount != 1 {
		t.Fatalf("want exactly 1 canonical Phantom body, got %d", canonCount)
	}
	if len(takens) != 2 {
		t.Fatalf("want 2 TakeFn instances, got %d", len(takens))
	}
	// Verify AddrTaken propagated to canonical TakeFn.
	canonIdx := -1
	for _, inst := range takens {
		if inst.ShareOf == 0 {
			if !inst.AddrTaken {
				t.Fatalf("canonical TakeFn must inherit AddrTaken from shared instance")
			}
			canonIdx++
		}
	}
	if canonIdx != 0 {
		t.Fatalf("want 1 canonical TakeFn, got %d", canonIdx+1)
	}
	packs := Partition(w, inPoly, Options{})
	var phMembers int
	for _, pk := range packs {
		for _, fi := range pk.Members {
			if inPoly.List[fi].Item == ph {
				phMembers++
			}
		}
	}
	if phMembers != 1 {
		t.Fatalf("Partition included %d Phantom bodies, want 1", phMembers)
	}
	_ = p0
}

func TestPolymorphizeNonCarrierRef(t *testing.T) {
	w := newPolyWorld()
	p0 := w.tab.Param(0)
	refFn := w.fn("RefId", 1, []types.TypeID{w.tab.Ref(p0)}, w.tab.Ref(p0))
	fb := w.body(refFn)
	fb.assign(mir.ReturnLocal, mir.Rvalue{Kind: mir.RvUse, A: copyOf(fb.b, 1)})
	fb.ret()

	carrier := w.items.AddItem(&types.Item{Module: w.mod, Key: types.ItemKey("m", "Cell"), Name: w.in.Intern("Cell"), Kind: types.KindStruct, Decl: &types.StructDecl{}})
	carrierTy := w.tab.Named(carrier, nil)
	w.carrierTypes[carrierTy] = true

	plainS := w.items.AddItem(&types.Item{Module: w.mod, Key: types.ItemKey("m", "Plain"), Name: w.in.Intern("Plain"), Kind: types.KindStruct, Decl: &types.StructDecl{}})
	plainTy := w.tab.Named(plainS, nil)

	main := w.fn("Main", 0, nil, types.Void)
	mb := w.body(main)
	for _, argTy := range []types.TypeID{types.I8, types.I64, types.Bool, plainTy, carrierTy, types.Str} {
		rt := w.tab.Ref(argTy)
		mb.call(refFn, []types.GenericArg{ty(argTy)}, mb.temp(rt), arg(refLocal(mb, argTy)))
	}
	mb.ret()

	var in *Instances
	var ds []*diag.Diagnostic
	if ie := source.Guard("poly", source.Span{}, func() { in, ds = Collect(w, []Root{mainRoot(main)}, Options{Validate: true}) }); ie != nil {
		t.Fatal(ie)
	}
	if len(ds) > 0 {
		t.Fatalf("diags: %v", ds)
	}

	shared := map[types.TypeID]int{}
	for i := range in.List {
		inst := &in.List[i]
		if inst.Item != refFn {
			continue
		}
		a := inst.Args[0].Type
		rep := i
		if inst.ShareOf > 0 {
			rep = inst.ShareOf - 1
		}
		shared[a] = rep
	}
	// Non-carrier Freeze types i8, i64, bool, plainTy must all share one body.
	wantRep := shared[types.I8]
	for _, a := range []types.TypeID{types.I64, types.Bool, plainTy} {
		if shared[a] != wantRep {
			t.Errorf("non-carrier &%v rep %d != &i8 rep %d", a, shared[a], wantRep)
		}
	}
	// Carrier Cell and str must NOT share with non-carrier &i8.
	if shared[carrierTy] == wantRep {
		t.Errorf("carrier &Cell shared body with &i8")
	}
	if shared[types.Str] == wantRep {
		t.Errorf("carrier &str shared body with &i8")
	}

	// Verify Debug: true disables polymorphization completely.
	var inDbg *Instances
	if ie := source.Guard("dbg", source.Span{}, func() {
		inDbg, _ = Collect(w, []Root{mainRoot(main)}, Options{Validate: true, Debug: true})
	}); ie != nil {
		t.Fatal(ie)
	}
	for i := range inDbg.List {
		if inDbg.List[i].ShareOf != 0 {
			t.Fatalf("Debug: true must leave ShareOf == 0, got %d", inDbg.List[i].ShareOf)
		}
	}
}

func TestPolymorphizeRejections(t *testing.T) {
	w := newPolyWorld()
	p0 := w.tab.Param(0)

	// 1. Function using `if T is ...` (RvTypeIs / TermTypeTest).
	isFn := w.fn("IsTest", 1, []types.TypeID{w.tab.Ref(p0)}, types.Bool)
	ib := w.body(isFn)
	ib.assign(mir.ReturnLocal, mir.Rvalue{Kind: mir.RvTypeIs, Param: 0, Type: types.I64})
	ib.ret()

	// 2. Function calling std.dyn.erased.Key[T]().
	keyItem := w.items.AddItem(&types.Item{Module: w.mod, Key: types.KeyFromString("std.dyn.erased.Key"), Name: w.in.Intern("Key"), Kind: types.KindFunc,
		Decl: &types.FuncDecl{Sig: types.Signature{Generics: []types.GenericParam{{Name: w.in.Intern("T")}}, OwnGenerics: 1, Result: types.U64}, Bodiless: true}})
	tkFn := w.fn("UseKey", 1, []types.TypeID{w.tab.Ref(p0)}, types.U64)
	tkb := w.body(tkFn)
	tkb.call(keyItem, []types.GenericArg{ty(p0)}, mir.ReturnLocal)
	tkb.ret()

	// 3. Function dereferencing &T (ProjDeref).
	derefFn := w.fn("DerefRef", 1, []types.TypeID{w.tab.Ref(p0)}, p0)
	db := w.body(derefFn)
	dp := uint32(len(db.b.Projections))
	db.b.Projections = append(db.b.Projections, mir.Projection{Kind: mir.ProjDeref, Type: p0})
	db.assign(mir.ReturnLocal, mir.Rvalue{Kind: mir.RvUse, A: mir.Copy(mir.Place{Local: 1, Proj: mir.Range{Start: dp, Len: 1}})})
	db.ret()

	main := w.fn("Main", 0, nil, types.Void)
	mb := w.body(main)
	for _, argTy := range []types.TypeID{types.I32, types.I64} {
		op := refLocal(mb, argTy)
		mb.call(isFn, []types.GenericArg{ty(argTy)}, mb.temp(types.Bool), arg(op))
		mb.call(tkFn, []types.GenericArg{ty(argTy)}, mb.temp(types.U64), arg(op))
		mb.call(derefFn, []types.GenericArg{ty(argTy)}, mb.temp(argTy), arg(op))
	}
	mb.ret()

	var in *Instances
	if ie := source.Guard("reject", source.Span{}, func() {
		in, _ = Collect(w, []Root{mainRoot(main)}, Options{Validate: true})
	}); ie != nil {
		t.Fatal(ie)
	}
	for i := range in.List {
		inst := &in.List[i]
		if (inst.Item == isFn || inst.Item == tkFn || inst.Item == derefFn) && inst.ShareOf != 0 {
			t.Errorf("%s unexpectedly shared (ShareOf=%d)", inst.Name, inst.ShareOf)
		}
	}
}

func TestPolymorphizeHopcroftCalleeSplit(t *testing.T) {
	w := newPolyWorld()
	p0 := w.tab.Param(0)

	keyItem := w.items.AddItem(&types.Item{Module: w.mod, Key: types.KeyFromString("std.dyn.erased.Key"), Name: w.in.Intern("Key"), Kind: types.KindFunc,
		Decl: &types.FuncDecl{Sig: types.Signature{Generics: []types.GenericParam{{Name: w.in.Intern("T")}}, OwnGenerics: 1, Result: types.U64}, Bodiless: true}})

	// Unshareable leaf calling Key[T]() and shareable leaf returning 1.
	badLeaf := w.fn("BadLeaf", 1, nil, types.U64)
	blb := w.body(badLeaf)
	blb.call(keyItem, []types.GenericArg{ty(p0)}, mir.ReturnLocal)
	blb.ret()

	goodLeaf := w.fn("GoodLeaf", 1, []types.TypeID{w.tab.Ref(p0)}, types.U64)
	glb := w.body(goodLeaf)
	glb.assign(mir.ReturnLocal, mir.Rvalue{Kind: mir.RvUse, A: mir.Imm(types.U64, 9)})
	glb.ret()

	// Both wrappers appear phantom locally except which callee they forward T to.
	outerBad := w.fn("OuterBad", 1, nil, types.U64)
	obb := w.body(outerBad)
	obb.call(badLeaf, []types.GenericArg{ty(p0)}, mir.ReturnLocal)
	obb.ret()

	outerGood := w.fn("OuterGood", 1, []types.TypeID{w.tab.Ref(p0)}, types.U64)
	ogb := w.body(outerGood)
	ogb.call(goodLeaf, []types.GenericArg{ty(p0)}, mir.ReturnLocal, arg(copyOf(ogb.b, 1)))
	ogb.ret()

	main := w.fn("Main", 0, nil, types.Void)
	mb := w.body(main)
	for _, argTy := range []types.TypeID{types.I32, types.I64} {
		mb.call(outerBad, []types.GenericArg{ty(argTy)}, mb.temp(types.U64))
		mb.call(outerGood, []types.GenericArg{ty(argTy)}, mb.temp(types.U64), arg(refLocal(mb, argTy)))
	}
	mb.ret()

	var in *Instances
	if ie := source.Guard("hopcroft", source.Span{}, func() {
		in, _ = Collect(w, []Root{mainRoot(main)}, Options{Validate: true})
	}); ie != nil {
		t.Fatal(ie)
	}
	goodShares := 0
	for i := range in.List {
		inst := &in.List[i]
		if inst.Item == outerBad && inst.ShareOf != 0 {
			t.Errorf("OuterBad should have split via Hopcroft refinement, got ShareOf=%d", inst.ShareOf)
		}
		if inst.Item == outerGood && inst.ShareOf > 0 {
			goodShares++
		}
	}
	if goodShares != 1 {
		t.Errorf("OuterGood should share 1 body across i32/i64, got goodShares=%d", goodShares)
	}
}

func TestMonoParallelDeterminismAndEdgePrefetch(t *testing.T) {
	w := newPolyWorld()
	p0 := w.tab.Param(0)

	// Deep fanout graph with literals and generics across multiple levels.
	leaf := w.fn("Leaf", 1, []types.TypeID{w.tab.Ref(p0)}, types.Int)
	lb := w.body(leaf)
	lb.assign(mir.ReturnLocal, mir.Rvalue{Kind: mir.RvUse, A: mir.Imm(types.Int, 5)})
	lb.ret()

	mid := w.fn("Mid", 1, []types.TypeID{w.tab.Ref(p0)}, types.Int)
	mb := w.body(mid)
	lit := w.literal(mid, 1, nil, types.Int)
	lt := w.body(lit)
	lt.assign(mir.ReturnLocal, mir.Rvalue{Kind: mir.RvUse, A: mir.Imm(types.Int, 3)})
	lt.ret()
	mb.call(leaf, []types.GenericArg{ty(p0)}, mb.temp(types.Int), arg(copyOf(mb.b, 1)))
	mb.call(lit, nil, mir.ReturnLocal)
	mb.ret()

	main := w.fn("Main", 0, nil, types.Void)
	rootB := w.body(main)
	for i := range 24 {
		arr := w.tab.Array(types.ConstArg{Kind: types.CAValue, Value: intConst(w.consts, int64(i+1))}, types.Int)
		w.edges[main] = append(w.edges[main], iface.CallEdge{Target: w.items.Get(mid).Key})
		rootB.call(mid, []types.GenericArg{ty(arr)}, rootB.temp(types.Int), arg(refLocal(rootB, arr)))
	}
	rootB.ret()

	snap := func(jobs int) []byte {
		w.prefMu.Lock()
		w.prefetched = nil
		w.prefMu.Unlock()
		var in *Instances
		if ie := source.Guard("det", source.Span{}, func() {
			in, _ = Collect(w, []Root{mainRoot(main)}, Options{Validate: true, Jobs: jobs})
		}); ie != nil {
			t.Fatal(ie)
		}
		var buf bytes.Buffer
		for i, inst := range in.List {
			fmt.Fprintf(&buf, "%d:%s|%s|%x|share=%d|ops=%d\n", i, inst.Key.Text, inst.Symbol, inst.Content, inst.ShareOf, inst.Ops)
		}
		for _, pk := range Partition(w, in, Options{}) {
			fmt.Fprintf(&buf, "pack:%s:%v\n", pk.Name, pk.Members)
		}
		return buf.Bytes()
	}

	seq := snap(1)
	prevProcs := runtime.GOMAXPROCS(4)
	defer runtime.GOMAXPROCS(prevProcs)
	for round := range 4 {
		par := snap(8)
		if !bytes.Equal(seq, par) {
			t.Fatalf("round %d parallel mono diverged from sequential:\nseq:\n%s\npar:\n%s", round, seq, par)
		}
	}

	// Verify Prefetch received items resolved via EdgeProvider.
	if !slices.Contains(w.prefetched, mid) {
		t.Errorf("expected Prefetch to receive Mid via EdgeProvider, got %v", w.prefetched)
	}
}
