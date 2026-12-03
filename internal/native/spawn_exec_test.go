// Why: a spawn, a join and the scope intrinsics call std.task's runtime with
// arguments whose layout the runtime relies on (the argument block, the
// thunk's signature, the scope's error record); a wrong offset or a lost
// error shows only when the program runs.
//
// What: TestNativeSpawnWin64, TestNativeSpawnSysV (System V code run on a
// Windows host), TestNativeSpawnLinux (the ELF executable, run with
// MK_LINUX=1), TestNativeSpawnThunkSymbols and TestNativeSpawnFallbacks.
//
// How: the harness defines every std.task entry as a stub that prints what
// it receives: Spawn runs the thunk at once on a zeroed error buffer and
// prints the thunk's result and the buffer. The callees print their
// arguments. Go lists the expected numbers; "*" matches any. The error
// record of Scope[EW] is given a layout of its own, so widening a callee's
// error moves each field.

package native

import (
	"bytes"
	"debug/elf"
	"debug/pe"
	"math"
	"strconv"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

// spawnUnit is the unit TestNativeSpawn* runs and the output it must print.
type spawnUnit struct {
	e    *testEnv
	u    *Unit
	want []string
}

// buildSpawnUnit builds the callees, Sub and Sub2 (in pack 1) and
// SpawnSuite; the std.task entry named omit is left out of the unit.
func buildSpawnUnit(omit string) spawnUnit {
	e := newTestEnv()
	rec := recVal(e)
	i64T, u8p := types.I64, e.tt.RawPtr(types.U8)
	ioT := e.tt.Named(e.itemIn("std.core", types.ItemKey("std.core", "Io"), "Io", types.KindStruct,
		&types.StructDecl{Fields: []types.FieldDecl{{Type: types.U64}, {Type: types.U64}}}), nil)
	words := make([]types.FieldDecl, 16)
	for i := range words {
		words[i] = types.FieldDecl{Type: types.U64}
	}
	scopeID := e.itemIn("std.core", types.ItemKey("std.core", "Scope"), "Scope", types.KindStruct, &types.StructDecl{Fields: words})
	scopeT := e.tt.Named(scopeID, nil)
	scopeOf := func(es types.ErrorSetID) types.TypeID {
		return e.tt.Named(scopeID, []types.GenericArg{{Type: e.tt.ErrorSetType(es)}})
	}
	stackT := e.enumT("StackSize", types.NoType, []uint64{0, 1, 2}, nil, nil, []types.TypeID{i64T})
	limitsT := e.structT("Limits", i64T, stackT)
	durT := e.structT("Duration", i64T)
	optDur := e.tt.Optional(durT)
	s24 := e.structT("S24", i64T, i64T, i64T)
	h16 := e.tt.Named(e.item("H16", types.KindStruct, &types.StructDecl{Align: 16, Fields: []types.FieldDecl{{Type: i64T}, {Type: i64T}}}), nil)
	rs := e.tt.Ref(scopeT)
	thunkT := e.tt.Fn(types.FnType{Params: []types.FnParam{{Type: e.tt.RawPtr(ioT)}, {Type: u8p}, {Type: u8p}}, Result: types.Bool})

	var runtimeIDs []types.ItemID
	entry := func(name string, params []types.TypeID, res types.TypeID) {
		id := e.fnIn("std.task", "", name, params, res, false)
		if name != omit {
			runtimeIDs = append(runtimeIDs, id)
		}
	}
	entry("Enter", []types.TypeID{u8p, ioT, i64T, stackT, i64T, u8p}, types.Void)
	entry("SpawnAlloc", []types.TypeID{rs, i64T, i64T, u8p}, u8p)
	entry("Spawn", []types.TypeID{rs, thunkT, u8p}, types.Void)
	entry("Join", []types.TypeID{rs, types.Bool}, types.Void)
	entry("Cancel", []types.TypeID{rs}, types.Void)
	entry("CancelAfter", []types.TypeID{rs, durT}, types.Void)
	entry("Expired", []types.TypeID{rs}, types.Bool)
	entry("Remaining", []types.TypeID{rs}, optDur)

	errA, errB := e.errItem("ErrA", i64T), e.errItem("ErrB", i64T, i64T)
	codeA := strconv.FormatUint(uint64(types.ErrorCode(types.ItemKey("main", "ErrA"))), 10)
	codeB := strconv.FormatUint(uint64(types.ErrorCode(types.ItemKey("main", "ErrB"))), 10)
	e1 := e.tt.ErrorSet([]types.ErrorMember{{Item: errA}})
	e2 := e.tt.ErrorSet([]types.ErrorMember{{Item: errB}})
	ew := e.tt.ErrorSet([]types.ErrorMember{{Item: errA}, {Item: errB}})
	// EW!void: ErrA's field at 16, ErrB's at 24 and 8.
	e.layouts[e.tt.ErrorUnion(ew, types.Void)] = &types.Layout{
		Shape: types.Shape{Size: 32, Align: 8}, HasTag: true, Tag: types.TagLayout{Offset: 0, Size: 4},
		Variants: []types.VariantLayout{{Discr: 0},
			{Discr: uint64(types.ErrorCode(types.ItemKey("main", "ErrA"))), Fields: []types.FieldLayout{{Offset: 16, Type: i64T}}},
			{Discr: uint64(types.ErrorCode(types.ItemKey("main", "ErrB"))), Fields: []types.FieldLayout{{Offset: 24, Type: i64T}, {Offset: 8, Type: i64T}}}},
	}

	intr := func(owner, name string, params []types.TypeID, res types.TypeID) types.ItemID {
		return e.fnIn("std.core", owner, name, params, res, true)
	}
	ioScope := intr("Io", "Scope", []types.TypeID{ioT}, scopeT)
	ioScopeOf := intr("Io", "ScopeOf", []types.TypeID{ioT}, scopeOf(ew))
	ioScopeWith := intr("Io", "ScopeWith", []types.TypeID{ioT, limitsT}, scopeT)
	scCancel := intr("Scope", "Cancel", []types.TypeID{rs}, types.Void)
	scCancelAfter := intr("Scope", "CancelAfter", []types.TypeID{rs, durT}, types.Void)
	scExpired := intr("Scope", "Expired", []types.TypeID{rs}, types.Bool)
	scRemaining := intr("Scope", "Remaining", []types.TypeID{rs}, optDur)

	recOpt := e.fn("rec_opt", []types.TypeID{optDur}, types.Void, 0)
	e.items.Get(recOpt).Decl.(*types.FuncDecl).Sig.Extern = true

	var bodies []*mir.Body
	cast := func(f *fnb, k mir.CastKind, op mir.Operand, sp mir.SpanID) mir.Operand {
		return tmp(f, i64T, mir.Rvalue{Kind: mir.RvCast, Cast: k, A: op, Type: i64T}, sp)
	}
	agg := func(f *fnb, ty types.TypeID, sp mir.SpanID, ops ...mir.Operand) mir.Operand {
		return tmp(f, ty, mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(ty).Item, Ops: f.b.AddOperands(ops...)}, sp)
	}
	fail := func(f *fnb, es types.ErrorSetID, err types.ItemID, sp mir.SpanID, fields ...mir.Operand) {
		ev := f.local(e.tt.ErrorSetType(es))
		f.assign(place(ev), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggError, Item: err, Ops: f.b.AddOperands(fields...)}, sp)
		f.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggErr, Ops: f.b.AddOperands(cpl(ev))}, sp)
		f.ret(sp)
	}

	// W1(a, b) prints a and b.
	w1 := e.fn("W1", []types.TypeID{i64T, i64T}, types.Void, 0)
	{
		f := e.body(w1)
		sp := f.at(1, 1)
		callRec(f, rec, cpl(1), sp)
		callRec(f, rec, cpl(2), sp)
		f.ret(sp)
		bodies = append(bodies, f.b)
	}
	// WMix(x: u8, s: S24, h: H16 (16-aligned), g: f64, y: i32) prints each.
	wmix := e.fn("WMix", []types.TypeID{types.U8, s24, h16, types.F64, types.I32}, types.Void, 0)
	{
		f := e.body(wmix)
		sp := f.at(2, 1)
		callRec(f, rec, cast(f, mir.CastLossless, cpl(1), sp), sp)
		for j := 0; j < 3; j++ {
			callRec(f, rec, fieldOf(f, 2, j, i64T), sp)
		}
		for j := 0; j < 2; j++ {
			callRec(f, rec, fieldOf(f, 3, j, i64T), sp)
		}
		callRec(f, rec, cast(f, mir.CastChecked, cpl(4), sp), sp)
		callRec(f, rec, cast(f, mir.CastLossless, cpl(5), sp), sp)
		f.ret(sp)
		bodies = append(bodies, f.b)
	}
	// WSret(a): S24 prints a and returns through a hidden pointer.
	wsret := e.fn("WSret", []types.TypeID{i64T}, s24, 0)
	{
		f := e.body(wsret)
		sp := f.at(3, 1)
		callRec(f, rec, cpl(1), sp)
		f.assign(place(0), use(agg(f, s24, sp, cpl(1), cpl(1), cpl(1))), sp)
		f.ret(sp)
		bodies = append(bodies, f.b)
	}
	// WFail(n): E1!void prints n and fails with ErrA(n) unless n is 0.
	wfail := e.fn("WFail", []types.TypeID{i64T}, types.Void, e1)
	{
		f := e.body(wfail)
		sp := f.at(4, 1)
		callRec(f, rec, cpl(1), sp)
		zero := ifZero(f, cpl(1), sp)
		fail(f, e1, errA, sp, cpl(1))
		f.cur = zero
		f.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggOk, Type: e.tt.ErrorUnion(e1, types.Void)}, sp)
		f.ret(sp)
		bodies = append(bodies, f.b)
	}
	// WFailS(n): E1!S24, returned through a hidden pointer, fails as WFail.
	wfailS := e.fn("WFailS", []types.TypeID{i64T}, s24, e1)
	{
		f := e.body(wfailS)
		sp := f.at(5, 1)
		callRec(f, rec, cpl(1), sp)
		zero := ifZero(f, cpl(1), sp)
		fail(f, e1, errA, sp, cpl(1))
		f.cur = zero
		f.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggOk, Ops: f.b.AddOperands(agg(f, s24, sp, i64(1), i64(2), i64(3)))}, sp)
		f.ret(sp)
		bodies = append(bodies, f.b)
	}
	// WFail2(a, b): E2!void prints a and fails with ErrB(a, b).
	wfail2 := e.fn("WFail2", []types.TypeID{i64T, i64T}, types.Void, e2)
	{
		f := e.body(wfail2)
		sp := f.at(6, 1)
		callRec(f, rec, cpl(1), sp)
		fail(f, e2, errB, sp, cpl(1), cpl(2))
		bodies = append(bodies, f.b)
	}

	spawn := func(f *fnb, s mir.LocalID, callee mir.Callee, sp mir.SpanID, args ...mir.Operand) {
		var as []mir.Arg
		for _, a := range args {
			as = append(as, mir.Arg{Mode: mir.ArgMove, Operand: a})
		}
		d := f.local(types.Void)
		after := f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermCall, Spawn: s, Callee: callee, Args: f.b.AddArgs(as...), Dest: place(d), Target: after, Span: sp})
		f.cur = after
	}
	join := func(f *fnb, s mir.LocalID, cancel bool, sp mir.SpanID) {
		blk := &f.b.Blocks[f.cur]
		blk.Stmts = append(blk.Stmts, mir.Statement{Kind: mir.StJoin, Local: s, Cancel: cancel, Span: sp})
	}
	ref := func(f *fnb, l mir.LocalID, sp mir.SpanID) mir.Operand {
		return tmp(f, e.tt.Ref(f.b.Locals[l].Type), mir.Rvalue{Kind: mir.RvRef, Place: place(l)}, sp)
	}
	open := func(f *fnb, fn types.ItemID, ty types.TypeID, sp mir.SpanID, args ...mir.Operand) mir.LocalID {
		s := f.b.AddLocal(mir.Local{Type: ty, Kind: mir.LocalScope, Loop: mir.NoLoop})
		var as []mir.Arg
		for _, a := range args {
			as = append(as, mir.Arg{Mode: mir.ArgMove, Operand: a})
		}
		after := f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Callee: directCallee(fn), Args: f.b.AddArgs(as...), Dest: place(s), Target: after, Span: sp})
		f.cur = after
		return s
	}

	// Sub(s: &Scope, v) and Sub2(s: &Scope[E1], n) spawn through the
	// reference; both live in pack 1, which has thunks of its own.
	sub := e.fn("Sub", []types.TypeID{rs, i64T}, types.Void, 0)
	{
		f := e.body(sub)
		sp := f.at(7, 1)
		spawn(f, 1, directCallee(w1), sp, cpl(2), tmp(f, i64T, bin(mir.Add, cpl(2), i64(1)), sp))
		f.ret(sp)
		bodies = append(bodies, f.b)
	}
	sub2 := e.fn("Sub2", []types.TypeID{e.tt.Ref(scopeOf(e1)), i64T}, types.Void, 0)
	{
		f := e.body(sub2)
		sp := f.at(8, 1)
		spawn(f, 1, directCallee(wfail), sp, cpl(2))
		f.ret(sp)
		bodies = append(bodies, f.b)
	}

	var want []string
	add := func(vs ...string) { want = append(want, vs...) }
	alloc := func(last string, size, align int) {
		add("902", last, strconv.Itoa(size), strconv.Itoa(align), "1", "903", last, "1")
	}
	ok := func() { add("0", "0", "0", "0", "0") }

	suite := e.fn("SpawnSuite", nil, types.Void, 0)
	e.items.Get(suite).Decl.(*types.FuncDecl).Sig.Extern = true
	f := e.body(suite)
	sp := f.at(9, 1)
	io := agg(f, ioT, sp, mir.Imm(types.U64, 0), mir.Imm(types.U64, 77))

	s := open(f, ioScope, scopeT, sp, io)
	add("901", "0", "0", "0", "0", "77", "1")
	spawn(f, s, directCallee(w1), sp, i64(11), i64(22))
	alloc("1", 16, 8)
	add("11", "22")
	ok()
	spawn(f, s, directCallee(wmix), sp, mir.Imm(types.U8, 200), agg(f, s24, sp, i64(1), i64(2), i64(3)),
		agg(f, h16, sp, i64(4), i64(5)), mir.Imm(types.F64, math.Float64bits(6)), mir.Imm(types.I32, uint64(0xFFFFFFF9)))
	alloc("1", 60, 16) // u8 @0, S24 @8, H16 @32, f64 @48, i32 @56
	add("200", "1", "2", "3", "4", "5", "6", "-7")
	ok()
	fnT := e.tt.Fn(types.FnType{Params: []types.FnParam{{Type: i64T}, {Type: i64T}}, Result: types.Void})
	fv := f.local(fnT)
	f.assign(place(fv), mir.Rvalue{Kind: mir.RvFnRef, Fn: mir.FnRef{Item: w1}, Type: fnT}, sp)
	spawn(f, s, mir.Callee{Kind: mir.CallValue, Value: cpl(fv)}, sp, i64(33), i64(44))
	alloc("1", 24, 8)
	add("33", "44")
	ok()
	spawn(f, s, directCallee(wsret), sp, i64(55))
	alloc("1", 8, 8)
	add("55")
	ok()
	callTo(f, sub, types.Void, sp, ref(f, s, sp), i64(66))
	alloc("1", 16, 8)
	add("66", "67")
	ok()
	join(f, s, false, sp)
	add("904", "1", "0")

	se := open(f, ioScopeOf, scopeOf(ew), sp, io)
	add("901", "0", "0", "0", "32", "77", "1")
	spawn(f, se, directCallee(wfail), sp, i64(0))
	alloc("1", 8, 8)
	add("0")
	ok()
	spawn(f, se, directCallee(wfail), sp, i64(9))
	alloc("1", 8, 8)
	add("9", "1", codeA, "0", "9", "0")
	spawn(f, se, directCallee(wfailS), sp, i64(4))
	alloc("1", 8, 8)
	add("4", "1", codeA, "0", "4", "0")
	spawn(f, se, directCallee(wfail2), sp, i64(3), i64(5))
	alloc("1", 16, 8)
	add("3", "1", codeB, "5", "0", "3")
	join(f, se, true, sp)
	add("904", "1", "1")

	// A Scope[E1] the runtime never entered: the thunk copies E1!void as is.
	s1 := f.local(scopeOf(e1))
	callTo(f, sub2, types.Void, sp, ref(f, s1, sp), i64(7))
	alloc("0", 8, 8)
	add("7", "1", codeA, "7", "0", "0")

	bytesV := tmp(f, stackT, mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggEnum, Item: e.tt.Get(stackT).Item, Variant: 2, Ops: f.b.AddOperands(i64(65536)), Type: stackT}, sp)
	open(f, ioScopeWith, scopeT, sp, io, agg(f, limitsT, sp, i64(0), bytesV))
	add("901", "-1", "2", "65536", "0", "77", "1")
	largeV := tmp(f, stackT, mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggEnum, Item: e.tt.Get(stackT).Item, Variant: 1, Type: stackT}, sp)
	sw := open(f, ioScopeWith, scopeT, sp, io, agg(f, limitsT, sp, i64(3), largeV))
	add("901", "3", "1", "*", "0", "77", "1")
	callTo(f, scCancel, types.Void, sp, ref(f, sw, sp))
	add("905", "1")
	callTo(f, scCancelAfter, types.Void, sp, ref(f, sw, sp), agg(f, durT, sp, i64(5000)))
	add("906", "1", "5000")
	exp := callTo(f, scExpired, types.Bool, sp, ref(f, sw, sp))
	callRec(f, rec, cast(f, mir.CastLossless, cpl(exp), sp), sp)
	add("907", "1", "1")
	rem := callTo(f, scRemaining, optDur, sp, ref(f, sw, sp))
	callRec(f, recOpt, cpl(rem), sp)
	add("908", "1", "1", "4321")
	join(f, sw, false, sp)
	add("904", "1", "0")
	f.ret(sp)
	bodies = append(bodies, f.b)

	u := unitOf(e, bodies, append([]types.ItemID{rec, recOpt}, runtimeIDs...)...)
	var p0, p1 []int
	for i := range u.Funcs {
		switch {
		case u.Funcs[i].Pack < 0:
		case u.Funcs[i].Item == sub || u.Funcs[i].Item == sub2:
			u.Funcs[i].Pack = 1
			p1 = append(p1, i)
		default:
			p0 = append(p0, i)
		}
	}
	u.Packs = [][]int{p0, p1}
	return spawnUnit{e: e, u: u, want: want}
}

// spawnHarnessIR is the std.task stubs and rec_opt in m's convention.
func spawnHarnessIR(m execMode) string {
	cc := m.cc()
	var b strings.Builder
	b.WriteString(recValIR(cc))
	b.WriteString(`
@last = internal global ptr null
@blk = internal global [256 x i8] zeroinitializer, align 16
@errbuf = internal global [64 x i8] zeroinitializer, align 16
@io0 = internal global [16 x i8] zeroinitializer, align 8

define internal void @pv(i64 %v) nounwind {
  call void @h_num(i64 %v)
  call void @h_write(ptr @s.rv, i64 1)
  ret void
}

define internal void @pl(ptr %s) nounwind {
  %l = load ptr, ptr @last
  %c = icmp eq ptr %s, %l
  %z = zext i1 %c to i64
  call void @pv(i64 %z)
  ret void
}

define internal void @pnn(ptr %p) nounwind {
  %c = icmp ne ptr %p, null
  %z = zext i1 %c to i64
  call void @pv(i64 %z)
  ret void
}

declare ` + cc + `void @"mk.main.SpawnSuite"()

define internal void @h_main() nounwind {
  call ` + cc + `void @"mk.main.SpawnSuite"()
  call void @h_write(ptr @s.nl, i64 1)
  ret void
}

define ` + cc + `ptr @"mk.std.task.SpawnAlloc"(ptr %s, i64 %size, i64 %align, ptr %site) nounwind {
  call void @pv(i64 902)
  call void @pl(ptr %s)
  call void @pv(i64 %size)
  call void @pv(i64 %align)
  call void @pnn(ptr %site)
  call ptr @memset(ptr @blk, i32 238, i64 256)
  ret ptr @blk
}

define ` + cc + `void @"mk.std.task.Spawn"(ptr %s, ptr %th, ptr %blk) nounwind {
  call void @pv(i64 903)
  call void @pl(ptr %s)
  %isb = icmp eq ptr %blk, @blk
  %zb = zext i1 %isb to i64
  call void @pv(i64 %zb)
  call ptr @memset(ptr @errbuf, i32 0, i64 64)
  %r = call ` + cc + `i8 %th(ptr @io0, ptr %blk, ptr @errbuf)
  %r1 = and i8 %r, 1
  %rz = zext i8 %r1 to i64
  call void @pv(i64 %rz)
  %w0 = load i32, ptr @errbuf
  %w0z = zext i32 %w0 to i64
  call void @pv(i64 %w0z)
  %p8 = getelementptr i8, ptr @errbuf, i64 8
  %w8 = load i64, ptr %p8
  call void @pv(i64 %w8)
  %p16 = getelementptr i8, ptr @errbuf, i64 16
  %w16 = load i64, ptr %p16
  call void @pv(i64 %w16)
  %p24 = getelementptr i8, ptr @errbuf, i64 24
  %w24 = load i64, ptr %p24
  call void @pv(i64 %w24)
  ret void
}

define ` + cc + `void @"mk.std.task.Join"(ptr %s, i8 %c) nounwind {
  call void @pv(i64 904)
  call void @pl(ptr %s)
  %c1 = and i8 %c, 1
  %cz = zext i8 %c1 to i64
  call void @pv(i64 %cz)
  ret void
}

define ` + cc + `void @"mk.std.task.Cancel"(ptr %s) nounwind {
  call void @pv(i64 905)
  call void @pl(ptr %s)
  ret void
}

define ` + cc + `void @"mk.std.task.CancelAfter"(ptr %s, i64 %d) nounwind {
  call void @pv(i64 906)
  call void @pl(ptr %s)
  call void @pv(i64 %d)
  ret void
}

define ` + cc + `i8 @"mk.std.task.Expired"(ptr %s) nounwind {
  call void @pv(i64 907)
  call void @pl(ptr %s)
  ret i8 1
}
`)
	// Io {u64, u64}, StackSize {u8 tag, i64 n} and ?Duration {u8, i64}
	// travel by pointer on Win64 and in two registers on System V.
	if !m.sysv {
		b.WriteString(`
define void @"mk.std.task.Enter"(ptr %s, ptr %io, i64 %limit, ptr %st, i64 %es, ptr %site) nounwind {
  %fp = getelementptr i8, ptr %io, i64 8
  %flags = load i64, ptr %fp
  %t8 = load i8, ptr %st
  %tag = zext i8 %t8 to i64
  %np = getelementptr i8, ptr %st, i64 8
  %n = load i64, ptr %np
  br label %print
print:
`)
	} else {
		b.WriteString(`
define ` + cc + `void @"mk.std.task.Enter"(ptr %s, i64 %io0, i64 %flags, i64 %limit, i64 %st0, i64 %n, i64 %es, ptr %site) nounwind {
  %tag = and i64 %st0, 255
  br label %print
print:
`)
	}
	b.WriteString(`  call void @pv(i64 901)
  call void @pv(i64 %limit)
  call void @pv(i64 %tag)
  call void @pv(i64 %n)
  call void @pv(i64 %es)
  call void @pv(i64 %flags)
  call void @pnn(ptr %site)
  store ptr %s, ptr @last
  ret void
}
`)
	if !m.sysv {
		b.WriteString(`
define ptr @"mk.std.task.Remaining"(ptr %r, ptr %s) nounwind {
  call void @pv(i64 908)
  call void @pl(ptr %s)
  store i8 1, ptr %r
  %vp = getelementptr i8, ptr %r, i64 8
  store i64 4321, ptr %vp
  ret ptr %r
}

define void @rec_opt(ptr %p) nounwind {
  %t8 = load i8, ptr %p
  %t = zext i8 %t8 to i64
  call void @pv(i64 %t)
  %vp = getelementptr i8, ptr %p, i64 8
  %v = load i64, ptr %vp
  call void @pv(i64 %v)
  ret void
}
`)
	} else {
		b.WriteString(`
define ` + cc + `{ i64, i64 } @"mk.std.task.Remaining"(ptr %s) nounwind {
  call void @pv(i64 908)
  call void @pl(ptr %s)
  ret { i64, i64 } { i64 1, i64 4321 }
}

define ` + cc + `void @rec_opt(i64 %a, i64 %v) nounwind {
  %t = and i64 %a, 255
  call void @pv(i64 %t)
  call void @pv(i64 %v)
  ret void
}
`)
	}
	return b.String()
}

// spawnVerdict compares the printed numbers with want; "*" matches any.
func spawnVerdict(t *testing.T, m execMode, out string, code int, want []string) {
	t.Helper()
	if code != 0 {
		t.Fatalf("%s: exit %d, output %q", m.name, code, out)
	}
	got := strings.Fields(out)
	for i := 0; i < max(len(got), len(want)); i++ {
		g, w := "<none>", "<none>"
		if i < len(got) {
			g = got[i]
		}
		if i < len(want) {
			w = want[i]
		}
		if w != g && (w != "*" || g == "<none>") {
			t.Fatalf("%s: number %d is %s, want %s\n got: %v\nwant: %v", m.name, i, g, w, got, want)
		}
	}
}

func runSpawnMode(t *testing.T, m execMode) {
	su := buildSpawnUnit("")
	objs := emitAllPacks(t, su.e, su.u, m)
	out, code := runPacks(t, m, objs, spawnHarnessIR(m))
	t.Logf("%s: %s", m.name, out)
	spawnVerdict(t, m, out, code, su.want)
}

func TestNativeSpawnWin64(t *testing.T) {
	t.Parallel()
	runSpawnMode(t, modeWin64)
}

// TestNativeSpawnSysV runs the x86_64-linux code on a Windows host: emitted
// for System V, written as COFF, called through x86_64_sysvcc.
func TestNativeSpawnSysV(t *testing.T) {
	t.Parallel()
	runSpawnMode(t, modeSysV)
}

// TestNativeSpawnLinux links the ELF objects with ld.lld and runs the
// executable on Linux, or under WSL with MK_LINUX=1.
func TestNativeSpawnLinux(t *testing.T) {
	t.Parallel()
	runSpawnMode(t, modeLinux)
}

// TestNativeSpawnThunkSymbols: each pack has its own thunk of W1, a
// file-local symbol: COFF static class, ELF STB_LOCAL STT_FUNC, listed
// before the first global as ELF requires.
func TestNativeSpawnThunkSymbols(t *testing.T) {
	t.Parallel()
	su := buildSpawnUnit("")
	const thunk = "mk.main.W1.go"
	for p := range su.u.Packs {
		res, err := EmitPack(su.u, p, su.e, Config{Target: types.X86_64Windows, Profile: types.Dev})
		if err != nil || res.FallbackReason != "" {
			t.Fatalf("pack %d: %v %q", p, err, res.FallbackReason)
		}
		f, err := pe.NewFile(bytes.NewReader(res.Object))
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, s := range f.Symbols {
			if s.Name == thunk && s.SectionNumber > 0 {
				found = true
				if s.StorageClass != 3 {
					t.Errorf("COFF pack %d: %s has storage class %d, want 3 (static)", p, thunk, s.StorageClass)
				}
			}
		}
		if !found {
			t.Errorf("COFF pack %d: no definition of %s", p, thunk)
		}

		res, err = EmitPack(su.u, p, su.e, Config{Target: types.X86_64Linux, Profile: types.Dev})
		if err != nil || res.FallbackReason != "" {
			t.Fatalf("ELF pack %d: %v %q", p, err, res.FallbackReason)
		}
		ef, err := elf.NewFile(bytes.NewReader(res.Object))
		if err != nil {
			t.Fatal(err)
		}
		syms, err := ef.Symbols()
		if err != nil {
			t.Fatal(err)
		}
		found, global := false, false
		for _, s := range syms {
			bind := elf.ST_BIND(s.Info)
			if bind == elf.STB_LOCAL && global {
				t.Errorf("ELF pack %d: local %q after a global symbol", p, s.Name)
			}
			global = global || bind != elf.STB_LOCAL
			if s.Name == thunk {
				found = true
				if bind != elf.STB_LOCAL || elf.ST_TYPE(s.Info) != elf.STT_FUNC || s.Section == elf.SHN_UNDEF {
					t.Errorf("ELF pack %d: %s is bind %v type %v section %v, want a defined local function", p, thunk, bind, elf.ST_TYPE(s.Info), s.Section)
				}
			}
		}
		if !found {
			t.Errorf("ELF pack %d: no %s", p, thunk)
		}
		if st := ef.Section(".symtab"); st != nil {
			n := 1
			for _, s := range syms {
				if elf.ST_BIND(s.Info) != elf.STB_LOCAL {
					break
				}
				n++
			}
			if int(st.Info) != n {
				t.Errorf("ELF pack %d: .symtab first global %d, want %d", p, st.Info, n)
			}
		}
	}
}

// TestNativeSpawnFallbacks: a pack falls back, naming the entry, when a
// std.task entry it needs is missing, and on a spawn this backend does not
// lower.
func TestNativeSpawnFallbacks(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"Enter", "SpawnAlloc", "Spawn", "Join", "Cancel", "CancelAfter", "Expired", "Remaining"} {
		su := buildSpawnUnit(name)
		for _, tg := range []types.Target{types.X86_64Windows, types.X86_64Linux} {
			res, err := EmitPack(su.u, 0, su.e, Config{Target: tg, Profile: types.Dev})
			if err != nil {
				t.Fatalf("%s %s: %v", name, tg.Name, err)
			}
			if want := "missing runtime entry std.task." + name; res.FallbackReason != want {
				t.Errorf("without %s on %s: FallbackReason %q, want %q", name, tg.Name, res.FallbackReason, want)
			}
		}
	}

	for _, c := range []struct {
		name, want string
		callee     func(e *testEnv) types.ItemID
	}{
		{"intrinsic", "task spawn of an intrinsic", func(e *testEnv) types.ItemID {
			return e.fnIn("std.raw", "", "Clz64", []types.TypeID{types.U64}, types.U64, true)
		}},
		{"variadic", "task spawn of a variadic function", func(e *testEnv) types.ItemID {
			id := e.fn("printf", []types.TypeID{types.U64}, types.I32, 0)
			sig := &e.items.Get(id).Decl.(*types.FuncDecl).Sig
			sig.Extern, sig.Variadic = true, true
			return id
		}},
	} {
		su := buildSpawnUnit("")
		e := su.e
		cal := c.callee(e)
		fid := e.fn("Bad", []types.TypeID{types.U64}, types.Void, 0)
		f := e.body(fid)
		s := f.b.AddLocal(mir.Local{Type: e.tt.Named(func() types.ItemID {
			id, _ := e.items.ByKey(types.ItemKey("std.core", "Scope"))
			return id
		}(), nil), Kind: mir.LocalScope, Loop: mir.NoLoop})
		after := f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermCall, Spawn: s, Callee: directCallee(cal),
			Args: f.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: cpl(1)}), Dest: place(0), Target: after, Span: f.at(1, 1)})
		f.cur = after
		f.ret(f.at(1, 1))
		u := su.u
		u.Funcs = append(u.Funcs, Func{Symbol: "mk.main.Bad", Key: "main.Bad", Item: fid, Body: f.b})
		u.Packs[0] = append([]int{len(u.Funcs) - 1}, u.Packs[0]...)
		res, err := EmitPack(u, 0, e, Config{Target: types.X86_64Windows, Profile: types.Dev})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if res.FallbackReason != c.want {
			t.Errorf("%s: FallbackReason %q, want %q", c.name, res.FallbackReason, c.want)
		}
	}
}
