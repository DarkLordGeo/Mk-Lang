// Why: a reference read out of a holder through a projection (a struct
// field, an optional payload, an array element, a reslice of a slice field,
// a borrow of the holder's field, or a projected call argument) still points
// at the borrowed stack slot; if the slot's lifetime ends while that derived
// reference is used, StackColoring reuses the slot and the read sees another
// local's bytes.
//
// What: TestLifetimeDerivedThroughProjection (emitted IR, every target, dev
// and release), TestLifetimeDerivedStackReuse (-O3 frame sizes) and
// TestLifetimeDerivedExecution (executables at -O0 and -O3).
//
// How: each case borrows a 512-byte array `a` through an opaque extern
// identity, wraps the borrow in a holder through a bodied call, derives a
// reference from the holder through a projection (or an extern call, a
// projected call destination, a moved payload, a call argument), ends `a`'s
// scope, fills a sibling 512-byte slot, and then reads a[17] through the
// derived reference. Cases where the derived value carries no reference past
// the scope end (including one passed only to a void extern) are controls
// that keep `a`'s lifetime.end and let the two slots merge.

package codegen

import (
	"fmt"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

// derivedKit is the shared environment of the derived-reference cases.
type derivedKit struct {
	e     *testEnv
	arr   types.TypeID // [512]u8
	ptr   types.TypeID // &[512]u8
	sl    types.TypeID // []u8
	w     types.TypeID // W { fa: &[512]u8, fb: u8 }
	n     types.TypeID // N { inner: W }
	s     types.TypeID // S { fs: []u8 }
	pair  types.TypeID // [2]&[512]u8
	r     types.TypeID // P { refs: [2]&[512]u8 }
	opt   types.TypeID // ?&[512]u8
	c512  types.ConstArg
	rawOf types.ItemID
	// launder (an identity) and sink (a no-op) are bodiless externs; the
	// execution test defines them, so the optimizer cannot see through them.
	launder types.ItemID
	sink    types.ItemID
	wrapP   *fnb
	wrapN   *fnb
	someP   *fnb
	wrapS   *fnb
	wrapR   *fnb
	idP     *fnb
	touch   *fnb
	bodies  []*mir.Body
}

func newDerivedKit() *derivedKit {
	e := newTestEnv()
	k := &derivedKit{e: e}
	k.c512 = types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, 512), Type: types.Int}
	c2 := types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, 2), Type: types.Int}
	k.arr = e.tt.Array(k.c512, types.U8)
	k.ptr = e.tt.Ref(k.arr)
	k.sl = e.tt.Slice(types.U8)
	k.w = e.structT("W", k.ptr, types.U8)
	k.n = e.structT("N", k.w)
	k.s = e.structT("S", k.sl)
	k.pair = e.tt.Array(c2, k.ptr)
	k.r = e.structT("P", k.pair)
	k.opt = e.tt.Optional(k.ptr)
	k.rawOf = e.fnIn("std.raw", "", "Of", []types.TypeID{k.ptr}, e.tt.RawPtr(k.arr), true)
	k.launder = externIn(e, "main", "DerivedLaunder", []types.TypeID{k.ptr}, k.ptr)
	k.sink = externIn(e, "main", "DerivedSink", []types.TypeID{k.ptr}, types.Void)

	one := []types.TypeID{k.ptr}
	k.wrapP = e.body(e.fn("WrapP", one, k.w, 0))
	{
		f := k.wrapP
		sp := f.at(1, 1)
		f.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(k.w).Item,
			Ops: f.b.AddOperands(mir.Copy(place(1)), mir.Imm(types.U8, 1)), Type: k.w}, sp)
		f.ret(sp)
	}
	k.wrapN = e.body(e.fn("WrapN", one, k.n, 0))
	{
		f := k.wrapN
		sp := f.at(2, 1)
		tmp := f.local(k.w)
		f.assign(place(tmp), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(k.w).Item,
			Ops: f.b.AddOperands(mir.Copy(place(1)), mir.Imm(types.U8, 1)), Type: k.w}, sp)
		f.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(k.n).Item,
			Ops: f.b.AddOperands(mir.Move(place(tmp))), Type: k.n}, sp)
		f.ret(sp)
	}
	k.someP = e.body(e.fn("SomeP", one, k.opt, 0))
	{
		f := k.someP
		sp := f.at(3, 1)
		f.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggSome, Ops: f.b.AddOperands(mir.Copy(place(1))), Type: k.opt}, sp)
		f.ret(sp)
	}
	k.wrapS = e.body(e.fn("WrapS", one, k.s, 0))
	{
		f := k.wrapS
		sp := f.at(4, 1)
		tmp := f.local(k.sl)
		f.assign(place(tmp), mir.Rvalue{Kind: mir.RvSlice, Borrow: mir.Shared,
			Place: f.b.Place(1, mir.Projection{Kind: mir.ProjDeref, Type: k.arr})}, sp)
		f.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(k.s).Item,
			Ops: f.b.AddOperands(mir.Copy(place(tmp))), Type: k.s}, sp)
		f.ret(sp)
	}
	k.wrapR = e.body(e.fn("WrapR", one, k.r, 0))
	{
		f := k.wrapR
		sp := f.at(5, 1)
		tmp := f.local(k.pair)
		f.assign(place(tmp), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggArray,
			Ops: f.b.AddOperands(mir.Copy(place(1)), mir.Copy(place(1))), Type: k.pair}, sp)
		f.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(k.r).Item,
			Ops: f.b.AddOperands(mir.Move(place(tmp))), Type: k.r}, sp)
		f.ret(sp)
	}
	k.idP = e.body(e.fn("IdP", one, k.ptr, 0))
	{
		f := k.idP
		sp := f.at(6, 1)
		f.assign(place(0), use(mir.Copy(place(1))), sp)
		f.ret(sp)
	}
	// Touch(p, d) is p[17] + d.
	k.touch = e.body(e.fn("Touch", []types.TypeID{k.ptr, types.U8}, types.U8, 0))
	{
		f := k.touch
		sp := f.at(7, 1)
		f.assign(place(0), bin(mir.AddWrap, mir.Copy(k.elem17(f, 1)), mir.Copy(place(2))), sp)
		f.ret(sp)
	}
	k.bodies = []*mir.Body{k.wrapP.b, k.wrapN.b, k.someP.b, k.wrapS.b, k.wrapR.b, k.idP.b, k.touch.b}
	return k
}

// elem17 is the place (*p)[17].
func (k *derivedKit) elem17(f *fnb, p mir.LocalID) mir.Place {
	return f.b.Place(p, mir.Projection{Kind: mir.ProjDeref, Type: k.arr}, mir.Projection{Kind: mir.ProjField, A: 17, Type: types.U8})
}

func (k *derivedKit) call(f *fnb, callee types.ItemID, dest mir.Place, sp mir.SpanID, args ...mir.Operand) {
	f.callTo(direct(callee), dest, mir.NoLocal, sp, args...)
}

// derivedCase builds, before a's scope ends, a holder from pa = &a and a
// value derived from it; read then runs after the scope end and the sibling
// slot's use, and returns a u8 local holding a[17] (42).
type derivedCase struct {
	name string
	// keep: no reference to `a` is used after its scope end, so `a` keeps
	// its lifetime.end.
	keep  bool
	build func(k *derivedKit, f *fnb, sp mir.SpanID, pa mir.LocalID) (read func() mir.LocalID)
}

var derivedCases = []derivedCase{
	{name: "FieldCopy", build: func(k *derivedKit, f *fnb, sp mir.SpanID, pa mir.LocalID) func() mir.LocalID {
		w, x := f.local(k.w), f.local(k.ptr)
		k.call(f, k.wrapP.item, place(w), sp, mir.Copy(place(pa)))
		f.assign(place(x), use(mir.Copy(f.b.Place(w, mir.Projection{Kind: mir.ProjField, A: 0, Type: k.ptr}))), sp)
		return func() mir.LocalID { return k.readPtr(f, sp, x) }
	}},
	{name: "NestedFieldCopy", build: func(k *derivedKit, f *fnb, sp mir.SpanID, pa mir.LocalID) func() mir.LocalID {
		n, x := f.local(k.n), f.local(k.ptr)
		k.call(f, k.wrapN.item, place(n), sp, mir.Copy(place(pa)))
		f.assign(place(x), use(mir.Copy(f.b.Place(n, mir.Projection{Kind: mir.ProjField, A: 0, Type: k.w},
			mir.Projection{Kind: mir.ProjField, A: 0, Type: k.ptr}))), sp)
		return func() mir.LocalID { return k.readPtr(f, sp, x) }
	}},
	{name: "OptionalPayload", build: func(k *derivedKit, f *fnb, sp mir.SpanID, pa mir.LocalID) func() mir.LocalID {
		o, x := f.local(k.opt), f.local(k.ptr)
		k.call(f, k.someP.item, place(o), sp, mir.Copy(place(pa)))
		f.assign(place(x), use(mir.Copy(f.b.Place(o, mir.Projection{Kind: mir.ProjDowncast, Sel: mir.SelSome, Type: k.opt},
			mir.Projection{Kind: mir.ProjField, A: 0, Type: k.ptr}))), sp)
		return func() mir.LocalID { return k.readPtr(f, sp, x) }
	}},
	{name: "ArrayElementOfField", build: func(k *derivedKit, f *fnb, sp mir.SpanID, pa mir.LocalID) func() mir.LocalID {
		r, i, x := f.local(k.r), f.local(types.Int), f.local(k.ptr)
		k.call(f, k.wrapR.item, place(r), sp, mir.Copy(place(pa)))
		f.assign(place(i), use(mir.Imm(types.Int, 1)), sp)
		f.assign(place(x), use(mir.Copy(f.b.Place(r, mir.Projection{Kind: mir.ProjField, A: 0, Type: k.pair},
			mir.Projection{Kind: mir.ProjIndex, A: uint32(i), Type: k.ptr}))), sp)
		return func() mir.LocalID { return k.readPtr(f, sp, x) }
	}},
	{name: "ResliceOfSliceField", build: func(k *derivedKit, f *fnb, sp mir.SpanID, pa mir.LocalID) func() mir.LocalID {
		s, sub := f.local(k.s), f.local(k.sl)
		k.call(f, k.wrapS.item, place(s), sp, mir.Copy(place(pa)))
		f.assign(place(sub), mir.Rvalue{Kind: mir.RvSlice, Borrow: mir.Shared,
			Place: f.b.Place(s, mir.Projection{Kind: mir.ProjField, A: 0, Type: k.sl}),
			HasLo: true, A: mir.Imm(types.Int, 17), HasHi: true, B: mir.Imm(types.Int, 20)}, sp)
		return func() mir.LocalID {
			i, v := f.local(types.Int), f.local(types.U8)
			f.assign(place(i), use(mir.Imm(types.Int, 0)), sp)
			f.assign(place(v), use(mir.Copy(f.b.Place(sub, mir.Projection{Kind: mir.ProjIndex, A: uint32(i), Type: types.U8}))), sp)
			return v
		}
	}},
	{name: "BorrowOfFieldThenDeref", build: func(k *derivedKit, f *fnb, sp mir.SpanID, pa mir.LocalID) func() mir.LocalID {
		w, rr := f.local(k.w), f.local(k.e.tt.Ref(k.ptr))
		k.call(f, k.wrapP.item, place(w), sp, mir.Copy(place(pa)))
		f.assign(place(rr), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Shared,
			Place: f.b.Place(w, mir.Projection{Kind: mir.ProjField, A: 0, Type: k.ptr})}, sp)
		return func() mir.LocalID {
			x := f.local(k.ptr)
			f.assign(place(x), use(mir.Copy(f.b.Place(rr, mir.Projection{Kind: mir.ProjDeref, Type: k.ptr}))), sp)
			return k.readPtr(f, sp, x)
		}
	}},
	{name: "ProjectedArgToCall", build: func(k *derivedKit, f *fnb, sp mir.SpanID, pa mir.LocalID) func() mir.LocalID {
		w, y := f.local(k.w), f.local(k.ptr)
		k.call(f, k.wrapP.item, place(w), sp, mir.Copy(place(pa)))
		k.call(f, k.idP.item, place(y), sp, mir.Copy(f.b.Place(w, mir.Projection{Kind: mir.ProjField, A: 0, Type: k.ptr})))
		return func() mir.LocalID { return k.readPtr(f, sp, y) }
	}},
	{name: "ProjectedArgChain", build: func(k *derivedKit, f *fnb, sp mir.SpanID, pa mir.LocalID) func() mir.LocalID {
		w, w2, x := f.local(k.w), f.local(k.w), f.local(k.ptr)
		k.call(f, k.wrapP.item, place(w), sp, mir.Copy(place(pa)))
		k.call(f, k.wrapP.item, place(w2), sp, mir.Copy(f.b.Place(w, mir.Projection{Kind: mir.ProjField, A: 0, Type: k.ptr})))
		f.assign(place(x), use(mir.Copy(f.b.Place(w2, mir.Projection{Kind: mir.ProjField, A: 0, Type: k.ptr}))), sp)
		return func() mir.LocalID { return k.readPtr(f, sp, x) }
	}},
	{name: "ProjectedArgToRaw", build: func(k *derivedKit, f *fnb, sp mir.SpanID, pa mir.LocalID) func() mir.LocalID {
		w, rp := f.local(k.w), f.local(k.e.tt.RawPtr(k.arr))
		k.call(f, k.wrapP.item, place(w), sp, mir.Copy(place(pa)))
		k.call(f, k.rawOf, place(rp), sp, mir.Copy(f.b.Place(w, mir.Projection{Kind: mir.ProjField, A: 0, Type: k.ptr})))
		return func() mir.LocalID {
			v := f.local(types.U8)
			f.assign(place(v), use(mir.Copy(k.elem17(f, rp))), sp)
			return v
		}
	}},
	{name: "StoreIntoOtherLocalField", build: func(k *derivedKit, f *fnb, sp mir.SpanID, pa mir.LocalID) func() mir.LocalID {
		w, g := f.local(k.w), f.local(k.w)
		k.call(f, k.wrapP.item, place(w), sp, mir.Copy(place(pa)))
		f.assign(f.b.Place(g, mir.Projection{Kind: mir.ProjField, A: 0, Type: k.ptr}),
			use(mir.Copy(f.b.Place(w, mir.Projection{Kind: mir.ProjField, A: 0, Type: k.ptr}))), sp)
		f.assign(f.b.Place(g, mir.Projection{Kind: mir.ProjField, A: 1, Type: types.U8}), use(mir.Imm(types.U8, 0)), sp)
		return func() mir.LocalID {
			x := f.local(k.ptr)
			f.assign(place(x), use(mir.Copy(f.b.Place(g, mir.Projection{Kind: mir.ProjField, A: 0, Type: k.ptr}))), sp)
			return k.readPtr(f, sp, x)
		}
	}},
	{name: "ExternReturnsPtr", build: func(k *derivedKit, f *fnb, sp mir.SpanID, pa mir.LocalID) func() mir.LocalID {
		w, y := f.local(k.w), f.local(k.ptr)
		k.call(f, k.wrapP.item, place(w), sp, mir.Copy(place(pa)))
		k.call(f, k.launder, place(y), sp, mir.Copy(f.b.Place(w, mir.Projection{Kind: mir.ProjField, A: 0, Type: k.ptr})))
		return func() mir.LocalID { return k.readPtr(f, sp, y) }
	}},
	{name: "ProjectedCallDest", build: func(k *derivedKit, f *fnb, sp mir.SpanID, pa mir.LocalID) func() mir.LocalID {
		w, g := f.local(k.w), f.local(k.w)
		k.call(f, k.wrapP.item, place(w), sp, mir.Copy(place(pa)))
		k.call(f, k.idP.item, f.b.Place(g, mir.Projection{Kind: mir.ProjField, A: 0, Type: k.ptr}), sp,
			mir.Copy(f.b.Place(w, mir.Projection{Kind: mir.ProjField, A: 0, Type: k.ptr})))
		f.assign(f.b.Place(g, mir.Projection{Kind: mir.ProjField, A: 1, Type: types.U8}), use(mir.Imm(types.U8, 0)), sp)
		return func() mir.LocalID {
			x := f.local(k.ptr)
			f.assign(place(x), use(mir.Copy(f.b.Place(g, mir.Projection{Kind: mir.ProjField, A: 0, Type: k.ptr}))), sp)
			return k.readPtr(f, sp, x)
		}
	}},
	{name: "MovePayload", build: func(k *derivedKit, f *fnb, sp mir.SpanID, pa mir.LocalID) func() mir.LocalID {
		o, x := f.local(k.opt), f.local(k.ptr)
		k.call(f, k.someP.item, place(o), sp, mir.Copy(place(pa)))
		f.assign(place(x), use(mir.Move(f.b.Place(o, mir.Projection{Kind: mir.ProjDowncast, Sel: mir.SelSome, Type: k.opt},
			mir.Projection{Kind: mir.ProjField, A: 0, Type: k.ptr}))), sp)
		return func() mir.LocalID { return k.readPtr(f, sp, x) }
	}},
	{name: "TermOnlyUse", build: func(k *derivedKit, f *fnb, sp mir.SpanID, pa mir.LocalID) func() mir.LocalID {
		w, x := f.local(k.w), f.local(k.ptr)
		k.call(f, k.wrapP.item, place(w), sp, mir.Copy(place(pa)))
		f.assign(place(x), use(mir.Copy(f.b.Place(w, mir.Projection{Kind: mir.ProjField, A: 0, Type: k.ptr}))), sp)
		return func() mir.LocalID {
			v := f.local(types.U8)
			k.call(f, k.touch.item, place(v), sp, mir.Copy(place(x)), mir.Imm(types.U8, 0))
			return v
		}
	}},
	// Controls: nothing derived from `a` is read after its scope end.
	{name: "ProjectedArgToVoidExtern", keep: true, build: func(k *derivedKit, f *fnb, sp mir.SpanID, pa mir.LocalID) func() mir.LocalID {
		w, z := f.local(k.w), f.local(types.Void)
		k.call(f, k.wrapP.item, place(w), sp, mir.Copy(place(pa)))
		k.call(f, k.sink, place(z), sp, mir.Copy(f.b.Place(w, mir.Projection{Kind: mir.ProjField, A: 0, Type: k.ptr})))
		v := k.readPtr(f, sp, pa)
		return func() mir.LocalID { return v }
	}},
	{name: "WholeArgToVoidExtern", keep: true, build: func(k *derivedKit, f *fnb, sp mir.SpanID, pa mir.LocalID) func() mir.LocalID {
		z := f.local(types.Void)
		k.call(f, k.sink, place(z), sp, mir.Copy(place(pa)))
		v := k.readPtr(f, sp, pa)
		return func() mir.LocalID { return v }
	}},
	{name: "DerivedDiesInScope", keep: true, build: func(k *derivedKit, f *fnb, sp mir.SpanID, pa mir.LocalID) func() mir.LocalID {
		w, x := f.local(k.w), f.local(k.ptr)
		k.call(f, k.wrapP.item, place(w), sp, mir.Copy(place(pa)))
		f.assign(place(x), use(mir.Copy(f.b.Place(w, mir.Projection{Kind: mir.ProjField, A: 0, Type: k.ptr}))), sp)
		v := k.readPtr(f, sp, x)
		return func() mir.LocalID { return v }
	}},
	{name: "ScalarFieldAfterScope", keep: true, build: func(k *derivedKit, f *fnb, sp mir.SpanID, pa mir.LocalID) func() mir.LocalID {
		w, n := f.local(k.w), f.local(types.U8)
		k.call(f, k.wrapP.item, place(w), sp, mir.Copy(place(pa)))
		f.assign(place(n), use(mir.Copy(f.b.Place(w, mir.Projection{Kind: mir.ProjField, A: 1, Type: types.U8}))), sp)
		return func() mir.LocalID {
			v := f.local(types.U8)
			f.assign(place(v), bin(mir.AddWrap, mir.Copy(place(n)), mir.Imm(types.U8, 41)), sp)
			return v
		}
	}},
	{name: "ScalarThroughProjectedDeref", keep: true, build: func(k *derivedKit, f *fnb, sp mir.SpanID, pa mir.LocalID) func() mir.LocalID {
		w, v := f.local(k.w), f.local(types.U8)
		k.call(f, k.wrapP.item, place(w), sp, mir.Copy(place(pa)))
		f.assign(place(v), use(mir.Copy(f.b.Place(w, mir.Projection{Kind: mir.ProjField, A: 0, Type: k.ptr},
			mir.Projection{Kind: mir.ProjDeref, Type: k.arr}, mir.Projection{Kind: mir.ProjField, A: 17, Type: types.U8}))), sp)
		return func() mir.LocalID { return v }
	}},
}

func (k *derivedKit) readPtr(f *fnb, sp mir.SpanID, x mir.LocalID) mir.LocalID {
	v := f.local(types.U8)
	f.assign(place(v), use(mir.Copy(k.elem17(f, x))), sp)
	return v
}

// derivedFn builds Run<name>(): i64 for c: a = [42; 512]; pa =
// launder(&a); c.build; scope end a; other = [99; 512]; s1 =
// Touch(launder(&other), 1); scope end other; return s1 + read() - 142,
// which is 0 when a[17] survived. The opaque launder keeps both arrays in
// memory at -O3 and makes the later reads through pa plain pointer loads, so
// StackColoring merges the two slots whenever `a`'s lifetime ends.
func (k *derivedKit) derivedFn(c derivedCase) *mir.Body {
	e := k.e
	item := e.fn("Run"+c.name, nil, types.I64, 0)
	e.items.Get(item).Decl.(*types.FuncDecl).Sig.Extern = true
	f := e.body(item)
	sp := f.at(10, 1)
	a, pa0, pa := f.local(k.arr), f.local(k.ptr), f.local(k.ptr)
	f.assign(place(a), mir.Rvalue{Kind: mir.RvRepeat, A: mir.Imm(types.U8, 42), Len: k.c512, Type: k.arr}, sp)
	f.assign(place(pa0), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Shared, Place: place(a)}, sp)
	k.call(f, k.launder, place(pa), sp, mir.Copy(place(pa0)))
	read := c.build(k, f, sp, pa)
	addScopeEnd(f, a, sp)

	other, po0, po, s1 := f.local(k.arr), f.local(k.ptr), f.local(k.ptr), f.local(types.U8)
	f.assign(place(other), mir.Rvalue{Kind: mir.RvRepeat, A: mir.Imm(types.U8, 99), Len: k.c512, Type: k.arr}, sp)
	f.assign(place(po0), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Shared, Place: place(other)}, sp)
	k.call(f, k.launder, place(po), sp, mir.Copy(place(po0)))
	k.call(f, k.touch.item, place(s1), sp, mir.Copy(place(po)), mir.Imm(types.U8, 1))
	addScopeEnd(f, other, sp)

	v := read()
	sum, ext := f.local(types.U8), f.local(types.I64)
	f.assign(place(sum), bin(mir.AddWrap, mir.Copy(place(s1)), mir.Copy(place(v))), sp)
	f.assign(place(ext), mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastLossless, A: mir.Copy(place(sum)), Type: types.I64}, sp)
	f.assign(place(0), bin(mir.SubWrap, mir.Copy(place(ext)), mir.Imm(types.I64, 142)), sp)
	f.ret(sp)
	return f.b
}

func derivedUnit() (*derivedKit, *Unit) {
	k := newDerivedKit()
	bodies := append([]*mir.Body(nil), k.bodies...)
	for _, c := range derivedCases {
		bodies = append(bodies, k.derivedFn(c))
	}
	return k, unitOf(k.e, bodies, k.rawOf, k.launder, k.sink)
}

func TestLifetimeDerivedThroughProjection(t *testing.T) {
	t.Parallel()
	k, u := derivedUnit()
	for _, target := range types.Targets() {
		for _, prof := range []types.Profile{types.Dev, types.Release} {
			ll := emit(t, k.e, u, target, prof)
			for _, c := range derivedCases {
				txt := fnText(ll, "mk.main.Run"+c.name)
				if txt == "" {
					t.Fatalf("%s: mk.main.Run%s not emitted", target.Name, c.name)
				}
				// `other` always ends; `a` ends only when nothing derived from it outlives its scope.
				want := 1
				if c.keep {
					want = 2
				}
				if got := strings.Count(txt, "llvm.lifetime.end.p0(i64 512"); got != want {
					t.Errorf("%s %v Run%s: %d lifetime.end(512), want %d:\n%s", target.Name, prof, c.name, got, want, txt)
				}
			}
		}
	}
}

// derivedExterns defines the bodiless externs of derivedKit for a harness.
const derivedExterns = `
define ptr @DerivedLaunder(ptr %p) noinline nounwind {
  ret ptr %p
}

define void @DerivedSink(ptr %p) noinline nounwind {
  ret void
}
`

// TestLifetimeDerivedStackReuse compiles the cases at -O3 and checks each
// Run frame: where `a` must outlive its scope, `a` and `other` keep two
// 512-byte slots (a frame of at least 1024 bytes); in the controls
// StackColoring merges them (a frame under 1024 bytes).
func TestLifetimeDerivedStackReuse(t *testing.T) {
	t.Parallel()
	k, u := derivedUnit()
	for _, target := range []types.Target{types.X86_64Windows, types.X86_64Linux, types.Aarch64Linux} {
		t.Run(target.Name, func(t *testing.T) {
			ll := emit(t, k.e, u, target, types.Release)
			asm := clangAsm(t, target, t.TempDir(), "derived", ll, "-O3")
			for _, c := range derivedCases {
				fnAsm := ret3AsmFunc(asm, "mk.main.Run"+c.name)
				if fnAsm == "" {
					t.Fatalf("Run%s missing from asm", c.name)
				}
				stk := maxStackAlloc(fnAsm, target)
				if c.keep && stk >= 1024 {
					t.Errorf("control Run%s: frame %d bytes >= 1024, the slots were not merged:\n%s", c.name, stk, fnAsm)
				} else if !c.keep && stk < 1024 {
					t.Errorf("Run%s: frame %d bytes < 1024, `a` shares its slot with `other` while a derived reference is live:\n%s", c.name, stk, fnAsm)
				}
			}
		})
	}
}

func TestLifetimeDerivedExecution(t *testing.T) {
	t.Parallel()
	k, u := derivedUnit()
	var decls, calls strings.Builder
	for i, c := range derivedCases {
		fmt.Fprintf(&decls, "declare i64 @\"mk.main.Run%s\"() nounwind\n", c.name)
		fmt.Fprintf(&calls, "  %%r%d = call i64 @\"mk.main.Run%s\"()\n  %%z%d = icmp ne i64 %%r%d, 0\n  br i1 %%z%d, label %%fail%d, label %%ok%d\nfail%d:\n  call void @h_exit(i32 %d)\n  unreachable\nok%d:\n",
			i, c.name, i, i, i, i, i, i, i+1, i)
	}
	for _, target := range runTargets {
		for _, tc := range []struct {
			name string
			prof types.Profile
			opt  string
		}{
			{"O0", types.Dev, "-O0"},
			{"O3", types.Release, "-O3"},
		} {
			t.Run(target.Name+"-"+tc.name, func(t *testing.T) {
				ll := emit(t, k.e, u, target, tc.prof)
				dir := t.TempDir()
				osIR, kernel := harnessOS(target)
				harness := osIR + decls.String() + derivedExterns + "define void @\"mk.std.task.Start\"(ptr %sp) noreturn nounwind {\n" +
					calls.String() + "  call void @h_exit(i32 0)\n  unreachable\n}\n"
				sup := clangC(t, target, dir, "sup", supportLL(t, target), "-O2")
				mkObj := clangC(t, target, dir, "mk", ll, tc.opt)
				hObj := clangC(t, target, dir, "h", harness, "-O0")
				exe := linkExe(t, target, dir, []string{sup, mkObj, hObj}, linkOpts{kernel: kernel, release: tc.prof == types.Release})
				if _, code := runExe(t, target, exe, ""); code > 0 && code <= len(derivedCases) {
					t.Fatalf("%s %s: Run%s read a[17] from a reused slot", target.Name, tc.name, derivedCases[code-1].name)
				} else if code != 0 {
					t.Fatalf("%s %s: exit %d", target.Name, tc.name, code)
				}
			})
		}
	}
}
