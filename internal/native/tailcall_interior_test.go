// Why: a parameter of an interior-mutable type (an atomic, a Cell, a Mutex)
// changes through a shared reference even when it is not var. When a `become`
// passes such a parameter on by pointer (Win64), the callee must see every
// change the body made, in a register or on the stack, through a direct or a
// fn-value callee.
//
// What: TestNativeTailCallInteriorWin64, TestNativeTailCallInteriorSysV and
// TestNativeTailCallInteriorLinux (the ELF executable, run with MK_LINUX=1).
//
// How: each chain takes a shared reference to its aggregate parameter, adds 1
// to a field through it (in a callee or in the body) and passes the
// parameter on; after k steps the field must have grown by k and the other
// fields must be intact. On Win64 the 16-, 24- and 48-byte aggregates travel
// by pointer; on System V the 16-byte one travels in registers, a control.

package native

import (
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

const interiorSteps = 1000

// buildTailInteriorUnit builds the chains and InteriorSuite; with byPointer
// (Win64) it adds the 24-byte chain, which System V passes byval.
func buildTailInteriorUnit(byPointer bool) (*testEnv, *Unit, []string, []int64) {
	e := newTestEnv()
	rec := recVal(e)
	s16 := e.structT("C16", types.I64, types.I64)
	s24 := e.structT("C24", types.I64, types.I64, types.I64)
	s48 := e.structT("C48", types.I64, types.I64, types.I64, types.I64, types.I64, types.I64)
	var bodies []*mir.Body
	var names []string
	var want []int64

	// Bump(r: &C16) adds 1 to (*r).0.
	bumpID := e.fn("Bump", []types.TypeID{e.tt.Ref(s16)}, types.Void, 0)
	{
		f := e.body(bumpID)
		sp := f.at(1, 1)
		fld := f.b.Place(1, mir.Projection{Kind: mir.ProjDeref, Type: s16}, mir.Projection{Kind: mir.ProjField, A: 0, Type: types.I64})
		f.assign(fld, bin(mir.Add, mir.Copy(fld), i64(1)), sp)
		f.ret(sp)
		bodies = append(bodies, f.b)
	}

	// bumpInline adds 1 to field j of parameter p (of type ty) through a
	// shared reference taken in the body.
	bumpInline := func(f *fnb, p mir.LocalID, ty types.TypeID, j uint32, sp mir.SpanID) {
		r := f.local(e.tt.Ref(ty))
		f.assign(place(r), mir.Rvalue{Kind: mir.RvRef, Place: place(p)}, sp)
		fld := f.b.Place(r, mir.Projection{Kind: mir.ProjDeref, Type: ty}, mir.Projection{Kind: mir.ProjField, A: j, Type: types.I64})
		f.assign(fld, bin(mir.Add, mir.Copy(fld), i64(1)), sp)
	}
	// bumpCall adds 1 to field 0 of parameter p through Bump(&p).
	bumpCall := func(f *fnb, p mir.LocalID, sp mir.SpanID) {
		r := f.local(e.tt.Ref(s16))
		f.assign(place(r), mir.Rvalue{Kind: mir.RvRef, Place: place(p)}, sp)
		callTo(f, bumpID, types.Void, sp, cpl(r))
	}
	// digits folds the operands into r*10+x... as a decimal number.
	digits := func(f *fnb, sp mir.SpanID, ops ...mir.Operand) mir.Operand {
		r := ops[0]
		for _, o := range ops[1:] {
			r = tmp(f, types.I64, bin(mir.Add, tmp(f, types.I64, bin(mir.Mul, r, i64(1000)), sp), o), sp)
		}
		return r
	}

	// Walk(k, c: C16): c in the second argument register; bumps through a
	// call, passes c on directly or through a fn value.
	walk := func(name string, viaValue bool, line uint32) types.ItemID {
		params := []types.TypeID{types.I64, s16}
		id := e.fn(name, params, types.I64, 0)
		f := e.body(id)
		sp := f.at(line, 1)
		zero := ifZero(f, cpl(1), sp)
		bumpCall(f, 2, sp)
		callee := directCallee(id)
		if viaValue {
			fnT := e.tt.Fn(types.FnType{Params: []types.FnParam{{Type: types.I64}, {Type: s16}}, Result: types.I64})
			fv := f.local(fnT)
			f.assign(place(fv), mir.Rvalue{Kind: mir.RvFnRef, Fn: mir.FnRef{Item: id}, Type: fnT}, sp)
			callee = mir.Callee{Kind: mir.CallValue, Value: cpl(fv)}
		}
		become(f, callee, sp, tmp(f, types.I64, bin(mir.Sub, cpl(1), i64(1)), sp), cpl(2))
		f.cur = zero
		f.assign(place(0), use(digits(f, sp, fieldOf(f, 2, 0, types.I64), fieldOf(f, 2, 1, types.I64))), sp)
		f.ret(sp)
		bodies = append(bodies, f.b)
		return id
	}
	walkID := walk("Walk", false, 2)
	walkVID := walk("WalkV", true, 3)

	// Walk5(k, a, b, d: i64, c: C16): c's pointer travels on the stack on
	// Win64; bumps in the body and permutes a, b, d.
	walk5ID := e.fn("Walk5", []types.TypeID{types.I64, types.I64, types.I64, types.I64, s16}, types.I64, 0)
	{
		f := e.body(walk5ID)
		sp := f.at(4, 1)
		zero := ifZero(f, cpl(1), sp)
		bumpInline(f, 5, s16, 0, sp)
		become(f, directCallee(walk5ID), sp, tmp(f, types.I64, bin(mir.Sub, cpl(1), i64(1)), sp), cpl(3), cpl(4), cpl(2), cpl(5))
		f.cur = zero
		f.assign(place(0), use(digits(f, sp, fieldOf(f, 5, 0, types.I64), fieldOf(f, 5, 1, types.I64), cpl(2), cpl(3), cpl(4))), sp)
		f.ret(sp)
		bodies = append(bodies, f.b)
	}

	// Pair(k, s: C16, n, a: i64, t: C16) on Win64: s's pointer in a
	// register, t's on the stack. System V takes Pair(k, s, t: C16, n, a):
	// both pairs in registers, a on the stack. Only t is bumped, twice per
	// step; s rides along unchanged.
	order := [5]int{0, 1, 2, 3, 4} // k, s, n, a, t
	if !byPointer {
		order = [5]int{0, 1, 3, 4, 2}
	}
	pty := make([]types.TypeID, 5)
	for i, ty := range []types.TypeID{types.I64, s16, types.I64, types.I64, s16} {
		pty[order[i]] = ty
	}
	pl := func(i int) mir.LocalID { return mir.LocalID(order[i] + 1) }
	pairID := e.fn("Pair", pty, types.I64, 0)
	{
		f := e.body(pairID)
		sp := f.at(5, 1)
		zero := ifZero(f, cpl(pl(0)), sp)
		bumpInline(f, pl(4), s16, 0, sp)
		bumpCall(f, pl(4), sp)
		ops := make([]mir.Operand, 5)
		ops[order[0]] = tmp(f, types.I64, bin(mir.Sub, cpl(pl(0)), i64(1)), sp)
		ops[order[1]] = cpl(pl(1))
		ops[order[2]] = tmp(f, types.I64, bin(mir.Add, cpl(pl(2)), i64(1)), sp)
		ops[order[3]] = cpl(pl(3))
		ops[order[4]] = cpl(pl(4))
		become(f, directCallee(pairID), sp, ops...)
		f.cur = zero
		f.assign(place(0), use(digits(f, sp, fieldOf(f, pl(1), 0, types.I64), fieldOf(f, pl(1), 1, types.I64),
			fieldOf(f, pl(4), 0, types.I64), fieldOf(f, pl(4), 1, types.I64), cpl(pl(2)), cpl(pl(3)))), sp)
		f.ret(sp)
		bodies = append(bodies, f.b)
	}

	// Walk24(k, c: C24): a 24-byte aggregate, by pointer on Win64.
	var walk24ID types.ItemID
	if byPointer {
		walk24ID = e.fn("Walk24", []types.TypeID{types.I64, s24}, types.I64, 0)
		f := e.body(walk24ID)
		sp := f.at(6, 1)
		zero := ifZero(f, cpl(1), sp)
		bumpInline(f, 2, s24, 0, sp)
		become(f, directCallee(walk24ID), sp, tmp(f, types.I64, bin(mir.Sub, cpl(1), i64(1)), sp), cpl(2))
		f.cur = zero
		f.assign(place(0), use(digits(f, sp, fieldOf(f, 2, 0, types.I64), fieldOf(f, 2, 1, types.I64), fieldOf(f, 2, 2, types.I64))), sp)
		f.ret(sp)
		bodies = append(bodies, f.b)
	}

	// Walk48(k, c: C48) and Walk48S(k, a, b, d: i64, c: C48): a 48-byte
	// aggregate, copied back by a block move rather than by words; its
	// pointer in a register and on the stack. Walk48 bumps fields 0 and 5,
	// Walk48S field 5 and permutes a, b, d.
	var walk48ID, walk48SID types.ItemID
	if byPointer {
		walk48ID = e.fn("Walk48", []types.TypeID{types.I64, s48}, types.I64, 0)
		f := e.body(walk48ID)
		sp := f.at(7, 1)
		zero := ifZero(f, cpl(1), sp)
		bumpInline(f, 2, s48, 0, sp)
		bumpInline(f, 2, s48, 5, sp)
		become(f, directCallee(walk48ID), sp, tmp(f, types.I64, bin(mir.Sub, cpl(1), i64(1)), sp), cpl(2))
		f.cur = zero
		f.assign(place(0), use(digits(f, sp, fieldOf(f, 2, 0, types.I64), fieldOf(f, 2, 1, types.I64),
			fieldOf(f, 2, 4, types.I64), fieldOf(f, 2, 5, types.I64))), sp)
		f.ret(sp)
		bodies = append(bodies, f.b)

		walk48SID = e.fn("Walk48S", []types.TypeID{types.I64, types.I64, types.I64, types.I64, s48}, types.I64, 0)
		f = e.body(walk48SID)
		sp = f.at(8, 1)
		zero = ifZero(f, cpl(1), sp)
		bumpInline(f, 5, s48, 5, sp)
		become(f, directCallee(walk48SID), sp, tmp(f, types.I64, bin(mir.Sub, cpl(1), i64(1)), sp), cpl(3), cpl(4), cpl(2), cpl(5))
		f.cur = zero
		f.assign(place(0), use(digits(f, sp, fieldOf(f, 5, 5, types.I64), fieldOf(f, 5, 0, types.I64),
			fieldOf(f, 5, 4, types.I64), cpl(2), cpl(3), cpl(4))), sp)
		f.ret(sp)
		bodies = append(bodies, f.b)
	}

	suiteID := e.fn("InteriorSuite", nil, types.Void, 0)
	e.items.Get(suiteID).Decl.(*types.FuncDecl).Sig.Extern = true
	s := e.body(suiteID)
	sp := s.at(9, 1)
	mk16 := func(a, b int64) mir.Operand {
		return tmp(s, s16, mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(s16).Item, Ops: s.b.AddOperands(i64(a), i64(b))}, sp)
	}
	const k = interiorSteps
	d := func(xs ...int64) int64 {
		r := xs[0]
		for _, x := range xs[1:] {
			r = r*1000 + x
		}
		return r
	}
	for _, c := range []struct {
		name string
		id   types.ItemID
	}{{"Walk", walkID}, {"WalkV", walkVID}} {
		callRec(s, rec, cpl(callTo(s, c.id, types.I64, sp, i64(k), mk16(3, 7))), sp)
		names, want = append(names, c.name), append(want, d(3+k, 7))
	}
	callRec(s, rec, cpl(callTo(s, walk5ID, types.I64, sp, i64(k), i64(1), i64(2), i64(4), mk16(0, 9))), sp)
	// k = 1000 rotations of (a, b, d) by one: 1000 mod 3 = 1.
	names, want = append(names, "Walk5"), append(want, d(k, 9, 2, 4, 1))
	pargs := make([]mir.Operand, 5)
	for i, o := range []mir.Operand{i64(k), mk16(5, 6), i64(0), i64(8), mk16(1, 2)} {
		pargs[order[i]] = o
	}
	callRec(s, rec, cpl(callTo(s, pairID, types.I64, sp, pargs...)), sp)
	names, want = append(names, "Pair"), append(want, d(5, 6, 1+2*k, 2, k, 8))
	if byPointer {
		c24 := tmp(s, s24, mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(s24).Item, Ops: s.b.AddOperands(i64(0), i64(11), i64(12))}, sp)
		callRec(s, rec, cpl(callTo(s, walk24ID, types.I64, sp, i64(k), c24)), sp)
		names, want = append(names, "Walk24"), append(want, d(k, 11, 12))
		mk48 := func() mir.Operand {
			return tmp(s, s48, mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(s48).Item,
				Ops: s.b.AddOperands(i64(0), i64(1), i64(2), i64(3), i64(4), i64(5))}, sp)
		}
		callRec(s, rec, cpl(callTo(s, walk48ID, types.I64, sp, i64(k), mk48())), sp)
		names, want = append(names, "Walk48"), append(want, d(k, 1, 4, 5+k))
		callRec(s, rec, cpl(callTo(s, walk48SID, types.I64, sp, i64(k), i64(1), i64(2), i64(4), mk48())), sp)
		names, want = append(names, "Walk48S"), append(want, d(5+k, 0, 4, 2, 4, 1))
	}
	s.ret(sp)
	bodies = append(bodies, s.b)
	return e, unitOf(e, bodies, rec), names, want
}

func interiorHarnessIR(m execMode) string {
	return recValIR(m.cc()) + "declare " + m.cc() + "void @\"mk.main.InteriorSuite\"()\n" + `
define internal void @h_main() nounwind {
  call ` + m.cc() + `void @"mk.main.InteriorSuite"()
  call void @h_write(ptr @s.nl, i64 1)
  ret void
}
`
}

func runTailInterior(t *testing.T, m execMode) {
	e, u, names, want := buildTailInteriorUnit(!m.sysv)
	objs := emitAllPacks(t, e, u, m)
	out, code := runPacks(t, m, objs, interiorHarnessIR(m))
	resultVerdict(t, m, out, code, names, want)
}

func TestNativeTailCallInteriorWin64(t *testing.T) {
	t.Parallel()
	runTailInterior(t, modeWin64)
}

// TestNativeTailCallInteriorSysV runs the x86_64-linux code on a Windows
// host, called through x86_64_sysvcc.
func TestNativeTailCallInteriorSysV(t *testing.T) {
	t.Parallel()
	runTailInterior(t, modeSysV)
}

// TestNativeTailCallInteriorLinux links the ELF objects with ld.lld and runs
// the executable on Linux, or under WSL with MK_LINUX=1.
func TestNativeTailCallInteriorLinux(t *testing.T) {
	t.Parallel()
	runTailInterior(t, modeLinux)
}
