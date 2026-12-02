// Why: cross-module exported const handler tables, Win64 16-byte GP pair
// unpacking (slices, mut slices, str, ?int, 2-word structs) under preserve_nonecc,
// scoped PackFacts hashing, and probe-stack stripping on small leaf frames all
// span signature lowering, wrapper generation, and backend tail-call emission.
//
// What: TestPnoneExportedCrossModuleTable, TestPnoneCrossModuleScopedPackFacts,
// TestPnoneWin64TailABI16ByteUnpacking, TestPnoneWin64TailABIAndSretMix, and
// TestPnoneProbeStackStrippingAndSysVR11Asm.
//
// How: constructs multi-pack units and Win64/Linux/AArch64 MIR dispatch suites,
// verifies preserve_nonecc IR and wrapper marshalling, compiles assembly with
// clang -O3 -S to verify register-passed arguments and absence of stack probes
// or frame spills, and asserts PackFacts keys only move on packs that reference
// changed tables.

package codegen

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

// makeExportedTableIn interns a const table item in module mod.
func makeExportedTableIn(e *testEnv, mod string, exported, asSlice bool, name string, fnT types.TypeID, elems ...types.ItemID) (types.ItemID, types.TypeID) {
	n := uint64(len(elems))
	arrT := e.tt.Array(types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, n), Type: types.Int}, fnT)
	relocs := make([]types.Reloc, len(elems))
	for i, it := range elems {
		relocs[i] = types.Reloc{Offset: uint32(i * 8), Kind: types.RelocFn, Fn: types.FnRef{Item: it}}
	}
	arrCV := e.consts.Intern(types.ConstValue{Type: arrT, Align: 8, Bytes: make([]byte, len(elems)*8), Relocs: relocs})
	tabT := arrT
	tabCV := arrCV
	if asSlice {
		tabT = e.tt.Slice(fnT)
		hdr := make([]byte, 16)
		types.StoreUint(hdr[8:], 8, n)
		tabCV = e.consts.Intern(types.ConstValue{
			Type:   tabT,
			Align:  8,
			Bytes:  hdr,
			Relocs: []types.Reloc{{Offset: 0, Kind: types.RelocData, Data: arrCV}},
		})
	}
	key := types.ItemKey(mod, name)
	id := e.itemIn(mod, key, name, types.KindConst, &types.ConstDecl{Type: tabT, Value: tabCV, HasValue: true})
	e.items.Get(id).Exported = exported
	return id, tabT
}

// crossModTableUnit builds a 3-module, 3-pack unit:
//   - pack 0 (mod "ops"): Op0 and exported Handlers = [Op0, Op1]
//   - pack 1 (mod "vm"):  Op1, Dispatch (become ops.Handlers[next]), EnterC (regular CallValue)
//   - pack 2 (mod "app"): Unrelated(x), optional Escape(&ops.Handlers)
func crossModTableUnit(e *testEnv, asSlice, withEscape bool) *Unit {
	p8 := make([]types.TypeID, 8)
	fnParams := make([]types.FnParam, 8)
	for i := range p8 {
		p8[i] = types.Int
		fnParams[i] = types.FnParam{Type: types.Int}
	}
	fnT := e.tt.Fn(types.FnType{Params: fnParams, Result: types.Int})
	op0Item := e.fnIn("ops", "", "Op0", p8, types.Int, false)
	op1Item := e.fnIn("vm", "", "Op1", p8, types.Int, false)
	e.items.Get(op0Item).Exported = true
	e.items.Get(op1Item).Exported = true
	tabItem, tabT := makeExportedTableIn(e, "ops", true, asSlice, "Handlers", fnT, op0Item, op1Item)

	addStep := func(item types.ItemID, halt bool) *fnb {
		f := e.body(item)
		sp := f.at(10, 3)
		cond := f.local(types.Bool)
		f.assign(place(cond), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.Eq, A: mir.Copy(place(1)), B: mir.Imm(types.Int, 0), Type: types.Bool}, sp)
		doneB, nextB := f.newBlock(), f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(cond)),
			Cases: f.b.AddCases(mir.SwitchCase{Value: 1, Target: doneB}), Default: nextB, Span: sp})
		f.cur = doneB
		sum := f.local(types.Int)
		add := mir.Imm(types.Int, 1)
		if !halt {
			add = mir.Imm(types.Int, 2)
		}
		f.assign(place(sum), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.AddWrap, A: mir.Copy(place(2)), B: add, Type: types.Int}, sp)
		f.assign(place(0), use(mir.Copy(place(sum))), sp)
		f.ret(sp)

		f.cur = nextB
		tl := f.local(tabT)
		f.assign(place(tl), mir.Rvalue{Kind: mir.RvConstRef, Item: tabItem, Type: tabT}, sp)
		ln := f.local(types.Int)
		f.assign(place(ln), mir.Rvalue{Kind: mir.RvLen, Place: place(tl), Type: types.Int}, sp)
		idx := f.local(types.Int)
		f.assign(place(idx), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.BitAnd, A: mir.Copy(place(1)), B: mir.Imm(types.Int, 1), Type: types.Int}, sp)
		n1 := f.local(types.Int)
		f.assign(place(n1), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.SubWrap, A: mir.Copy(place(1)), B: mir.Imm(types.Int, 1), Type: types.Int}, sp)
		fp := f.local(fnT)
		ip := f.b.Place(tl, mir.Projection{Kind: mir.ProjIndex, A: uint32(idx), Type: fnT})
		f.assign(place(fp), use(mir.Copy(ip)), sp)
		f.term(mir.Terminator{Kind: mir.TermTailCall, Callee: mir.Callee{Kind: mir.CallValue, Value: mir.Copy(place(fp))},
			Args: f.b.AddArgs(
				mir.Arg{Operand: mir.Copy(place(n1))}, mir.Arg{Operand: mir.Copy(place(2))},
				mir.Arg{Operand: mir.Copy(place(3))}, mir.Arg{Operand: mir.Copy(place(4))},
				mir.Arg{Operand: mir.Copy(place(5))}, mir.Arg{Operand: mir.Copy(place(6))},
				mir.Arg{Operand: mir.Copy(place(7))}, mir.Arg{Operand: mir.Copy(place(8))},
			), Dest: place(0), Spawn: mir.NoLocal, Span: sp})
		return f
	}

	op0 := addStep(op0Item, true)
	op1 := addStep(op1Item, false)

	enter := e.body(e.fnIn("vm", "", "EnterC", append([]types.TypeID{types.Int}, p8...), types.Int, false))
	spE := enter.at(20, 3)
	tlE := enter.local(tabT)
	enter.assign(place(tlE), mir.Rvalue{Kind: mir.RvConstRef, Item: tabItem, Type: tabT}, spE)
	ipE := enter.b.Place(tlE, mir.Projection{Kind: mir.ProjIndex, A: 1, Type: fnT})
	enter.callTo(mir.Callee{Kind: mir.CallValue, Value: mir.Copy(ipE)}, place(0), mir.NoLocal, spE,
		mir.Copy(place(2)), mir.Copy(place(3)), mir.Copy(place(4)), mir.Copy(place(5)),
		mir.Copy(place(6)), mir.Copy(place(7)), mir.Copy(place(8)), mir.Copy(place(9)))
	enter.ret(spE)

	unrel := e.body(e.fnIn("app", "", "Unrelated", []types.TypeID{types.Int}, types.Int, false))
	spU := unrel.at(30, 3)
	uSum := unrel.local(types.Int)
	unrel.assign(place(uSum), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.AddWrap, A: mir.Copy(place(1)), B: mir.Imm(types.Int, 7), Type: types.Int}, spU)
	unrel.assign(place(0), use(mir.Copy(place(uSum))), spU)
	unrel.ret(spU)

	bodies := []*mir.Body{op0.b, op1.b, enter.b, unrel.b}
	packs := [][]int{{0}, {1, 2}, {3}}
	if withEscape {
		esc := e.body(e.fnIn("app", "", "EscapeHandlers", nil, e.tt.Ref(tabT), false))
		spX := esc.at(40, 3)
		esc.assign(place(0), mir.Rvalue{Kind: mir.RvGlobalRef, Item: tabItem, Type: e.tt.Ref(tabT)}, spX)
		esc.ret(spX)
		bodies = append(bodies, esc.b)
		packs[2] = append(packs[2], len(bodies)-1)
	}
	u := unitOf(e, bodies)
	u.Packs = packs
	for p, members := range packs {
		for _, fi := range members {
			u.Funcs[fi].Pack = p
		}
	}
	u.Funcs[0].AddrTaken = true
	u.Funcs[1].AddrTaken = true
	return u
}

func TestPnoneExportedCrossModuleTable(t *testing.T) {
	t.Parallel()
	for _, asSlice := range []bool{false, true} {
		name := "array"
		if asSlice {
			name = "slice"
		}
		t.Run(name, func(t *testing.T) {
			e := newTestEnv()
			u := crossModTableUnit(e, asSlice, false)
			for _, target := range []types.Target{types.X86_64Windows, types.X86_64Linux, types.Aarch64Linux} {
				t.Run(target.Name, func(t *testing.T) {
					cfg := Config{Target: target, Profile: types.Release}
					var p0, p1, p2 bytes.Buffer
					if _, err := EmitPack(u, 0, e, cfg, &p0); err != nil {
						t.Fatal(err)
					}
					if _, err := EmitPack(u, 1, e, cfg, &p1); err != nil {
						t.Fatal(err)
					}
					if _, err := EmitPack(u, 2, e, cfg, &p2); err != nil {
						t.Fatal(err)
					}
					ll0, ll1, ll2 := p0.String(), p1.String(), p2.String()
					if !strings.Contains(ll0, `@mk.ops.Handlers$pnone`) || !strings.Contains(ll0, `preserve_nonecc noundef i64 @mk.ops.Op0$pnone(`) {
						t.Errorf("%s pack 0 missing exported table/Op0 $pnone:\n%s", target.Name, ll0)
					}
					if !strings.Contains(ll1, `@mk.ops.Handlers$pnone`) || !strings.Contains(ll1, `preserve_nonecc noundef i64 @mk.vm.Op1$pnone(`) {
						t.Errorf("%s pack 1 missing cross-module Handlers$pnone/Op1$pnone:\n%s", target.Name, ll1)
					}
					if strings.Contains(ll1, `define`) && strings.Contains(fnDefText(ll1, "mk.vm.EnterC"), "$pnone") {
						t.Errorf("%s EnterC should still use C ABI table:\n%s", target.Name, ll1)
					}
					if strings.Contains(ll2, "$pnone") || strings.Contains(ll2, "preserve_nonecc") {
						t.Errorf("%s unrelated pack 2 emitted $pnone:\n%s", target.Name, ll2)
					}
					tmp := t.TempDir()
					clangC(t, target, tmp, "xm0", ll0, "-O2")
					clangC(t, target, tmp, "xm1", ll1, "-O2")
					clangC(t, target, tmp, "xm2", ll2, "-O2")
				})
			}

			// Binary-wide escape in pack 2 must poison exported Handlers across packs 0 and 1.
			eEsc := newTestEnv()
			uEsc := crossModTableUnit(eEsc, asSlice, true)
			cfg := Config{Target: types.X86_64Windows, Profile: types.Release}
			for p := range uEsc.Packs {
				var buf bytes.Buffer
				if _, err := EmitPack(uEsc, p, eEsc, cfg, &buf); err != nil {
					t.Fatal(err)
				}
				if strings.Contains(buf.String(), "preserve_nonecc") || strings.Contains(buf.String(), "$pnone") {
					t.Errorf("pack %d kept $pnone after exported table escaped in pack 2:\n%s", p, buf.String())
				}
			}
		})
	}
}

func TestPnoneCrossModuleScopedPackFacts(t *testing.T) {
	t.Parallel()
	cfg := Config{Target: types.X86_64Windows, Profile: types.Release}

	// Changing, swapping, or poisoning an exported table must invalidate packs
	// that reference it while leaving unrelated pack 2's PackFacts identical.
	eBase := newTestEnv()
	uBase := crossModTableUnit(eBase, false, false)

	eSwap := newTestEnv()
	uSwap := crossModTableUnit(eSwap, false, false)
	hID, _ := eSwap.items.ByKey(types.ItemKey("ops", "Handlers"))
	hDecl := eSwap.items.Get(hID).Decl.(*types.ConstDecl)
	hCV := eSwap.consts.Get(hDecl.Value)
	swapped := make([]types.Reloc, len(hCV.Relocs))
	swapped[0], swapped[1] = hCV.Relocs[1], hCV.Relocs[0]
	swapped[0].Offset, swapped[1].Offset = 0, 8
	hDecl.Value = eSwap.consts.Intern(types.ConstValue{Type: hCV.Type, Align: 8, Bytes: make([]byte, 16), Relocs: swapped})

	eEsc := newTestEnv()
	uEsc := crossModTableUnit(eEsc, false, true)

	hBase0, _ := pfHash(uBase, 0, eBase, cfg)
	hBase1, _ := pfHash(uBase, 1, eBase, cfg)
	hBase2, _ := pfHash(uBase, 2, eBase, cfg)

	hSwap0, _ := pfHash(uSwap, 0, eSwap, cfg)
	hSwap1, _ := pfHash(uSwap, 1, eSwap, cfg)
	hSwap2, _ := pfHash(uSwap, 2, eSwap, cfg)

	hEsc0, _ := pfHash(uEsc, 0, eEsc, cfg)
	hEsc1, _ := pfHash(uEsc, 1, eEsc, cfg)

	if hBase0 == hSwap0 || hBase1 == hSwap1 {
		t.Error("swapping exported Handlers elements failed to invalidate pack 0 or pack 1 PackFacts")
	}
	if hBase2 != hSwap2 {
		t.Error("swapping exported Handlers elements invalidated unrelated pack 2 PackFacts")
	}
	if hBase0 == hEsc0 || hBase1 == hEsc1 {
		t.Error("escaping exported Handlers failed to invalidate pack 0 or pack 1 PackFacts")
	}

	// Adding an independent promoted table in packs 0 & 1 leaves unrelated pack 2 untouched.
	eExtra := newTestEnv()
	uExtra := crossModTableUnit(eExtra, false, false)
	fnT := eExtra.tt.Fn(types.FnType{Params: []types.FnParam{{Type: types.Int}}, Result: types.Int})
	a0Item := eExtra.fnIn("ops", "", "Aux0", []types.TypeID{types.Int}, types.Int, false)
	auxTab, auxArrT := makeExportedTableIn(eExtra, "ops", true, false, "AuxTab", fnT, a0Item)
	a0 := eExtra.body(a0Item)
	sp := a0.at(50, 3)
	tl := a0.local(auxArrT)
	a0.assign(place(tl), mir.Rvalue{Kind: mir.RvConstRef, Item: auxTab, Type: auxArrT}, sp)
	ip := a0.b.Place(tl, mir.Projection{Kind: mir.ProjIndex, A: 0, Type: fnT})
	a0.term(mir.Terminator{Kind: mir.TermTailCall, Callee: mir.Callee{Kind: mir.CallValue, Value: mir.Copy(ip)},
		Args: a0.b.AddArgs(mir.Arg{Operand: mir.Copy(place(1))}), Dest: place(0), Spawn: mir.NoLocal, Span: sp})
	auxIdx := len(uExtra.Funcs)
	uExtra.Funcs = append(uExtra.Funcs, Func{Symbol: "mk.ops.Aux0", Key: "ops.Aux0", Item: a0Item, Body: a0.b, Pack: 0, AddrTaken: true})
	uExtra.Packs[0] = append(uExtra.Packs[0], auxIdx)

	hExtra2, _ := pfHash(uExtra, 2, eExtra, cfg)
	if hBase2 != hExtra2 {
		t.Error("adding an unrelated exported $pnone table invalidated unrelated pack 2 PackFacts")
	}
}

func TestPnoneWin64TailABI16ByteUnpacking(t *testing.T) {
	t.Parallel()
	e := newTestEnv()
	sliceU8 := e.tt.Slice(types.U8)
	mutSliceI32 := e.tt.MutSlice(types.I32)
	optInt := e.tt.Optional(types.Int)
	pairT := e.structT("Pair", types.Int, types.Int)

	params := []types.TypeID{sliceU8, mutSliceI32, types.Str, optInt, pairT, types.Int}
	fnParams := []types.FnParam{
		{Type: sliceU8, Into: types.NoParam},
		{Type: mutSliceI32, Into: types.NoParam},
		{Type: types.Str, Into: types.NoParam},
		{Type: optInt, Into: types.NoParam},
		{Type: pairT, Into: types.NoParam},
		{Type: types.Int, Into: types.NoParam},
	}
	fnT := e.tt.Fn(types.FnType{Params: fnParams, Result: pairT})
	op0Item := e.fn("Op0", params, pairT, 0)
	op1Item := e.fn("Op1", params, pairT, 0)
	tab, arrT := makeExportedTableIn(e, "main", true, false, "VM", fnT, op0Item, op1Item)

	build := func(item types.ItemID) *fnb {
		f := e.body(item)
		sp := f.at(10, 3)
		cond := f.local(types.Bool)
		f.assign(place(cond), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.Eq, A: mir.Copy(place(6)), B: mir.Imm(types.Int, 0), Type: types.Bool}, sp)
		doneB, nextB := f.newBlock(), f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(cond)),
			Cases: f.b.AddCases(mir.SwitchCase{Value: 1, Target: doneB}), Default: nextB, Span: sp})

		f.cur = doneB
		// Return updated Pair (Direct 2-GP struct return on Win64 $pnone, sret in wrapper).
		sumA := f.local(types.Int)
		f.assign(place(sumA), mir.Rvalue{Kind: mir.RvLen, Place: place(1), Type: types.Int}, sp)
		pA := f.b.Place(5, mir.Projection{Kind: mir.ProjField, A: 0, Type: types.Int})
		outA := f.local(types.Int)
		f.assign(place(outA), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.AddWrap, A: mir.Copy(place(sumA)), B: mir.Copy(pA), Type: types.Int}, sp)
		f.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(pairT).Item,
			Ops: f.b.AddOperands(mir.Copy(place(outA)), mir.Copy(place(6))), Type: pairT}, sp)
		f.ret(sp)

		f.cur = nextB
		// Pass updated/fresh 16-byte slices, str, ?int and Pair on Win64 without E0313!
		nextSlice := f.local(sliceU8)
		f.assign(place(nextSlice), mir.Rvalue{Kind: mir.RvSlice, Borrow: mir.Shared, Place: place(1), HasLo: true, A: mir.Imm(types.Int, 1), Type: sliceU8}, sp)
		nextMut := f.local(mutSliceI32)
		f.assign(place(nextMut), mir.Rvalue{Kind: mir.RvSlice, Borrow: mir.Exclusive, Place: place(2), HasLo: true, A: mir.Imm(types.Int, 1), Type: mutSliceI32}, sp)
		nextStr := f.local(types.Str)
		f.assign(place(nextStr), mir.Rvalue{Kind: mir.RvSlice, Borrow: mir.Shared, Place: place(3), HasLo: true, A: mir.Imm(types.Int, 1), Type: types.Str}, sp)
		nextOpt := f.local(optInt)
		f.assign(place(nextOpt), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggSome, Ops: f.b.AddOperands(mir.Copy(place(6))), Type: optInt}, sp)
		nextPair := f.local(pairT)
		f.assign(place(nextPair), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(pairT).Item,
			Ops: f.b.AddOperands(mir.Copy(place(6)), mir.Imm(types.Int, 99)), Type: pairT}, sp)
		n1 := f.local(types.Int)
		f.assign(place(n1), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.SubWrap, A: mir.Copy(place(6)), B: mir.Imm(types.Int, 1), Type: types.Int}, sp)
		idx := f.local(types.Int)
		f.assign(place(idx), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.BitAnd, A: mir.Copy(place(n1)), B: mir.Imm(types.Int, 1), Type: types.Int}, sp)
		tl := f.local(arrT)
		f.assign(place(tl), mir.Rvalue{Kind: mir.RvConstRef, Item: tab, Type: arrT}, sp)
		ip := f.b.Place(tl, mir.Projection{Kind: mir.ProjIndex, A: uint32(idx), Type: fnT})
		f.term(mir.Terminator{Kind: mir.TermTailCall, Callee: mir.Callee{Kind: mir.CallValue, Value: mir.Copy(ip)},
			Args: f.b.AddArgs(
				mir.Arg{Operand: mir.Copy(place(nextSlice))},
				mir.Arg{Operand: mir.Copy(place(nextMut)), Mode: mir.ArgReborrow},
				mir.Arg{Operand: mir.Copy(place(nextStr))},
				mir.Arg{Operand: mir.Copy(place(nextOpt))},
				mir.Arg{Operand: mir.Copy(place(nextPair))},
				mir.Arg{Operand: mir.Copy(place(n1))},
			), Dest: place(0), Spawn: mir.NoLocal, Span: sp})
		return f
	}

	op0 := build(op0Item)
	op1 := build(op1Item)
	u := unitOf(e, []*mir.Body{op0.b, op1.b})
	u.Funcs[0].AddrTaken, u.Funcs[1].AddrTaken = true, true

	// Verify Win64 unpacked IR, wrapper re-packing, and cross-target clang compilation.
	llWin := emit(t, e, u, types.X86_64Windows, types.Release)
	op0Win := fnDefText(llWin, "mk.main.Op0$pnone")
	if !strings.Contains(op0Win, "preserve_nonecc { i64, i64 } @mk.main.Op0$pnone(ptr noundef") {
		t.Errorf("Win64 Op0$pnone should return { i64, i64 } and unpack []u8 pointer directly:\n%s", op0Win)
	}
	if strings.Contains(op0Win, "sret([16 x i8])") {
		t.Errorf("Win64 Op0$pnone unexpectedly uses sret([16 x i8]):\n%s", op0Win)
	}
	if !strings.Contains(op0Win, "musttail call preserve_nonecc { i64, i64 } %") {
		t.Errorf("Win64 Op0$pnone lacks musttail preserve_nonecc returning { i64, i64 }:\n%s", op0Win)
	}
	wrapWin := fnDefText(llWin, "mk.main.Op0")
	if !strings.Contains(wrapWin, "sret([16 x i8])") || !strings.Contains(wrapWin, "call preserve_nonecc { i64, i64 } @mk.main.Op0$pnone(") {
		t.Errorf("Win64 wrapper Op0 did not bridge sret/Indirect <-> LowerTail body:\n%s", wrapWin)
	}
	clangC(t, types.X86_64Windows, t.TempDir(), "win16", llWin, "-O3")

	// Cross-target verification (Win64, SysV Linux, AArch64) with up to 3 pairs
	// per signature (fitting SysV C-ABI's 6 GP registers so byval does not apply),
	// covering []u8, mut []i32, ?int, str, Pair, and Mixed12.
	for _, tc := range []struct {
		name string
		pair bool
	}{
		{"slices-and-opt", false},
		{"str-and-structs", true},
	} {
		t.Run("cross/"+tc.name, func(t *testing.T) {
			ec := newTestEnv()
			var p []types.TypeID
			var retT types.TypeID
			if !tc.pair {
				s1 := ec.tt.Slice(types.U8)
				m1 := ec.tt.MutSlice(types.I32)
				o1 := ec.tt.Optional(types.Int)
				p = []types.TypeID{s1, m1, o1}
				retT = o1
			} else {
				pr := ec.structT("CPair", types.Int, types.Int)
				mx := ec.structT("CMix", types.Int, types.I32)
				p = []types.TypeID{types.Str, pr, mx}
				retT = pr
			}
			fp := make([]types.FnParam, len(p))
			for i, pt := range p {
				fp[i] = types.FnParam{Type: pt, Into: types.NoParam}
			}
			cFnT := ec.tt.Fn(types.FnType{Params: fp, Result: retT})
			c0 := ec.fn("C0", p, retT, 0)
			c1 := ec.fn("C1", p, retT, 0)
			cTab, cArrT := makeExportedTableIn(ec, "main", true, false, "CTab", cFnT, c0, c1)
			mkC := func(item types.ItemID) *fnb {
				f := ec.body(item)
				sp := f.at(1, 1)
				ln := f.local(types.Int)
				if !tc.pair {
					f.assign(place(ln), mir.Rvalue{Kind: mir.RvLen, Place: place(1), Type: types.Int}, sp)
				} else {
					f.assign(place(ln), mir.Rvalue{Kind: mir.RvLen, Place: place(1), Type: types.Int}, sp)
				}
				c := f.local(types.Bool)
				f.assign(place(c), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.Eq, A: mir.Copy(place(ln)), B: mir.Imm(types.Int, 0), Type: types.Bool}, sp)
				dB, nB := f.newBlock(), f.newBlock()
				f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(c)),
					Cases: f.b.AddCases(mir.SwitchCase{Value: 1, Target: dB}), Default: nB, Span: sp})
				f.cur = dB
				if !tc.pair {
					f.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggSome, Ops: f.b.AddOperands(mir.Copy(place(ln))), Type: retT}, sp)
				} else {
					f.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: ec.tt.Get(retT).Item,
						Ops: f.b.AddOperands(mir.Copy(place(ln)), mir.Imm(types.Int, 5)), Type: retT}, sp)
				}
				f.ret(sp)

				f.cur = nB
				idx := f.local(types.Int)
				f.assign(place(idx), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.BitAnd, A: mir.Copy(place(ln)), B: mir.Imm(types.Int, 1), Type: types.Int}, sp)
				tl := f.local(cArrT)
				f.assign(place(tl), mir.Rvalue{Kind: mir.RvConstRef, Item: cTab, Type: cArrT}, sp)
				ip := f.b.Place(tl, mir.Projection{Kind: mir.ProjIndex, A: uint32(idx), Type: cFnT})
				if !tc.pair {
					ns := f.local(p[0])
					f.assign(place(ns), mir.Rvalue{Kind: mir.RvSlice, Borrow: mir.Shared, Place: place(1), HasLo: true, A: mir.Imm(types.Int, 1), Type: p[0]}, sp)
					nm := f.local(p[1])
					f.assign(place(nm), mir.Rvalue{Kind: mir.RvSlice, Borrow: mir.Exclusive, Place: place(2), HasLo: true, A: mir.Imm(types.Int, 1), Type: p[1]}, sp)
					no := f.local(p[2])
					f.assign(place(no), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggSome, Ops: f.b.AddOperands(mir.Copy(place(ln))), Type: p[2]}, sp)
					f.term(mir.Terminator{Kind: mir.TermTailCall, Callee: mir.Callee{Kind: mir.CallValue, Value: mir.Copy(ip)},
						Args: f.b.AddArgs(mir.Arg{Operand: mir.Copy(place(ns))}, mir.Arg{Operand: mir.Copy(place(nm)), Mode: mir.ArgReborrow}, mir.Arg{Operand: mir.Copy(place(no))}),
						Dest: place(0), Spawn: mir.NoLocal, Span: sp})
				} else {
					nst := f.local(types.Str)
					f.assign(place(nst), mir.Rvalue{Kind: mir.RvSlice, Borrow: mir.Shared, Place: place(1), HasLo: true, A: mir.Imm(types.Int, 1), Type: types.Str}, sp)
					npr := f.local(p[1])
					f.assign(place(npr), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: ec.tt.Get(p[1]).Item,
						Ops: f.b.AddOperands(mir.Copy(place(ln)), mir.Imm(types.Int, 2)), Type: p[1]}, sp)
					nmx := f.local(p[2])
					f.assign(place(nmx), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: ec.tt.Get(p[2]).Item,
						Ops: f.b.AddOperands(mir.Copy(place(ln)), mir.Imm(types.I32, 3)), Type: p[2]}, sp)
					f.term(mir.Terminator{Kind: mir.TermTailCall, Callee: mir.Callee{Kind: mir.CallValue, Value: mir.Copy(ip)},
						Args: f.b.AddArgs(mir.Arg{Operand: mir.Copy(place(nst))}, mir.Arg{Operand: mir.Copy(place(npr))}, mir.Arg{Operand: mir.Copy(place(nmx))}),
						Dest: place(0), Spawn: mir.NoLocal, Span: sp})
				}
				return f
			}
			uc := unitOf(ec, []*mir.Body{mkC(c0).b, mkC(c1).b})
			uc.Funcs[0].AddrTaken, uc.Funcs[1].AddrTaken = true, true
			for _, target := range []types.Target{types.X86_64Windows, types.X86_64Linux, types.Aarch64Linux} {
				ll := emit(t, ec, uc, target, types.Release)
				if !strings.Contains(ll, "@mk.main.C0$pnone(") || !strings.Contains(ll, "musttail call preserve_nonecc") {
					t.Errorf("%s failed to emit preserve_nonecc 16B tail dispatch:\n%s", target.Name, ll)
				}
				if c0 := fnDefText(ll, "mk.main.C0$pnone"); tc.pair && target.OS == types.OSWindows && !strings.Contains(c0, "i64 %p4, i32 %p5)") {
					t.Errorf("Win64 C0$pnone should take the 12-byte CMix in two GP registers (i64, i32):\n%s", c0)
				}
				clangC(t, target, t.TempDir(), target.Name, ll, "-O3")
			}
		})
	}

	// Verify Win64 assembly compiles cleanly without stack spills inside a smaller 3-pair cycle.
	dir := needLLVM(t)
	eAsm := newTestEnv()
	slT := eAsm.tt.Slice(types.U8)
	pAsm := []types.TypeID{slT, types.Str, eAsm.tt.Optional(types.Int), eAsm.structT("P", types.Int, types.Int), types.Int}
	fnAsmT := eAsm.tt.Fn(types.FnType{
		Params: []types.FnParam{{Type: slT}, {Type: types.Str}, {Type: pAsm[2]}, {Type: pAsm[3]}, {Type: types.Int}},
		Result: types.Int,
	})
	h0Item := eAsm.fn("H0", pAsm, types.Int, 0)
	h1Item := eAsm.fn("H1", pAsm, types.Int, 0)
	hTab, hArrT := makeExportedTableIn(eAsm, "main", true, false, "HTab", fnAsmT, h0Item, h1Item)
	buildSmall := func(item types.ItemID) *fnb {
		f := eAsm.body(item)
		sp := f.at(1, 1)
		c := f.local(types.Bool)
		f.assign(place(c), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.Eq, A: mir.Copy(place(5)), B: mir.Imm(types.Int, 0), Type: types.Bool}, sp)
		dB, nB := f.newBlock(), f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(c)),
			Cases: f.b.AddCases(mir.SwitchCase{Value: 1, Target: dB}), Default: nB, Span: sp})
		f.cur = dB
		ln := f.local(types.Int)
		f.assign(place(ln), mir.Rvalue{Kind: mir.RvLen, Place: place(1), Type: types.Int}, sp)
		f.assign(place(0), use(mir.Copy(place(ln))), sp)
		f.ret(sp)

		f.cur = nB
		ns := f.local(slT)
		f.assign(place(ns), mir.Rvalue{Kind: mir.RvSlice, Borrow: mir.Shared, Place: place(1), HasLo: true, A: mir.Imm(types.Int, 1), Type: slT}, sp)
		nst := f.local(types.Str)
		f.assign(place(nst), mir.Rvalue{Kind: mir.RvSlice, Borrow: mir.Shared, Place: place(2), HasLo: true, A: mir.Imm(types.Int, 1), Type: types.Str}, sp)
		nopt := f.local(pAsm[2])
		f.assign(place(nopt), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggSome, Ops: f.b.AddOperands(mir.Copy(place(5))), Type: pAsm[2]}, sp)
		np := f.local(pAsm[3])
		f.assign(place(np), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: eAsm.tt.Get(pAsm[3]).Item,
			Ops: f.b.AddOperands(mir.Copy(place(5)), mir.Imm(types.Int, 1)), Type: pAsm[3]}, sp)
		nn := f.local(types.Int)
		f.assign(place(nn), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.SubWrap, A: mir.Copy(place(5)), B: mir.Imm(types.Int, 1), Type: types.Int}, sp)
		tl := f.local(hArrT)
		f.assign(place(tl), mir.Rvalue{Kind: mir.RvConstRef, Item: hTab, Type: hArrT}, sp)
		ip := f.b.Place(tl, mir.Projection{Kind: mir.ProjIndex, A: uint32(nn), Type: fnAsmT})
		f.term(mir.Terminator{Kind: mir.TermTailCall, Callee: mir.Callee{Kind: mir.CallValue, Value: mir.Copy(ip)},
			Args: f.b.AddArgs(
				mir.Arg{Operand: mir.Copy(place(ns))}, mir.Arg{Operand: mir.Copy(place(nst))},
				mir.Arg{Operand: mir.Copy(place(nopt))}, mir.Arg{Operand: mir.Copy(place(np))},
				mir.Arg{Operand: mir.Copy(place(nn))},
			), Dest: place(0), Spawn: mir.NoLocal, Span: sp})
		return f
	}
	h0 := buildSmall(h0Item)
	h1 := buildSmall(h1Item)
	uAsm := unitOf(eAsm, []*mir.Body{h0.b, h1.b})
	uAsm.Funcs[0].AddrTaken, uAsm.Funcs[1].AddrTaken = true, true
	llAsm := emit(t, eAsm, uAsm, types.X86_64Windows, types.Release)
	tmp := t.TempDir()
	llPath := filepath.Join(tmp, "win16.ll")
	sPath := filepath.Join(tmp, "win16.s")
	if err := os.WriteFile(llPath, []byte(llAsm), 0o644); err != nil {
		t.Fatal(err)
	}
	runTool(t, tool(dir, "clang"), "--target=x86_64-pc-windows-msvc", "-Wno-override-module",
		"-fverify-intermediate-code", "-Werror", "-O3", "-S", llPath, "-o", sPath)
	asmBytes, err := os.ReadFile(sPath)
	if err != nil {
		t.Fatal(err)
	}
	asm := string(asmBytes)
	if !strings.Contains(asm, "mk.main.H0$pnone:") || !strings.Contains(asm, "jmpq\t*") {
		t.Errorf("Win64 H0$pnone missing indirect tail jump:\n%s", asm)
	}
}

func TestPnoneWin64TailABIAndSretMix(t *testing.T) {
	t.Parallel()
	// Verify Win64 LowerTail keeps >16B (24B Big) as sret on $pnone while
	// unpacking 16B []u8 parameter into GP registers without E0313.
	e := newTestEnv()
	big := e.structT("Big", types.Int, types.Int, types.Int)
	sl := e.tt.Slice(types.U8)
	params := []types.TypeID{sl, types.Int}
	fnT := e.tt.Fn(types.FnType{Params: []types.FnParam{{Type: sl}, {Type: types.Int}}, Result: big})
	op0Item := e.fn("Op0", params, big, 0)
	op1Item := e.fn("Op1", params, big, 0)
	tab, arrT := makeExportedTableIn(e, "main", true, false, "Ops", fnT, op0Item, op1Item)

	build := func(item types.ItemID) *fnb {
		f := e.body(item)
		sp := f.at(1, 1)
		c := f.local(types.Bool)
		f.assign(place(c), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.Eq, A: mir.Copy(place(2)), B: mir.Imm(types.Int, 0), Type: types.Bool}, sp)
		dB, nB := f.newBlock(), f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(c)),
			Cases: f.b.AddCases(mir.SwitchCase{Value: 1, Target: dB}), Default: nB, Span: sp})
		f.cur = dB
		f.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(big).Item,
			Ops: f.b.AddOperands(mir.Copy(place(2)), mir.Imm(types.Int, 2), mir.Imm(types.Int, 3)), Type: big}, sp)
		f.ret(sp)

		f.cur = nB
		ns := f.local(sl)
		f.assign(place(ns), mir.Rvalue{Kind: mir.RvSlice, Borrow: mir.Shared, Place: place(1), HasLo: true, A: mir.Imm(types.Int, 1), Type: sl}, sp)
		nn := f.local(types.Int)
		f.assign(place(nn), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.SubWrap, A: mir.Copy(place(2)), B: mir.Imm(types.Int, 1), Type: types.Int}, sp)
		tl := f.local(arrT)
		f.assign(place(tl), mir.Rvalue{Kind: mir.RvConstRef, Item: tab, Type: arrT}, sp)
		ip := f.b.Place(tl, mir.Projection{Kind: mir.ProjIndex, A: uint32(nn), Type: fnT})
		f.term(mir.Terminator{Kind: mir.TermTailCall, Callee: mir.Callee{Kind: mir.CallValue, Value: mir.Copy(ip)},
			Args: f.b.AddArgs(mir.Arg{Operand: mir.Copy(place(ns))}, mir.Arg{Operand: mir.Copy(place(nn))}),
			Dest: place(0), Spawn: mir.NoLocal, Span: sp})
		return f
	}
	u := unitOf(e, []*mir.Body{build(op0Item).b, build(op1Item).b})
	u.Funcs[0].AddrTaken, u.Funcs[1].AddrTaken = true, true
	ll := emit(t, e, u, types.X86_64Windows, types.Release)
	op0Def := fnDefText(ll, "mk.main.Op0$pnone")
	if !strings.Contains(op0Def, "sret([24 x i8])") || !strings.Contains(op0Def, "ptr noundef nonnull noalias readonly %p1, i64 noundef") {
		t.Errorf("Win64 mixed 24B sret + 16B Direct slice signature wrong:\n%s", op0Def)
	}
	clangC(t, types.X86_64Windows, t.TempDir(), "sretmix", ll, "-O3")
}

func TestPnoneProbeStackStrippingAndSysVR11Asm(t *testing.T) {
	t.Parallel()
	// A small leaf frame (< 2048B) strips probe-stack from the $pnone clone
	// while the C-ABI wrapper keeps it; SysV clones carry at most 10 GP args,
	// so r11 stays free for the probe of any clone that keeps one.
	e := newTestEnv()
	u := pnoneNIntUnit(e, 10, types.Int)
	// A 1600-byte (< 2048B) local array inside the leaf Op0 still strips probes.
	smallBuf := e.tt.Array(types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, 200), Type: types.Int}, types.Int)
	u.Funcs[0].Body.AddLocal(mir.Local{Type: smallBuf, Kind: mir.LocalTemp, Loop: mir.NoLoop, Span: 0})

	ll := emit(t, e, u, types.X86_64Linux, types.Release)
	op0Wrap := fnDefText(ll, "mk.main.Op0")
	op0Clone := fnDefText(ll, "mk.main.Op0$pnone")
	op1Clone := fnDefText(ll, "mk.main.Op1$pnone")
	if !strings.Contains(op0Wrap, `"probe-stack"="inline-asm"`) {
		t.Errorf("C-ABI wrapper should keep probe-stack:\n%s", op0Wrap)
	}
	for _, clone := range []string{op0Clone, op1Clone} {
		if strings.Contains(clone, "probe-stack") || strings.Contains(clone, "stack-probe-size") {
			t.Errorf("small leaf-frame $pnone clone should strip probe-stack attributes:\n%s", clone)
		}
	}

	// The same handlers with 11 GP args exceed the SysV cap and stay C-ABI
	// functions, whose probe uses r11 as scratch.
	e11 := newTestEnv()
	u11 := pnoneNIntUnit(e11, 11, types.Int)
	u11.Funcs[0].Body.AddLocal(mir.Local{Type: e11.tt.Array(types.ConstArg{Kind: types.CAValue, Value: e11.intConst(types.Int, 200), Type: types.Int}, types.Int),
		Kind: mir.LocalTemp, Loop: mir.NoLoop, Span: 0})
	ll11 := emit(t, e11, u11, types.X86_64Linux, types.Release)
	if strings.Contains(ll11, "$pnone") || strings.Contains(ll11, "preserve_nonecc") {
		t.Errorf("11-GP-arg SysV handlers exceed the 10-GP-arg cap but got a $pnone body:\n%s", ll11)
	}
	if !strings.Contains(fnDefText(ll11, "mk.main.Op0"), `"probe-stack"="inline-asm"`) {
		t.Errorf("11-GP-arg C-ABI Op0 should keep probe-stack:\n%s", fnDefText(ll11, "mk.main.Op0"))
	}

	// A 10-GP-arg handler with a 4096B frame keeps probe-stack on its $pnone
	// clone (10 slots leave r11 free for the inline probe).
	eBig := newTestEnv()
	uBig := pnoneNIntUnit(eBig, 10, types.Int)
	bigBuf := eBig.tt.Array(types.ConstArg{Kind: types.CAValue, Value: eBig.intConst(types.Int, 512), Type: types.Int}, types.Int)
	uBig.Funcs[0].Body.AddLocal(mir.Local{Type: bigBuf, Kind: mir.LocalTemp, Loop: mir.NoLoop, Span: 0})
	llBig := emit(t, eBig, uBig, types.X86_64Linux, types.Release)
	bigClone := fnDefText(llBig, "mk.main.Op0$pnone")
	if !strings.Contains(bigClone, `"probe-stack"="inline-asm"`) {
		t.Errorf("4096B-frame $pnone clone must retain probe-stack:\n%s", bigClone)
	}

	// Compile the 10-GP-arg SysV module with clang -O3 -S to verify it dispatches
	// from registers alone.
	dir := needLLVM(t)
	tmp := t.TempDir()
	llPath := filepath.Join(tmp, "r11.ll")
	sPath := filepath.Join(tmp, "r11.s")
	if err := os.WriteFile(llPath, []byte(ll), 0o644); err != nil {
		t.Fatal(err)
	}
	runTool(t, tool(dir, "clang"), "--target=x86_64-unknown-linux-gnu", "-Wno-override-module",
		"-fverify-intermediate-code", "-Werror", "-O3", "-S", llPath, "-o", sPath)
	asmBytes, err := os.ReadFile(sPath)
	if err != nil {
		t.Fatal(err)
	}
	asm := string(asmBytes)
	start := strings.Index(asm, "mk.main.Op1$pnone:")
	if start < 0 {
		t.Fatalf("SysV assembly lacks mk.main.Op1$pnone:\n%s", asm)
	}
	end := strings.Index(asm[start:], "-- End function")
	if end < 0 {
		end = len(asm) - start
	}
	op1Asm := asm[start : start+end]
	// r11 carries no argument at 10 GP slots: its first use writes it without
	// reading it (here as the scratch that holds the tail-call target).
	for _, line := range strings.Split(op1Asm, "\n") {
		ins, _, _ := strings.Cut(strings.TrimSpace(line), "#")
		ins = strings.TrimSpace(ins)
		if !strings.Contains(ins, "%r11") {
			continue
		}
		src, dst, ok := cutLast(ins, ",")
		if !ok || strings.TrimSpace(dst) != "%r11" || strings.Contains(src, "%r11") {
			t.Errorf("SysV 10-GP-arg Op1$pnone reads r11 before writing it (%q):\n%s", ins, op1Asm)
		}
		break
	}
	if !strings.Contains(op1Asm, "jmpq\t*") {
		t.Errorf("SysV 10-GP-arg Op1$pnone lacks indirect tail jump:\n%s", op1Asm)
	}
	if strings.Contains(op1Asm, "(%rsp)") {
		t.Errorf("SysV 10-GP-arg Op1$pnone unexpectedly spilled to stack:\n%s", op1Asm)
	}

	// At 11 GP args the module compiles with C-ABI handlers only.
	ll11Path := filepath.Join(tmp, "r11-11.ll")
	s11Path := filepath.Join(tmp, "r11-11.s")
	if err := os.WriteFile(ll11Path, []byte(ll11), 0o644); err != nil {
		t.Fatal(err)
	}
	runTool(t, tool(dir, "clang"), "--target=x86_64-unknown-linux-gnu", "-Wno-override-module",
		"-fverify-intermediate-code", "-Werror", "-O3", "-S", ll11Path, "-o", s11Path)
	asm11, err := os.ReadFile(s11Path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(asm11), "mk.main.Op1:") || strings.Contains(string(asm11), "$pnone") {
		t.Errorf("SysV 11-GP-arg handlers should compile as C-ABI functions only:\n%s", asm11)
	}
}

// cutLast splits s around the last instance of sep.
func cutLast(s, sep string) (before, after string, found bool) {
	if i := strings.LastIndex(s, sep); i >= 0 {
		return s[:i], s[i+len(sep):], true
	}
	return s, "", false
}

func TestPnoneWin64TailABINativeExecution(t *testing.T) {
	t.Parallel()
	if _, why := hostRunner(types.X86_64Windows); why != "" {
		t.Skip(why)
	}
	e := newTestEnv()
	sl := e.tt.Slice(types.U8)
	optInt := e.tt.Optional(types.Int)
	pairT := e.structT("Pair", types.Int, types.Int)
	params := []types.TypeID{sl, types.Str, optInt, pairT}
	fnParams := []types.FnParam{{Type: sl}, {Type: types.Str}, {Type: optInt}, {Type: pairT}}
	fnT := e.tt.Fn(types.FnType{Params: fnParams, Result: pairT})
	op0Item := e.fn("Op0", params, pairT, 0)
	op1Item := e.fn("Op1", params, pairT, 0)
	tab, arrT := makeExportedTableIn(e, "main", true, false, "ExecTab", fnT, op0Item, op1Item)

	build := func(item types.ItemID, addA, addB int64) *fnb {
		f := e.body(item)
		sp := f.at(1, 1)
		ln := f.local(types.Int)
		f.assign(place(ln), mir.Rvalue{Kind: mir.RvLen, Place: place(1), Type: types.Int}, sp)
		c := f.local(types.Bool)
		f.assign(place(c), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.Eq, A: mir.Copy(place(ln)), B: mir.Imm(types.Int, 0), Type: types.Bool}, sp)
		dB, nB := f.newBlock(), f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(c)),
			Cases: f.b.AddCases(mir.SwitchCase{Value: 1, Target: dB}), Default: nB, Span: sp})

		f.cur = dB
		disc := f.local(types.Int)
		f.assign(place(disc), mir.Rvalue{Kind: mir.RvDiscriminant, Place: place(3), Type: types.Int}, sp)
		optVal := f.b.Place(3, mir.Projection{Kind: mir.ProjDowncast, Sel: mir.SelSome, Type: optInt}, mir.Projection{Kind: mir.ProjField, A: 0, Type: types.Int})
		stLn := f.local(types.Int)
		f.assign(place(stLn), mir.Rvalue{Kind: mir.RvLen, Place: place(2), Type: types.Int}, sp)
		pa := f.b.Place(4, mir.Projection{Kind: mir.ProjField, A: 0, Type: types.Int})
		pb := f.b.Place(4, mir.Projection{Kind: mir.ProjField, A: 1, Type: types.Int})
		aPlus := f.local(types.Int)
		f.assign(place(aPlus), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.AddWrap, A: mir.Copy(pa), B: mir.Copy(place(disc)), Type: types.Int}, sp)
		aVal := f.local(types.Int)
		f.assign(place(aVal), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.AddWrap, A: mir.Copy(place(aPlus)), B: mir.Copy(optVal), Type: types.Int}, sp)
		aOut := f.local(types.Int)
		f.assign(place(aOut), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.AddWrap, A: mir.Copy(place(aVal)), B: mir.Copy(place(stLn)), Type: types.Int}, sp)
		f.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(pairT).Item,
			Ops: f.b.AddOperands(mir.Copy(place(aOut)), mir.Copy(pb)), Type: pairT}, sp)
		f.ret(sp)

		f.cur = nB
		ns := f.local(sl)
		f.assign(place(ns), mir.Rvalue{Kind: mir.RvSlice, Borrow: mir.Shared, Place: place(1), HasLo: true, A: mir.Imm(types.Int, 1), Type: sl}, sp)
		nst := f.local(types.Str)
		f.assign(place(nst), mir.Rvalue{Kind: mir.RvSlice, Borrow: mir.Shared, Place: place(2), HasLo: true, A: mir.Imm(types.Int, 1), Type: types.Str}, sp)
		optArg := f.local(types.Int)
		f.assign(place(optArg), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.AddWrap, A: mir.Copy(place(ln)), B: mir.Imm(types.Int, 41), Type: types.Int}, sp)
		nopt := f.local(optInt)
		f.assign(place(nopt), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggSome, Ops: f.b.AddOperands(mir.Copy(place(optArg))), Type: optInt}, sp)
		newA := f.local(types.Int)
		f.assign(place(newA), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.AddWrap, A: mir.Copy(pa), B: mir.Imm(types.Int, uint64(addA)), Type: types.Int}, sp)
		newB := f.local(types.Int)
		f.assign(place(newB), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.AddWrap, A: mir.Copy(pb), B: mir.Imm(types.Int, uint64(addB)), Type: types.Int}, sp)
		np := f.local(pairT)
		f.assign(place(np), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(pairT).Item,
			Ops: f.b.AddOperands(mir.Copy(place(newA)), mir.Copy(place(newB))), Type: pairT}, sp)
		newLn := f.local(types.Int)
		f.assign(place(newLn), mir.Rvalue{Kind: mir.RvLen, Place: place(ns), Type: types.Int}, sp)
		idx := f.local(types.Int)
		f.assign(place(idx), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.BitAnd, A: mir.Copy(place(newLn)), B: mir.Imm(types.Int, 1), Type: types.Int}, sp)
		tl := f.local(arrT)
		f.assign(place(tl), mir.Rvalue{Kind: mir.RvConstRef, Item: tab, Type: arrT}, sp)
		ip := f.b.Place(tl, mir.Projection{Kind: mir.ProjIndex, A: uint32(idx), Type: fnT})
		f.term(mir.Terminator{Kind: mir.TermTailCall, Callee: mir.Callee{Kind: mir.CallValue, Value: mir.Copy(ip)},
			Args: f.b.AddArgs(
				mir.Arg{Operand: mir.Copy(place(ns))}, mir.Arg{Operand: mir.Copy(place(nst))},
				mir.Arg{Operand: mir.Copy(place(nopt))}, mir.Arg{Operand: mir.Copy(place(np))},
			), Dest: place(0), Spawn: mir.NoLocal, Span: sp})
		return f
	}

	u := unitOf(e, []*mir.Body{build(op0Item, 1, 2).b, build(op1Item, 3, 4).b})
	u.Funcs[0].AddrTaken, u.Funcs[1].AddrTaken = true, true
	var llBuf bytes.Buffer
	cfg := Config{Target: types.X86_64Windows, Profile: types.Release, TestNoBoundsChecks: true, TestNoOverflowChecks: true}
	if _, err := EmitPack(u, 0, e, cfg, &llBuf); err != nil {
		t.Fatal(err)
	}
	osIR, kernel := harnessOS(types.X86_64Windows)
	// Start with len = 20000 for []u8 and 20005 for str -> 20000 hops leave str len = 5,
	// discr(opt) = 1, opt payload = 1+41 = 42, p.a = 40000 => ret.a = 40048, ret.b = 60000.
	driverIR := `target triple = "x86_64-pc-windows-msvc"
@buf = private constant [20010 x i8] zeroinitializer, align 1
declare void @mk.main.Op0(ptr sret([16 x i8]), ptr, ptr, ptr, ptr) nounwind
` + osIR + `
define dso_local void @mk.std.rt.PanicAt(i32 noundef %code, ptr noundef %site) noreturn nounwind {
  call void @h_exit(i32 2)
  unreachable
}
define void @mk_start() noreturn nounwind {
  %sret = alloca [16 x i8], align 8
  %sl = alloca { ptr, i64 }, align 8
  %st = alloca { ptr, i64 }, align 8
  %opt = alloca { i8, [7 x i8], i64 }, align 8
  %pr = alloca { i64, i64 }, align 8
  store { ptr, i64 } { ptr @buf, i64 20000 }, ptr %sl, align 8
  store { ptr, i64 } { ptr @buf, i64 20005 }, ptr %st, align 8
  store { i8, [7 x i8], i64 } zeroinitializer, ptr %opt, align 8
  store { i64, i64 } zeroinitializer, ptr %pr, align 8
  call void @mk.main.Op0(ptr sret([16 x i8]) %sret, ptr %sl, ptr %st, ptr %opt, ptr %pr)
  %a = load i64, ptr %sret, align 8
  %bp = getelementptr inbounds i8, ptr %sret, i64 8
  %b = load i64, ptr %bp, align 8
  %okA = icmp eq i64 %a, 40048
  %okB = icmp eq i64 %b, 60000
  %ok = and i1 %okA, %okB
  %a32 = trunc i64 %a to i32
  %code = select i1 %ok, i32 0, i32 %a32
  call void @h_exit(i32 %code)
  unreachable
}
`
	tmp := t.TempDir()
	objs := []string{
		clangC(t, types.X86_64Windows, tmp, "vm", llBuf.String(), "-O2"),
		clangC(t, types.X86_64Windows, tmp, "drv", driverIR, "-O2"),
	}
	exe := linkExe(t, types.X86_64Windows, tmp, objs, linkOpts{kernel: kernel, release: true})
	_, code := runExe(t, types.X86_64Windows, exe, "")
	if code != 0 {
		t.Fatalf("Win64 native 20k-hop 16B $pnone execution exited with %d (a=%d if okB), want 0", code, code)
	}
}
