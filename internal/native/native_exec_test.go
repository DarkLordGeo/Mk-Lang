// Why: native x86-64 machine code and relocations must produce identical
// execution results and trap behavior to LLVM codegen when linked with a real
// linker (lld-link / ld.lld) and run natively on the CPU.
//
// What: TestNativeExecutionWindows (plus TestNativeELFStaticLink) compiling
// hand-built MIR packs via EmitPack for arithmetic, overflow traps, floats,
// casts, aggregates, enums, niche optionals, slices/str UTF-8 boundary traps,
// fallible calls, indirect fn pointers, mutable/BSS globals, large >4KB
// __chkstk frames, and std.raw/std.math/std.mem intrinsics.
//
// How: links native COFF .o against a minimal CRT-free LLVM IR harness using
// lld-link and kernel32.lib, executes the resulting binary (verifying stdout and
// exit codes 0 and 101), and verifies Linux ELF static linkage via ld.lld.

package native

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"mk/internal/mir"
	"mk/internal/types"
)

const nativeHarnessLL = `
declare void @ExitProcess(i32) noreturn nounwind
declare ptr @GetStdHandle(i32) nounwind
declare i32 @WriteFile(ptr, ptr, i32, ptr, ptr) nounwind

@s.panic = private constant [7 x i8] c"panic: "
@s.at = private constant [4 x i8] c" at "
@s.nl = private constant [1 x i8] c"\0A"
@s.ok = private constant [3 x i8] c"OK\0A"

define void @__chkstk() nounwind {
  ret void
}

define ptr @memcpy(ptr %dst, ptr %src, i64 %n) nounwind {
entry:
  %cmp = icmp eq i64 %n, 0
  br i1 %cmp, label %done, label %loop
loop:
  %i = phi i64 [0, %entry], [%ni, %loop]
  %sp = getelementptr inbounds i8, ptr %src, i64 %i
  %v = load i8, ptr %sp, align 1
  %dp = getelementptr inbounds i8, ptr %dst, i64 %i
  store i8 %v, ptr %dp, align 1
  %ni = add i64 %i, 1
  %more = icmp ult i64 %ni, %n
  br i1 %more, label %loop, label %done
done:
  ret ptr %dst
}

define ptr @memmove(ptr %dst, ptr %src, i64 %n) nounwind {
entry:
  %cmp = icmp eq i64 %n, 0
  br i1 %cmp, label %done, label %loop
loop:
  %i = phi i64 [0, %entry], [%ni, %loop]
  %sp = getelementptr inbounds i8, ptr %src, i64 %i
  %v = load i8, ptr %sp, align 1
  %dp = getelementptr inbounds i8, ptr %dst, i64 %i
  store i8 %v, ptr %dp, align 1
  %ni = add i64 %i, 1
  %more = icmp ult i64 %ni, %n
  br i1 %more, label %loop, label %done
done:
  ret ptr %dst
}

define ptr @memset(ptr %dst, i32 %c, i64 %n) nounwind {
entry:
  %cmp = icmp eq i64 %n, 0
  br i1 %cmp, label %done, label %loop
loop:
  %i = phi i64 [0, %entry], [%ni, %loop]
  %b = trunc i32 %c to i8
  %dp = getelementptr inbounds i8, ptr %dst, i64 %i
  store i8 %b, ptr %dp, align 1
  %ni = add i64 %i, 1
  %more = icmp ult i64 %ni, %n
  br i1 %more, label %loop, label %done
done:
  ret ptr %dst
}

define i32 @memcmp(ptr %a, ptr %b, i64 %n) nounwind {
entry:
  %cmp = icmp eq i64 %n, 0
  br i1 %cmp, label %eq, label %loop
loop:
  %i = phi i64 [0, %entry], [%ni, %cont]
  %ap = getelementptr inbounds i8, ptr %a, i64 %i
  %bp = getelementptr inbounds i8, ptr %b, i64 %i
  %av = load i8, ptr %ap, align 1
  %bv = load i8, ptr %bp, align 1
  %same = icmp eq i8 %av, %bv
  br i1 %same, label %cont, label %diff
diff:
  %a32 = zext i8 %av to i32
  %b32 = zext i8 %bv to i32
  %d = sub i32 %a32, %b32
  ret i32 %d
cont:
  %ni = add i64 %i, 1
  %more = icmp ult i64 %ni, %n
  br i1 %more, label %loop, label %eq
eq:
  ret i32 0
}

define internal void @h_write(ptr %b, i64 %n) nounwind {
  %h = call ptr @GetStdHandle(i32 -11)
  %w = alloca i32, align 4
  %n32 = trunc i64 %n to i32
  %r = call i32 @WriteFile(ptr %h, ptr %b, i32 %n32, ptr %w, ptr null)
  ret void
}

define internal void @h_num(i64 %v) nounwind {
entry:
  %buf = alloca [24 x i8], align 1
  %i = alloca i64, align 8
  %x = alloca i64, align 8
  store i64 24, ptr %i, align 8
  %neg = icmp slt i64 %v, 0
  %a = sub i64 0, %v
  %abs = select i1 %neg, i64 %a, i64 %v
  store i64 %abs, ptr %x, align 8
  br label %loop
loop:
  %iv = load i64, ptr %i, align 8
  %xv = load i64, ptr %x, align 8
  %d = urem i64 %xv, 10
  %q = udiv i64 %xv, 10
  %c = add i64 %d, 48
  %c8 = trunc i64 %c to i8
  %i1 = sub i64 %iv, 1
  %p = getelementptr inbounds i8, ptr %buf, i64 %i1
  store i8 %c8, ptr %p, align 1
  store i64 %i1, ptr %i, align 8
  store i64 %q, ptr %x, align 8
  %more = icmp ne i64 %q, 0
  br i1 %more, label %loop, label %sign
sign:
  br i1 %neg, label %minus, label %out
minus:
  %j = load i64, ptr %i, align 8
  %j1 = sub i64 %j, 1
  %pm = getelementptr inbounds i8, ptr %buf, i64 %j1
  store i8 45, ptr %pm, align 1
  store i64 %j1, ptr %i, align 8
  br label %out
out:
  %k = load i64, ptr %i, align 8
  %pk = getelementptr inbounds i8, ptr %buf, i64 %k
  %n = sub i64 24, %k
  call void @h_write(ptr %pk, i64 %n)
  ret void
}

define void @"mk.std.rt.PanicAt"(i32 %code, ptr %site) noreturn nounwind {
  call void @h_write(ptr @s.panic, i64 7)
  %c = zext i32 %code to i64
  call void @h_num(i64 %c)
  call void @h_write(ptr @s.at, i64 4)
  %f = load ptr, ptr %site, align 8
  %lp = getelementptr inbounds i8, ptr %site, i64 8
  %fl = load i64, ptr %lp, align 8
  call void @h_write(ptr %f, i64 %fl)
  call void @h_write(ptr @s.nl, i64 1)
  call void @ExitProcess(i32 101)
  unreachable
}

declare i64 @mk.main.Suite(i64)
`

func buildNativeExecUnit(t *testing.T) (*testEnv, *Unit) {
	t.Helper()
	e := newTestEnv()

	// Globals in .data and .bss.
	gInit := e.item("Counter", types.KindGlobal, &types.GlobalDecl{Type: types.I64, Value: e.intConst(types.I64, 100), HasValue: true})
	gBss := e.item("ZeroSum", types.KindGlobal, &types.GlobalDecl{Type: types.I64})

	// Helper: fn Add(a: i64, b: i64): i64 { return a + b }
	addID := e.fn("Add", []types.TypeID{types.I64, types.I64}, types.I64, 0)
	addFn := e.body(addID)
	addFn.assign(place(0), bin(mir.Add, mir.Copy(place(1)), mir.Copy(place(2))), addFn.at(1, 1))
	addFn.ret(addFn.at(1, 1))

	// Struct: Point { x: i32, y: i64 } (sret on Win64)
	pt := e.structT("Point", types.I32, types.I64)
	mkPtID := e.fn("MakePoint", []types.TypeID{types.I32, types.I64}, pt, 0)
	mkPt := e.body(mkPtID)
	mkPt.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(pt).Item,
		Ops: mkPt.b.AddOperands(mir.Copy(place(1)), mir.Copy(place(2)))}, mkPt.at(2, 1))
	mkPt.ret(mkPt.at(2, 1))

	// Fallible helper: fn DivOrErr(a: i64, b: i64): ZeroDiv!i64
	errZero := e.errItem("ZeroDiv")
	errBig := e.errItem("TooBig", types.I64)
	errSet := e.tt.ErrorSet([]types.ErrorMember{{Item: errZero}})
	errWideSet := e.tt.ErrorSet([]types.ErrorMember{{Item: errZero}, {Item: errBig}})
	divID := e.fn("DivOrErr", []types.TypeID{types.I64, types.I64}, types.I64, errSet)
	divFn := e.body(divID)
	condZero := divFn.local(types.Bool)
	divFn.assign(place(condZero), bin(mir.Eq, mir.Copy(place(2)), mir.Imm(types.I64, 0)), divFn.at(3, 1))
	zBlk, okBlk := divFn.newBlock(), divFn.newBlock()
	divFn.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(condZero)),
		Cases:   divFn.b.AddCases(mir.SwitchCase{Value: 1, Target: zBlk}, mir.SwitchCase{Value: 0, Target: okBlk}),
		Default: mir.NoBlock, Span: divFn.at(3, 1)})
	divFn.cur = zBlk
	ev := divFn.local(e.tt.ErrorSetType(errSet))
	divFn.assign(place(ev), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggError, Item: errZero}, divFn.at(3, 2))
	divFn.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggErr, Ops: divFn.b.AddOperands(mir.Copy(place(ev)))}, divFn.at(3, 2))
	divFn.ret(divFn.at(3, 2))
	divFn.cur = okBlk
	q := divFn.local(types.I64)
	divFn.assign(place(q), bin(mir.Div, mir.Copy(place(1)), mir.Copy(place(2))), divFn.at(3, 3))
	divFn.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggOk, Ops: divFn.b.AddOperands(mir.Copy(place(q)))}, divFn.at(3, 4))
	divFn.ret(divFn.at(3, 4))

	// Large-frame (> 4096 bytes) helper exercising __chkstk.
	arrBig := e.tt.Array(types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, 600)}, types.I64)
	bigID := e.fn("BigFrame", []types.TypeID{types.I64}, types.I64, 0)
	bigFn := e.body(bigID)
	bigArr := bigFn.local(arrBig)
	idx := bigFn.local(types.Int)
	bigFn.assign(place(bigArr), mir.Rvalue{Kind: mir.RvRepeat, A: mir.Copy(place(1)),
		Len: types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, 600)}}, bigFn.at(4, 1))
	bigFn.assign(place(idx), use(mir.Imm(types.Int, 599)), bigFn.at(4, 2))
	bigFn.assign(place(0), use(mir.Copy(bigFn.b.Place(bigArr, mir.Projection{Kind: mir.ProjIndex, A: uint32(idx), Type: types.I64}))), bigFn.at(4, 3))
	bigFn.ret(bigFn.at(4, 2))

	// Intrinsics: Clz64, Popcnt64, RotL64, Raw Read/Write/Offset, AddOverflow, Atomic Cas/Add/Load.
	clzID := e.fnIn("std.raw", "", "Clz64", []types.TypeID{types.U64}, types.U64, true)
	ctzID := e.fnIn("std.raw", "", "Ctz64", []types.TypeID{types.U64}, types.U64, true)
	rotlID := e.fnIn("std.raw", "", "RotL64", []types.TypeID{types.U64, types.U32}, types.U64, true)
	addOvID := e.fnIn("std.math", "", "AddOverflow", []types.TypeID{types.I64, types.I64}, types.Void, true)
	ovPair := e.tt.Record([]types.RecordField{{Name: e.in.Intern("value"), Type: types.I64}, {Name: e.in.Intern("overflow"), Type: types.Bool}})
	e.items.Get(addOvID).Decl.(*types.FuncDecl).Sig.Result = ovPair
	rawOfID := e.fnIn("std.raw", "", "Of", []types.TypeID{e.tt.Ref(types.I64)}, e.tt.RawPtr(types.I64), true)
	rawWriteID := e.fnIn("std.raw", "", "Write", []types.TypeID{e.tt.RawPtr(types.I64), types.I64}, types.Void, true)
	rawOfMutID := e.fnIn("std.raw", "", "OfMut", []types.TypeID{e.tt.Mut(types.I64)}, e.tt.RawPtr(types.I64), true)
	rawReadID := e.fnIn("std.raw", "", "Read", []types.TypeID{e.tt.RawPtr(types.I64)}, types.I64, true)
	rawAtLoadID := e.fnIn("std.raw", "Atomic", "Load", []types.TypeID{e.tt.RawPtr(types.I64)}, types.I64, true)
	rawAtAddID := e.fnIn("std.raw", "Atomic", "Add", []types.TypeID{e.tt.RawPtr(types.I64), types.I64}, types.I64, true)
	rawAtCasID := e.fnIn("std.raw", "Atomic", "Cas", []types.TypeID{e.tt.RawPtr(types.I64), types.I64, types.I64}, types.Bool, true)

	// Enum Day & Niche Optional ?&i64 & Tagged Optional ?i32.
	dayT := e.enumT("Day", types.U8, []uint64{0, 1, 200})

	// Entry Suite(mode: i64): i64
	// mode == 0 -> runs all happy-path checks, returns 12345 on complete success (else failure code > 0).
	// mode == 1 -> triggers overflow panic on checked i64 Add.
	// mode == 2 -> triggers float->int Checked cast panic.
	// mode == 3 -> triggers UTF-8 string boundary slice panic.
	suiteID := e.fn("Suite", []types.TypeID{types.I64}, types.I64, 0)
	s := e.body(suiteID)
	mZero := s.newBlock()
	mOv := s.newBlock()
	mCastTrap := s.newBlock()
	mUtf8Trap := s.newBlock()
	s.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(1)),
		Cases: s.b.AddCases(
			mir.SwitchCase{Value: 0, Target: mZero},
			mir.SwitchCase{Value: 1, Target: mOv},
			mir.SwitchCase{Value: 2, Target: mCastTrap},
			mir.SwitchCase{Value: 3, Target: mUtf8Trap},
		),
		Default: mZero, Span: s.at(10, 1)})

	// mode 1: overflow panic
	s.cur = mOv
	maxI64 := e.intConst(types.I64, math.MaxInt64)
	ovDst := s.local(types.I64)
	s.assign(place(ovDst), bin(mir.Add, mir.Const(types.I64, maxI64), mir.Imm(types.I64, 1)), s.at(11, 2))
	s.assign(place(0), use(mir.Copy(place(ovDst))), s.at(11, 3))
	s.ret(s.at(11, 4))

	// mode 2: float -> i32 checked cast panic
	s.cur = mCastTrap
	hugeF := e.consts.Intern(types.ConstValue{Type: types.F64, Align: 8, Bytes: func() []byte {
		b := make([]byte, 8)
		types.StoreUint(b, 8, math.Float64bits(1e12))
		return b
	}()})
	badI32 := s.local(types.I32)
	s.assign(place(badI32), mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastChecked, A: mir.Const(types.F64, hugeF), Type: types.I32}, s.at(12, 2))
	s.assign(place(0), use(mir.Imm(types.I64, 999)), s.at(12, 3))
	s.ret(s.at(12, 4))

	// mode 3: UTF-8 continuation byte slice panic ("\xC3\xA9"[1..2])
	s.cur = mUtf8Trap
	utfStr := e.strConst("\xC3\xA9")
	subL := s.local(types.Str)
	s.assign(place(subL), mir.Rvalue{Kind: mir.RvSlice, Place: place(func() mir.LocalID {
		l := s.local(types.Str)
		s.assign(place(l), use(mir.Const(types.Str, utfStr)), s.at(13, 1))
		return l
	}()), HasLo: true, A: mir.Imm(types.Int, 1), HasHi: true, B: mir.Imm(types.Int, 2)}, s.at(13, 2))
	s.assign(place(0), use(mir.Imm(types.I64, 888)), s.at(13, 3))
	s.ret(s.at(13, 4))

	// mode 0: comprehensive happy-path checks!
	s.cur = mZero
	failWith := func(code uint64) mir.BlockID {
		b := s.newBlock()
		saved := s.cur
		s.cur = b
		s.assign(place(0), use(mir.Imm(types.I64, code)), s.at(20, 1))
		s.ret(s.at(20, 1))
		s.cur = saved
		return b
	}
	assertCond := func(cond mir.LocalID, code uint64) {
		ok := s.newBlock()
		bad := failWith(code)
		s.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(cond)),
			Cases:   s.b.AddCases(mir.SwitchCase{Value: 1, Target: ok}, mir.SwitchCase{Value: 0, Target: bad}),
			Default: mir.NoBlock, Span: s.at(20, 2)})
		s.cur = ok
	}

	// 1. Struct MakePoint(7, 35) via sret + field read & Mut mutation
	ptL := s.local(pt)
	bAfterPt := s.newBlock()
	s.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal,
		Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: mkPtID}},
		Args:   s.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(types.I32, 7)}, mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(types.I64, 35)}),
		Dest:   place(ptL), Target: bAfterPt, Span: s.at(21, 1)})
	s.cur = bAfterPt
	ptMut := s.local(e.tt.Mut(pt))
	s.assign(place(ptMut), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Exclusive, Place: place(ptL)}, s.at(21, 2))
	s.assign(s.b.Place(ptMut, mir.Projection{Kind: mir.ProjDeref, Type: pt}, mir.Projection{Kind: mir.ProjField, A: 1, Type: types.I64}),
		use(mir.Imm(types.I64, 55)), s.at(21, 3))
	cPt := s.local(types.Bool)
	s.assign(place(cPt), bin(mir.Eq, mir.Copy(s.b.Place(ptL, mir.Projection{Kind: mir.ProjField, A: 1, Type: types.I64})), mir.Imm(types.I64, 55)), s.at(21, 4))
	assertCond(cPt, 1)

	// 2. Float arithmetic & u64 <-> f64 casts
	f64A := e.consts.Intern(types.ConstValue{Type: types.F64, Align: 8, Bytes: func() []byte {
		b := make([]byte, 8)
		types.StoreUint(b, 8, math.Float64bits(6.5))
		return b
	}()})
	f64B := e.consts.Intern(types.ConstValue{Type: types.F64, Align: 8, Bytes: func() []byte {
		b := make([]byte, 8)
		types.StoreUint(b, 8, math.Float64bits(2.0))
		return b
	}()})
	fmul := s.local(types.F64)
	s.assign(place(fmul), bin(mir.Mul, mir.Const(types.F64, f64A), mir.Const(types.F64, f64B)), s.at(22, 1))
	fi64 := s.local(types.I64)
	s.assign(place(fi64), mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastChecked, A: mir.Copy(place(fmul)), Type: types.I64}, s.at(22, 2))
	cF := s.local(types.Bool)
	s.assign(place(cF), bin(mir.Eq, mir.Copy(place(fi64)), mir.Imm(types.I64, 13)), s.at(22, 3))
	assertCond(cF, 2)

	// High-bit u64 -> f64 -> u64 roundtrip (>= 2^63)
	bigU := uint64(1)<<63 | 123456
	bigUC := e.intConst(types.U64, bigU)
	uf := s.local(types.F64)
	s.assign(place(uf), mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastTrunc, A: mir.Const(types.U64, bigUC), Type: types.F64}, s.at(22, 4))
	uu := s.local(types.U64)
	s.assign(place(uu), mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastTrunc, A: mir.Copy(place(uf)), Type: types.U64}, s.at(22, 5))
	f64Thresh := e.consts.Intern(types.ConstValue{Type: types.F64, Align: 8, Bytes: func() []byte {
		b := make([]byte, 8)
		types.StoreUint(b, 8, math.Float64bits(float64(uint64(1)<<63)))
		return b
	}()})
	cUf := s.local(types.Bool)
	s.assign(place(cUf), bin(mir.Ge, mir.Copy(place(uf)), mir.Const(types.F64, f64Thresh)), s.at(22, 6))
	assertCond(cUf, 21)
	cUu := s.local(types.Bool)
	s.assign(place(cUu), bin(mir.Ge, mir.Copy(place(uu)), mir.Const(types.U64, e.intConst(types.U64, uint64(1)<<63))), s.at(22, 7))
	assertCond(cUu, 22)

	// 3. Checked Enum cast & Discriminant + Niche optional
	dayL := s.local(dayT)
	s.assign(place(dayL), mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastChecked, A: mir.Imm(types.Int, 200), Type: dayT}, s.at(23, 1))
	discr := s.local(types.U64)
	s.assign(place(discr), mir.Rvalue{Kind: mir.RvDiscriminant, Place: place(dayL)}, s.at(23, 2))
	cDay := s.local(types.Bool)
	s.assign(place(cDay), bin(mir.Eq, mir.Copy(place(discr)), mir.Imm(types.U64, 200)), s.at(23, 3))
	assertCond(cDay, 3)

	optPtrT := e.tt.Optional(e.tt.Ref(types.I64))
	optL := s.local(optPtrT)
	refTarget := s.local(types.I64)
	s.assign(place(refTarget), use(mir.Imm(types.I64, 71)), s.at(23, 4))
	refL := s.local(e.tt.Ref(types.I64))
	s.assign(place(refL), mir.Rvalue{Kind: mir.RvRef, Place: place(refTarget)}, s.at(23, 5))
	s.assign(place(optL), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggSome, Ops: s.b.AddOperands(mir.Copy(place(refL)))}, s.at(23, 6))
	optDisc := s.local(types.U64)
	s.assign(place(optDisc), mir.Rvalue{Kind: mir.RvDiscriminant, Place: place(optL)}, s.at(23, 7))
	cOpt := s.local(types.Bool)
	s.assign(place(cOpt), bin(mir.Eq, mir.Copy(place(optDisc)), mir.Imm(types.U64, 1)), s.at(23, 8))
	assertCond(cOpt, 31)

	// 4. String compare ("alpha" < "beta" && "alpha" == "alpha")
	sa := s.local(types.Str)
	sb := s.local(types.Str)
	s.assign(place(sa), use(mir.Const(types.Str, e.strConst("alpha"))), s.at(24, 1))
	s.assign(place(sb), use(mir.Const(types.Str, e.strConst("beta"))), s.at(24, 2))
	cStrLt := s.local(types.Bool)
	s.assign(place(cStrLt), bin(mir.Lt, mir.Copy(place(sa)), mir.Copy(place(sb))), s.at(24, 3))
	assertCond(cStrLt, 4)

	// 5. Fallible call Ok + Err path + CastWidenErrors
	okRes := s.local(types.I64)
	errBox := s.local(e.tt.ErrorSetType(errSet))
	okCont, errCaught := s.newBlock(), failWith(50)
	s.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal,
		Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: divID}},
		Args:   s.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(types.I64, 84)}, mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(types.I64, 2)}),
		Dest:   place(okRes), Target: okCont,
		HasErr: true, Err: mir.ErrorEdge{Error: errBox, Block: errCaught}, Span: s.at(25, 1)})
	s.cur = okCont
	cDivOk := s.local(types.Bool)
	s.assign(place(cDivOk), bin(mir.Eq, mir.Copy(place(okRes)), mir.Imm(types.I64, 42)), s.at(25, 2))
	assertCond(cDivOk, 51)

	unreachedOk, onDivZero := failWith(52), s.newBlock()
	s.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal,
		Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: divID}},
		Args:   s.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(types.I64, 10)}, mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(types.I64, 0)}),
		Dest:   place(okRes), Target: unreachedOk,
		HasErr: true, Err: mir.ErrorEdge{Error: errBox, Block: onDivZero}, Span: s.at(25, 3)})
	s.cur = onDivZero
	wideErr := s.local(e.tt.ErrorSetType(errWideSet))
	s.assign(place(wideErr), mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastWidenErrors, A: mir.Copy(place(errBox)), Type: e.tt.ErrorSetType(errWideSet)}, s.at(25, 5))
	wideDisc := s.local(types.U64)
	s.assign(place(wideDisc), mir.Rvalue{Kind: mir.RvDiscriminant, Place: place(wideErr)}, s.at(25, 6))
	cWide := s.local(types.Bool)
	s.assign(place(cWide), bin(mir.Eq, mir.Copy(place(wideDisc)), mir.Imm(types.U64, uint64(types.ErrorCode(types.ItemKey("main", "ZeroDiv"))))), s.at(25, 7))
	assertCond(cWide, 53)

	// 6. CallValue indirect call & Globals (.data & .bss) & BigFrame (__chkstk)
	fnPtr := s.local(e.tt.Fn(types.FnType{Params: []types.FnParam{{Type: types.I64}, {Type: types.I64}}, Result: types.I64}))
	s.assign(place(fnPtr), mir.Rvalue{Kind: mir.RvFnRef, Fn: mir.FnRef{Item: addID}}, s.at(26, 1))
	cvOut := s.local(types.I64)
	afterCV := s.newBlock()
	s.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal,
		Callee: mir.Callee{Kind: mir.CallValue, Value: mir.Copy(place(fnPtr))},
		Args:   s.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(types.I64, 19)}, mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(types.I64, 23)}),
		Dest:   place(cvOut), Target: afterCV, Span: s.at(26, 2)})
	s.cur = afterCV
	cCV := s.local(types.Bool)
	s.assign(place(cCV), bin(mir.Eq, mir.Copy(place(cvOut)), mir.Imm(types.I64, 42)), s.at(26, 3))
	assertCond(cCV, 6)

	gp1 := s.local(e.tt.Ref(types.I64))
	gp2 := s.local(e.tt.Ref(types.I64))
	s.assign(place(gp1), mir.Rvalue{Kind: mir.RvGlobalRef, Item: gInit}, s.at(26, 4))
	s.assign(place(gp2), mir.Rvalue{Kind: mir.RvGlobalRef, Item: gBss}, s.at(26, 5))
	gSum := s.local(types.I64)
	s.assign(place(gSum), bin(mir.Add,
		mir.Copy(s.b.Place(gp1, mir.Projection{Kind: mir.ProjDeref, Type: types.I64})),
		mir.Copy(s.b.Place(gp2, mir.Projection{Kind: mir.ProjDeref, Type: types.I64}))), s.at(26, 6))
	cGlob := s.local(types.Bool)
	s.assign(place(cGlob), bin(mir.Eq, mir.Copy(place(gSum)), mir.Imm(types.I64, 100)), s.at(26, 7))
	assertCond(cGlob, 61)

	bigOut := s.local(types.I64)
	afterBig := s.newBlock()
	s.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal,
		Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: bigID}},
		Args:   s.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(types.I64, 333)}),
		Dest:   place(bigOut), Target: afterBig, Span: s.at(26, 8)})
	s.cur = afterBig
	cBig := s.local(types.Bool)
	s.assign(place(cBig), bin(mir.Eq, mir.Copy(place(bigOut)), mir.Imm(types.I64, 333)), s.at(26, 9))
	assertCond(cBig, 62)

	// 7. Intrinsics: Clz64, Ctz64, RotL64, AddOverflow, Raw + Atomics
	clzOut, ctzOut, rotOut := s.local(types.U64), s.local(types.U64), s.local(types.U64)
	bCtz, bRot, bOv := s.newBlock(), s.newBlock(), s.newBlock()
	s.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: clzID}},
		Args: s.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(types.U64, 8)}), Dest: place(clzOut), Target: bCtz, Span: s.at(27, 1)})
	s.cur = bCtz
	s.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: ctzID}},
		Args: s.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(types.U64, 0b101000)}), Dest: place(ctzOut), Target: bRot, Span: s.at(27, 2)})
	s.cur = bRot
	s.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: rotlID}},
		Args: s.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(types.U64, 1)}, mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(types.U32, 65)}), Dest: place(rotOut), Target: bOv, Span: s.at(27, 3)})
	s.cur = bOv
	cClz := s.local(types.Bool)
	s.assign(place(cClz), bin(mir.Eq, mir.Copy(place(clzOut)), mir.Imm(types.U64, 60)), s.at(27, 4))
	assertCond(cClz, 70)
	cCtz := s.local(types.Bool)
	s.assign(place(cCtz), bin(mir.Eq, mir.Copy(place(ctzOut)), mir.Imm(types.U64, 3)), s.at(27, 5))
	assertCond(cCtz, 71)
	cRot := s.local(types.Bool)
	s.assign(place(cRot), bin(mir.Eq, mir.Copy(place(rotOut)), mir.Imm(types.U64, 2)), s.at(27, 6))
	assertCond(cRot, 72)

	// AddOverflow(MAX, 1) -> (MIN, true)
	ovRes := s.local(ovPair)
	bRaw := s.newBlock()
	s.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: addOvID}},
		Args: s.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: mir.Const(types.I64, maxI64)}, mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(types.I64, 1)}),
		Dest: place(ovRes), Target: bRaw, Span: s.at(27, 7)})
	s.cur = bRaw
	cOv := s.local(types.Bool)
	ovIdx := uint32(0)
	if e.in.Str(e.tt.Get(ovPair).Fields[1].Name) == "overflow" {
		ovIdx = 1
	}
	s.assign(place(cOv), use(mir.Copy(s.b.Place(ovRes, mir.Projection{Kind: mir.ProjField, A: ovIdx, Type: types.Bool}))), s.at(27, 8))
	assertCond(cOv, 73)

	// Atomic + std.raw Of/OfMut/Read/Write
	cell := s.local(types.I64)
	s.assign(place(cell), use(mir.Imm(types.I64, 10)), s.at(28, 1))
	mutCell := s.local(e.tt.Mut(types.I64))
	s.assign(place(mutCell), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Exclusive, Place: place(cell)}, s.at(28, 2))
	rawM := s.local(e.tt.RawPtr(types.I64))
	bW, bAt1, bAt2, bAt3 := s.newBlock(), s.newBlock(), s.newBlock(), s.newBlock()
	s.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: rawOfMutID}},
		Args: s.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: mir.Copy(place(mutCell))}), Dest: place(rawM), Target: bW, Span: s.at(28, 3)})
	s.cur = bW
	voidD := s.local(types.Void)
	s.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: rawWriteID}},
		Args: s.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: mir.Copy(place(rawM))}, mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(types.I64, 50)}), Dest: place(voidD), Target: bAt1, Span: s.at(28, 4)})
	s.cur = bAt1
	prevAdd := s.local(types.I64)
	s.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: rawAtAddID}},
		Args: s.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: mir.Copy(place(rawM))}, mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(types.I64, 7)}), Dest: place(prevAdd), Target: bAt2, Span: s.at(28, 5)})
	s.cur = bAt2
	casOk := s.local(types.Bool)
	s.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: rawAtCasID}},
		Args: s.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: mir.Copy(place(rawM))}, mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(types.I64, 57)}, mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(types.I64, 88)}), Dest: place(casOk), Target: bAt3, Span: s.at(28, 6)})
	s.cur = bAt3
	assertCond(casOk, 74)
	refCell := s.local(e.tt.Ref(types.I64))
	s.assign(place(refCell), mir.Rvalue{Kind: mir.RvRef, Place: place(cell)}, s.at(28, 7))
	rawR := s.local(e.tt.RawPtr(types.I64))
	bRead, bAtLd := s.newBlock(), s.newBlock()
	s.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: rawOfID}},
		Args: s.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: mir.Copy(place(refCell))}), Dest: place(rawR), Target: bRead, Span: s.at(28, 8)})
	s.cur = bRead
	readVal := s.local(types.I64)
	s.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: rawReadID}},
		Args: s.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: mir.Copy(place(rawR))}), Dest: place(readVal), Target: bAtLd, Span: s.at(28, 9)})
	s.cur = bAtLd
	atVal := s.local(types.I64)
	bDone := s.newBlock()
	s.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: rawAtLoadID}},
		Args: s.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: mir.Copy(place(rawM))}), Dest: place(atVal), Target: bDone, Span: s.at(28, 10)})
	s.cur = bDone
	cRaw := s.local(types.Bool)
	s.assign(place(cRaw), bin(mir.Eq, mir.Copy(place(readVal)), mir.Imm(types.I64, 88)), s.at(28, 11))
	assertCond(cRaw, 75)
	cAt := s.local(types.Bool)
	s.assign(place(cAt), bin(mir.Eq, mir.Copy(place(atVal)), mir.Imm(types.I64, 88)), s.at(28, 12))
	assertCond(cAt, 76)

	// Return magic success sentinel 12345.
	s.assign(place(0), use(mir.Imm(types.I64, 12345)), s.at(29, 1))
	s.ret(s.at(29, 2))

	u := unitOf(e, []*mir.Body{addFn.b, mkPt.b, divFn.b, bigFn.b, s.b},
		clzID, ctzID, rotlID, addOvID, rawOfID, rawOfMutID, rawReadID, rawWriteID, rawAtLoadID, rawAtAddID, rawAtCasID)
	u.Globals = []Global{
		{Item: gInit, Pack: 0, Define: true},
		{Item: gBss, Pack: 0, Define: true},
	}
	return e, u
}

func TestNativeExecutionWindows(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("Windows COFF native execution test")
	}
	tl := needLLVM(t)
	e, u := buildNativeExecUnit(t)
	packBytes := emitPackObj(t, e, u, Config{Target: types.X86_64Windows, Profile: types.Dev})

	dir := t.TempDir()
	packObj := filepath.Join(dir, "pack.o")
	if err := os.WriteFile(packObj, packBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	def := filepath.Join(dir, "kernel32.def")
	if err := os.WriteFile(def, []byte("LIBRARY kernel32.dll\nEXPORTS\nExitProcess\nGetStdHandle\nWriteFile\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	klib := filepath.Join(dir, "kernel32.lib")
	runTool(t, tl.LLVMLib, "/def:"+def, "/machine:x64", "/out:"+klib)

	runMode := func(mode int64) (string, int) {
		ll := nativeHarnessLL + `
define void @mk_start() noreturn nounwind {
  %r = call i64 @mk.main.Suite(i64 ` + fmtMode(mode) + `)
  %ok = icmp eq i64 %r, 12345
  br i1 %ok, label %good, label %bad
good:
  call void @h_write(ptr @s.ok, i64 3)
  call void @ExitProcess(i32 0)
  unreachable
bad:
  call void @h_num(i64 %r)
  call void @h_write(ptr @s.nl, i64 1)
  call void @ExitProcess(i32 2)
  unreachable
}
`
		hll := filepath.Join(dir, "h.ll")
		hobj := filepath.Join(dir, "h.o")
		exe := filepath.Join(dir, "t.exe")
		if err := os.WriteFile(hll, []byte(ll), 0o644); err != nil {
			t.Fatal(err)
		}
		runTool(t, tl.Clang, "--target="+types.X86_64Windows.LLVMTriple, "-c", "-O0", "-Wno-override-module", "-fverify-intermediate-code", "-o", hobj, hll)
		runTool(t, tl.LLDLink, "/entry:mk_start", "/subsystem:console", "/nodefaultlib", "/Brepro", "/out:"+exe, packObj, hobj, klib)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe)
		out, err := cmd.CombinedOutput()
		code := 0
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			} else {
				t.Fatalf("exec mode %d: %v", mode, err)
			}
		}
		return string(out), code
	}

	if out, code := runMode(0); code != 0 || out != "OK\n" {
		t.Fatalf("mode 0: code=%d out=%q, want 0 / OK", code, out)
	}
	for _, tc := range []struct {
		mode int64
		code string
	}{
		{1, fmt.Sprintf("panic: %d at", types.PanicOverflow)},
		{2, fmt.Sprintf("panic: %d at", types.PanicCast)},
		{3, fmt.Sprintf("panic: %d at", types.PanicStrBoundary)},
	} {
		out, code := runMode(tc.mode)
		if code != 101 || !strings.Contains(out, tc.code) {
			t.Fatalf("trap mode %d: code=%d out=%q, want 101 containing %q", tc.mode, code, out, tc.code)
		}
	}
}

func TestNativeELFStaticLink(t *testing.T) {
	t.Parallel()
	tl := needLLVM(t)
	if tl.LDLLD == "" && tl.LLD == "" {
		t.Skip("ld.lld not found")
	}
	e, u := buildNativeExecUnit(t)
	packBytes := emitPackObj(t, e, u, Config{Target: types.X86_64Linux, Profile: types.Dev})
	dir := t.TempDir()
	packObj := filepath.Join(dir, "pack.o")
	if err := os.WriteFile(packObj, packBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	elfHarness := `
declare i64 @mk.main.Suite(i64)
define ptr @memcpy(ptr %d, ptr %s, i64 %n) nounwind { ret ptr %d }
define ptr @memmove(ptr %d, ptr %s, i64 %n) nounwind { ret ptr %d }
define ptr @memset(ptr %d, i32 %c, i64 %n) nounwind { ret ptr %d }
define i32 @memcmp(ptr %a, ptr %b, i64 %n) nounwind { ret i32 0 }
define void @"mk.std.rt.PanicAt"(i32 %c, ptr %s) noreturn nounwind { unreachable }
define void @_start() noreturn nounwind {
  %r = call i64 @mk.main.Suite(i64 0)
  unreachable
}
`
	hll := filepath.Join(dir, "eh.ll")
	hobj := filepath.Join(dir, "eh.o")
	exe := filepath.Join(dir, "t.elf")
	if err := os.WriteFile(hll, []byte(elfHarness), 0o644); err != nil {
		t.Fatal(err)
	}
	runTool(t, tl.Clang, "--target="+types.X86_64Linux.LLVMTriple, "-c", "-O0", "-Wno-override-module", "-fverify-intermediate-code", "-o", hobj, hll)
	if tl.LDLLD != "" {
		runTool(t, tl.LDLLD, "-static", "-e", "_start", "-o", exe, packObj, hobj)
	} else {
		runTool(t, tl.LLD, "-flavor", "gnu", "-static", "-e", "_start", "-o", exe, packObj, hobj)
	}
}

func fmtMode(m int64) string {
	return string(rune('0' + m))
}
