// Why: a std.dyn.SharedRef's p is declared &u8 but points at a whole T, the
// type its key names; a const holding one must copy all of T, as T, or a
// run-time Get[T] reads past the copy and E1002 judges u8 instead of T.
//
// What: tests of the serialization of a SharedRef: its pointee is the T its
// key names (bytes, type, a zero-size T), and a key that names no type the
// evaluation made is refused.
//
// How: a hand-built world declares std.dyn.SharedRef { p: &u8, key: u64 },
// std.dyn.erased.Key and an evaluation arena; a const writes a value into the
// arena's page and erases a reference to it, as SharedRef.Of does.

package eval

import (
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

// sharedRefWorld declares std.dyn.SharedRef and Key, and a const R of type
// SharedRef whose p points at the start of an arena page holding val as a
// T (written when T has a size), and whose key is Key[T]() or, when key is
// not nil, that operand.
func sharedRefWorld(t *testing.T, w *world, ty types.TypeID, val int64, key *mir.Operand) types.ItemID {
	t.Helper()
	sref := w.item("std.dyn", "SharedRef", types.KindStruct, &types.StructDecl{PlainView: true, View: true, Fields: []types.FieldDecl{
		{Name: w.in.Intern("p"), Type: w.tab.Ref(types.U8)},
		{Name: w.in.Intern("key"), Type: types.U64},
	}})
	srefT := w.tab.Named(sref, nil)
	keyFn := w.genericFn("std.dyn.erased", "Key", 1, types.U64)
	fd := w.items.Get(keyFn).Decl.(*types.FuncDecl)
	fd.Bodiless, fd.Intrinsic = true, true
	rec, _ := w.arenaWorld()
	pu8 := w.tab.RawPtr(types.U8)
	pt := w.tab.RawPtr(ty)
	cast := w.raw("PtrCast", pu8, pu8)
	write := w.raw("Write", types.Void, pu8, types.U8)

	k := w.constItem("main", "R", srefT, 0)
	x := &seq{bb: w.body(k, srefT)}
	a, base, p, ref, kv := x.local(w.tab.Ref(rec)), x.local(pu8), x.local(pt), x.local(w.tab.Ref(types.U8)), x.local(types.U64)
	next := x.block()
	x.term(x.cur, mir.Terminator{Kind: mir.TermCall, Callee: mir.Callee{Kind: mir.CallBuiltin, Builtin: mir.BuiltinEvalArena}, Dest: lp(a), Target: next, Spawn: mir.NoLocal})
	x.cur = next
	x.assign(x.cur, lp(base), use(mir.Copy(x.b.Place(a, mir.Projection{Kind: mir.ProjDeref, Type: rec}, mir.Projection{Kind: mir.ProjField, A: 0, Type: pu8}))))
	if l, _ := w.Layout(ty); l.Shape.Size > 0 {
		x.call(cast, []types.TypeID{types.U8, ty}, lp(p), cp(base))
		x.call(write, []types.TypeID{ty}, mir.LocalPlace(x.local(types.Void)), cp(p), imm(ty, val))
	}
	x.assign(x.cur, lp(ref), refOf(x.deref(base, types.U8)))
	if key != nil {
		x.assign(x.cur, lp(kv), use(*key))
	} else {
		x.call(keyFn, []types.TypeID{ty}, lp(kv))
	}
	x.assign(x.cur, lp(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: sref, Ops: x.b.AddOperands(cp(ref), cp(kv))})
	x.ret(x.cur)
	x.done()
	return k
}

// TestSharedRefPointeeIsKeyedType: the pointee of a const SharedRef made
// from a u64 is the whole u64 (8 bytes, type u64), not the one byte its &u8
// field names.
func TestSharedRefPointeeIsKeyedType(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	k := sharedRefWorld(t, w, types.U64, 0x0102030405060708, nil)
	r := w.evaluator(0).Eval(constReq(w, k, types.StageBodies))
	if r.Err != nil {
		t.Fatalf("R: %+v", r.Err)
	}
	v := w.consts.Get(r.Value)
	if len(v.Relocs) != 1 || v.Relocs[0].Offset != 0 || v.Relocs[0].Kind != types.RelocData {
		t.Fatalf("R = %+v, want one data reloc at 0", v)
	}
	if got, want := types.LoadUint(v.Bytes[8:], 8), typeKey(w.tab, types.U64); got != want {
		t.Errorf("R.key = %#x, want %#x", got, want)
	}
	p := w.consts.Get(v.Relocs[0].Data)
	if p.Type != types.U64 || len(p.Bytes) != 8 {
		t.Fatalf("pointee is %s of %d bytes, want u64 of 8", w.tab.TypeString(p.Type, nil), len(p.Bytes))
	}
	if got := types.LoadUint(p.Bytes, 8); got != 0x0102030405060708 {
		t.Errorf("pointee = %#x, want 0x0102030405060708", got)
	}
}

// TestSharedRefZeroSizePointee: a SharedRef made from a zero-size T keeps a
// pointee of type T and no bytes.
func TestSharedRefZeroSizePointee(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	_, unit := w.structType("main", "Unit")
	k := sharedRefWorld(t, w, unit, 0, nil)
	r := w.evaluator(0).Eval(constReq(w, k, types.StageBodies))
	if r.Err != nil {
		t.Fatalf("R: %+v", r.Err)
	}
	v := w.consts.Get(r.Value)
	if len(v.Relocs) != 1 {
		t.Fatalf("R = %+v, want one reloc", v)
	}
	if p := w.consts.Get(v.Relocs[0].Data); p.Type != unit || len(p.Bytes) != 0 {
		t.Errorf("pointee is %s of %d bytes, want Unit of 0", w.tab.TypeString(p.Type, nil), len(p.Bytes))
	}
}

// TestSharedRefUnknownKeyRefused: a SharedRef whose key names no type the
// evaluation made is refused (raw-access), never copied as a guessed type.
func TestSharedRefUnknownKeyRefused(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	forged := imm(types.U64, 0x5eed)
	k := sharedRefWorld(t, w, types.U64, 1, &forged)
	wantRefusal(t, w.evaluator(0).Eval(constReq(w, k, types.StageBodies)), types.RefuseRawAccess)
}
