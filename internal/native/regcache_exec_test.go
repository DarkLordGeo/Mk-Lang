// Why: the native backend reuses a local's value from the register that last
// loaded or stored it instead of reloading the frame slot, so every place that
// can change a slot or a register behind that reuse (stores through &mut,
// callees writing through pointers, narrow wraps that leave junk above the
// value, labels joined from other paths, calls, traps) must still give the
// same results as a frame reload.
//
// What: buildRegCacheUnit (functions RcLoop, RcSquare, RcAliasMut,
// RcCallClobber, RcNarrow8, RcNarrowI16, RcNarrow32, RcNarrowIndex, RcFloat64,
// RcFloat32, RcSwitchBool, RcNotBool, RcDivShift, RcIndexStep, RcFallible,
// RcIndexStoreU8, RcIndexStoreI8, RcRetNarrow, each (a: i64, b: i64): i64, with helpers RcBump, RcDivE,
// RcLow32, RcLow16), regCacheCases (the inputs and the Go expectation of each
// call), TestNativeRegCacheWin64 and TestNativeRegCacheSysV.
//
// How: emits the unit for x86_64-windows, and for x86_64-linux rewritten as a
// COFF object called through x86_64_sysvcc, links each with a CRT-free LLVM IR
// harness that calls every case and prints the results, runs it on the
// Windows host and compares every result with Go's.

package native

import (
	"fmt"
	"math"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

type regCacheCase struct {
	fn   string
	args [][2]int64
	want func(a, b int64) int64
}

var regCacheCases = []regCacheCase{
	{"RcLoop", [][2]int64{{0, 7}, {1, 7}, {10, -3}, {37, 1000}}, func(a, b int64) int64 {
		s := b
		for i := int64(0); i < a; i++ {
			s += i
		}
		return s
	}},
	{"RcSquare", [][2]int64{{5, 7}, {-9, 100}, {3000, 1}}, func(a, b int64) int64 { return 2*a*a - b }},
	{"RcAliasMut", [][2]int64{{5, 7}, {-4, 9}}, func(a, b int64) int64 { return b*1000 + a }},
	{"RcCallClobber", [][2]int64{{5, 7}, {-40, 9}}, func(a, b int64) int64 { return (a+b)*1000 + a }},
	{"RcNarrow8", [][2]int64{{0x1234_5678_9ABC_DEF3, 0}, {200, 0}, {-1, 0}}, func(a, b int64) int64 { return int64(uint8(a) * 2) }},
	{"RcNarrowI16", [][2]int64{{0x1234_5678_9ABC_C001, 0}, {0x7FFF, 0}, {-3, 0}}, func(a, b int64) int64 { return int64(int16(a) * 2) }},
	{"RcNarrow32", [][2]int64{{0x1234_5678_9ABC_DEF3, 0}, {-1, 0}, {65537, 0}}, func(a, b int64) int64 { return int64(uint32(a) * uint32(a)) }},
	{"RcNarrowIndex", [][2]int64{{0x1234_5678_9ABC_DE00, 0}, {0x7700_0000_0000_0002, 0}, {1, 0}}, func(a, b int64) int64 {
		arr := [4]int64{10, 20, 30, 40}
		i := uint8(a)
		return arr[i]*100 + arr[i+1]
	}},
	{"RcFloat64", [][2]int64{{5, 0}, {-12, 0}, {100000, 0}}, func(a, b int64) int64 { return a*a + a }},
	{"RcFloat32", [][2]int64{{5, 0}, {-12, 0}, {1000, 0}}, func(a, b int64) int64 { return a*a - a }},
	{"RcSwitchBool", [][2]int64{{9, 2}, {2, 9}, {4, 4}}, func(a, b int64) int64 {
		if a > b {
			return (a + b) * 2
		}
		return (a + b) * 3
	}},
	{"RcNotBool", [][2]int64{{9, 2}, {2, 9}}, func(a, b int64) int64 {
		if !(a < b) {
			return a - b
		}
		return b - a + 1000
	}},
	{"RcDivShift", [][2]int64{{47, 5}, {-47, 5}, {1000, 7}}, func(a, b int64) int64 { return a/b + (a%b)*100 + (a<<3)*10000 }},
	{"RcIndexStep", [][2]int64{{0, 0}, {5, 6}}, func(a, b int64) int64 { return a*100 + b + 2244 }},
	{"RcFallible", [][2]int64{{84, 2}, {10, 0}, {-9, 3}}, func(a, b int64) int64 {
		if b == 0 {
			return -1
		}
		return a/b + 1
	}},
	{"RcIndexStoreU8", [][2]int64{{0x1234_5678_9ABC_DE02, 77}, {0x7F00_0000_0000_FF00, 5}, {3, 9}}, func(a, b int64) int64 {
		arr := [4]int64{1, 2, 3, 4}
		arr[uint8(a)] = b
		return arr[0] + arr[1]*100 + arr[2]*10000 + arr[3]*1000000
	}},
	{"RcIndexStoreI8", [][2]int64{{0x1234_5678_9ABC_DE01, 66}, {-0x100 + 3, 8}, {0x7F00_0000_0000_FF00, 5}}, func(a, b int64) int64 {
		arr := [4]int64{1, 2, 3, 4}
		arr[int8(a)] = b
		return arr[0] + arr[1]*100 + arr[2]*10000 + arr[3]*1000000
	}},
	{"RcRetNarrow", [][2]int64{{0x1234_5678_9ABC_DEF3, 0}, {0x0000_0001_0000_8001, 0}, {-2, 0}}, func(a, b int64) int64 {
		return int64(uint32(a))*10 + int64(int16(a))
	}},
}

// buildRegCacheUnit builds every Rc function in one pack.
func buildRegCacheUnit() (*testEnv, *Unit) {
	e := newTestEnv()
	i64x2 := []types.TypeID{types.I64, types.I64}
	var bodies []*mir.Body
	newFn := func(name string, params []types.TypeID, result types.TypeID, errs types.ErrorSetID) (types.ItemID, *fnb) {
		id := e.fn(name, params, result, errs)
		f := e.body(id)
		bodies = append(bodies, f.b)
		return id, f
	}
	imm := func(v int64) mir.Operand { return mir.Imm(types.I64, uint64(v)) }
	cp := func(l mir.LocalID) mir.Operand { return mir.Copy(place(l)) }
	cast := func(kind mir.CastKind, o mir.Operand, t types.TypeID) mir.Rvalue {
		return mir.Rvalue{Kind: mir.RvCast, Cast: kind, A: o, Type: t}
	}
	call := func(f *fnb, fn types.ItemID, dest mir.LocalID, args ...mir.Operand) {
		next := f.newBlock()
		var as []mir.Arg
		for _, o := range args {
			as = append(as, mir.Arg{Mode: mir.ArgMove, Operand: o})
		}
		f.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: fn}},
			Args:   f.b.AddArgs(as...), Dest: place(dest), Target: next, Span: f.at(1, 1)})
		f.cur = next
	}
	switchBool := func(f *fnb, c mir.LocalID, onTrue, onFalse mir.BlockID) {
		f.term(mir.Terminator{Kind: mir.TermSwitch, On: cp(c),
			Cases:   f.b.AddCases(mir.SwitchCase{Value: 1, Target: onTrue}, mir.SwitchCase{Value: 0, Target: onFalse}),
			Default: mir.NoBlock, Span: f.at(1, 2)})
	}
	arr4 := e.tt.Array(types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, 4)}, types.I64)
	array := func(f *fnb, vals ...int64) mir.LocalID {
		l := f.local(arr4)
		var ops []mir.Operand
		for _, v := range vals {
			ops = append(ops, imm(v))
		}
		f.assign(place(l), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggArray, Type: arr4, Ops: f.b.AddOperands(ops...)}, f.at(1, 3))
		return l
	}
	elem := func(f *fnb, arr, idx mir.LocalID) mir.Operand {
		return mir.Copy(f.b.Place(arr, mir.Projection{Kind: mir.ProjIndex, A: uint32(idx), Type: types.I64}))
	}

	// Helpers: RcBump(p: &mut i64, by: i64): i64 { *p = *p + by; return *p }
	mutI64 := e.tt.Mut(types.I64)
	bumpID, bump := newFn("RcBump", []types.TypeID{mutI64, types.I64}, types.I64, 0)
	deref := bump.b.Place(1, mir.Projection{Kind: mir.ProjDeref, Type: types.I64})
	bt := bump.local(types.I64)
	bump.assign(place(bt), bin(mir.Add, mir.Copy(deref), cp(2)), bump.at(2, 1))
	bump.assign(deref, use(cp(bt)), bump.at(2, 2))
	bump.assign(place(0), use(mir.Copy(deref)), bump.at(2, 3))
	bump.ret(bump.at(2, 4))

	// RcDivE(a, b): ZeroDivRc!i64
	errZero := e.errItem("ZeroDivRc")
	errSet := e.tt.ErrorSet([]types.ErrorMember{{Item: errZero}})
	divEID, divE := newFn("RcDivE", i64x2, types.I64, errSet)
	dz := divE.local(types.Bool)
	divE.assign(place(dz), bin(mir.Eq, cp(2), imm(0)), divE.at(3, 1))
	zb, ob := divE.newBlock(), divE.newBlock()
	switchBool(divE, dz, zb, ob)
	divE.cur = zb
	ev := divE.local(e.tt.ErrorSetType(errSet))
	divE.assign(place(ev), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggError, Item: errZero}, divE.at(3, 2))
	divE.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggErr, Ops: divE.b.AddOperands(cp(ev))}, divE.at(3, 2))
	divE.ret(divE.at(3, 2))
	divE.cur = ob
	dq := divE.local(types.I64)
	divE.assign(place(dq), bin(mir.Div, cp(1), cp(2)), divE.at(3, 3))
	divE.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggOk, Ops: divE.b.AddOperands(cp(dq))}, divE.at(3, 4))
	divE.ret(divE.at(3, 4))

	// RcLow32(x: i64): u32 and RcLow16(x: i64): i16 return a truncation.
	low32ID, low32 := newFn("RcLow32", []types.TypeID{types.I64}, types.U32, 0)
	low32.assign(place(0), cast(mir.CastTrunc, cp(1), types.U32), low32.at(4, 1))
	low32.ret(low32.at(4, 1))
	low16ID, low16 := newFn("RcLow16", []types.TypeID{types.I64}, types.I16, 0)
	low16.assign(place(0), cast(mir.CastTrunc, cp(1), types.I16), low16.at(4, 2))
	low16.ret(low16.at(4, 2))

	// RcLoop: s = b; i = 0; while i < a { s = s + i; i = i + 1 }; return s
	{
		_, f := newFn("RcLoop", i64x2, types.I64, 0)
		s, i, c, t, u := f.local(types.I64), f.local(types.I64), f.local(types.Bool), f.local(types.I64), f.local(types.I64)
		f.assign(place(s), use(cp(2)), f.at(5, 1))
		f.assign(place(i), use(imm(0)), f.at(5, 2))
		head, body, exit := f.newBlock(), f.newBlock(), f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermGoto, Target: head, Span: f.at(5, 3)})
		f.cur = head
		f.assign(place(c), bin(mir.Lt, cp(i), cp(1)), f.at(5, 4))
		switchBool(f, c, body, exit)
		f.cur = body
		f.assign(place(t), bin(mir.Add, cp(s), cp(i)), f.at(5, 5))
		f.assign(place(s), use(mir.Move(place(t))), f.at(5, 6))
		f.assign(place(u), bin(mir.Add, cp(i), imm(1)), f.at(5, 7))
		f.assign(place(i), use(mir.Move(place(u))), f.at(5, 8))
		f.term(mir.Terminator{Kind: mir.TermGoto, Target: head, Span: f.at(5, 9)})
		f.cur = exit
		f.assign(place(0), use(cp(s)), f.at(5, 10))
		f.ret(f.at(5, 11))
	}

	// RcSquare: t = a * a; u = t; v = u + u; w = v - b; return w
	{
		_, f := newFn("RcSquare", i64x2, types.I64, 0)
		t, u, v, w := f.local(types.I64), f.local(types.I64), f.local(types.I64), f.local(types.I64)
		f.assign(place(t), bin(mir.Mul, cp(1), cp(1)), f.at(6, 1))
		f.assign(place(u), use(mir.Move(place(t))), f.at(6, 2))
		f.assign(place(v), bin(mir.Add, cp(u), cp(u)), f.at(6, 3))
		f.assign(place(w), bin(mir.Sub, cp(v), cp(2)), f.at(6, 4))
		f.assign(place(0), use(cp(w)), f.at(6, 5))
		f.ret(f.at(6, 6))
	}

	// RcAliasMut: x = a; y = x; r = &mut x; *r = b; z = x; return z*1000 + y
	{
		_, f := newFn("RcAliasMut", i64x2, types.I64, 0)
		x, y, r, z, m := f.local(types.I64), f.local(types.I64), f.local(mutI64), f.local(types.I64), f.local(types.I64)
		f.assign(place(x), use(cp(1)), f.at(7, 1))
		f.assign(place(y), use(cp(x)), f.at(7, 2))
		f.assign(place(r), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Exclusive, Place: place(x)}, f.at(7, 3))
		f.assign(f.b.Place(r, mir.Projection{Kind: mir.ProjDeref, Type: types.I64}), use(cp(2)), f.at(7, 4))
		f.assign(place(z), use(cp(x)), f.at(7, 5))
		f.assign(place(m), bin(mir.Mul, cp(z), imm(1000)), f.at(7, 6))
		f.assign(place(0), bin(mir.Add, cp(m), cp(y)), f.at(7, 7))
		f.ret(f.at(7, 8))
	}

	// RcCallClobber: x = a; y = x; q = RcBump(&mut x, b); z = x; w = q - z;
	// return z*1000 + y + w
	{
		_, f := newFn("RcCallClobber", i64x2, types.I64, 0)
		x, y, r, q, z, w, m, n := f.local(types.I64), f.local(types.I64), f.local(mutI64), f.local(types.I64),
			f.local(types.I64), f.local(types.I64), f.local(types.I64), f.local(types.I64)
		f.assign(place(x), use(cp(1)), f.at(8, 1))
		f.assign(place(y), use(cp(x)), f.at(8, 2))
		f.assign(place(r), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Exclusive, Place: place(x)}, f.at(8, 3))
		call(f, bumpID, q, cp(r), cp(2))
		f.assign(place(z), use(cp(x)), f.at(8, 4))
		f.assign(place(w), bin(mir.Sub, cp(q), cp(z)), f.at(8, 5))
		f.assign(place(m), bin(mir.Mul, cp(z), imm(1000)), f.at(8, 6))
		f.assign(place(n), bin(mir.Add, cp(m), cp(y)), f.at(8, 7))
		f.assign(place(0), bin(mir.Add, cp(n), cp(w)), f.at(8, 8))
		f.ret(f.at(8, 9))
	}

	// RcNarrow8: x = Trunc[u8](a); y = x +% x; return i64(y)
	{
		_, f := newFn("RcNarrow8", i64x2, types.I64, 0)
		x, y := f.local(types.U8), f.local(types.U8)
		f.assign(place(x), cast(mir.CastTrunc, cp(1), types.U8), f.at(9, 1))
		f.assign(place(y), bin(mir.AddWrap, cp(x), cp(x)), f.at(9, 2))
		f.assign(place(0), cast(mir.CastLossless, cp(y), types.I64), f.at(9, 3))
		f.ret(f.at(9, 4))
	}

	// RcNarrowI16: x = Trunc[i16](a); y = x +% x; return i64(y)
	{
		_, f := newFn("RcNarrowI16", i64x2, types.I64, 0)
		x, y := f.local(types.I16), f.local(types.I16)
		f.assign(place(x), cast(mir.CastTrunc, cp(1), types.I16), f.at(10, 1))
		f.assign(place(y), bin(mir.AddWrap, cp(x), cp(x)), f.at(10, 2))
		f.assign(place(0), cast(mir.CastLossless, cp(y), types.I64), f.at(10, 3))
		f.ret(f.at(10, 4))
	}

	// RcNarrow32: x = Trunc[u32](a); y = x *% x; return i64(y)
	{
		_, f := newFn("RcNarrow32", i64x2, types.I64, 0)
		x, y := f.local(types.U32), f.local(types.U32)
		f.assign(place(x), cast(mir.CastTrunc, cp(1), types.U32), f.at(11, 1))
		f.assign(place(y), bin(mir.MulWrap, cp(x), cp(x)), f.at(11, 2))
		f.assign(place(0), cast(mir.CastLossless, cp(y), types.I64), f.at(11, 3))
		f.ret(f.at(11, 4))
	}

	// RcNarrowIndex: arr = [10, 20, 30, 40]; i = Trunc[u8](a); v1 = arr[i];
	// j = i +% 1; v2 = arr[j]; return v1*100 + v2
	{
		_, f := newFn("RcNarrowIndex", i64x2, types.I64, 0)
		arr := array(f, 10, 20, 30, 40)
		i, j, v1, v2, m := f.local(types.U8), f.local(types.U8), f.local(types.I64), f.local(types.I64), f.local(types.I64)
		f.assign(place(i), cast(mir.CastTrunc, cp(1), types.U8), f.at(12, 1))
		f.assign(place(v1), use(elem(f, arr, i)), f.at(12, 2))
		f.assign(place(j), bin(mir.AddWrap, cp(i), mir.Imm(types.U8, 1)), f.at(12, 3))
		f.assign(place(v2), use(elem(f, arr, j)), f.at(12, 4))
		f.assign(place(m), bin(mir.Mul, cp(v1), imm(100)), f.at(12, 5))
		f.assign(place(0), bin(mir.Add, cp(m), cp(v2)), f.at(12, 6))
		f.ret(f.at(12, 7))
	}

	// RcFloat64: x = Trunc[f64](a); g = x * x; h = g; k = h + x; return Trunc[i64](k)
	{
		_, f := newFn("RcFloat64", i64x2, types.I64, 0)
		x, g, h, k := f.local(types.F64), f.local(types.F64), f.local(types.F64), f.local(types.F64)
		f.assign(place(x), cast(mir.CastTrunc, cp(1), types.F64), f.at(13, 1))
		f.assign(place(g), bin(mir.Mul, cp(x), cp(x)), f.at(13, 2))
		f.assign(place(h), use(mir.Move(place(g))), f.at(13, 3))
		f.assign(place(k), bin(mir.Add, cp(h), cp(x)), f.at(13, 4))
		f.assign(place(0), cast(mir.CastTrunc, cp(k), types.I64), f.at(13, 5))
		f.ret(f.at(13, 6))
	}

	// RcFloat32: x = Trunc[f32](a); g = x * x; k = g - x; return Trunc[i64](k)
	{
		_, f := newFn("RcFloat32", i64x2, types.I64, 0)
		x, g, k := f.local(types.F32), f.local(types.F32), f.local(types.F32)
		f.assign(place(x), cast(mir.CastTrunc, cp(1), types.F32), f.at(14, 1))
		f.assign(place(g), bin(mir.Mul, cp(x), cp(x)), f.at(14, 2))
		f.assign(place(k), bin(mir.Sub, cp(g), cp(x)), f.at(14, 3))
		f.assign(place(0), cast(mir.CastTrunc, cp(k), types.I64), f.at(14, 4))
		f.ret(f.at(14, 5))
	}

	// RcSwitchBool: x = a + b; c = a > b; if c { return x*2 } return x*3
	{
		_, f := newFn("RcSwitchBool", i64x2, types.I64, 0)
		x, c := f.local(types.I64), f.local(types.Bool)
		f.assign(place(x), bin(mir.Add, cp(1), cp(2)), f.at(15, 1))
		f.assign(place(c), bin(mir.Gt, cp(1), cp(2)), f.at(15, 2))
		yes, no := f.newBlock(), f.newBlock()
		switchBool(f, c, yes, no)
		f.cur = yes
		f.assign(place(0), bin(mir.Mul, cp(x), imm(2)), f.at(15, 3))
		f.ret(f.at(15, 4))
		f.cur = no
		f.assign(place(0), bin(mir.Mul, cp(x), imm(3)), f.at(15, 5))
		f.ret(f.at(15, 6))
	}

	// RcNotBool: c = a < b; d = !c; if d { return a - b } return b - a + 1000
	{
		_, f := newFn("RcNotBool", i64x2, types.I64, 0)
		c, d, t := f.local(types.Bool), f.local(types.Bool), f.local(types.I64)
		f.assign(place(c), bin(mir.Lt, cp(1), cp(2)), f.at(16, 1))
		f.assign(place(d), mir.Rvalue{Kind: mir.RvUnary, Un: mir.Not, A: cp(c)}, f.at(16, 2))
		yes, no := f.newBlock(), f.newBlock()
		switchBool(f, d, yes, no)
		f.cur = yes
		f.assign(place(0), bin(mir.Sub, cp(1), cp(2)), f.at(16, 3))
		f.ret(f.at(16, 4))
		f.cur = no
		f.assign(place(t), bin(mir.Sub, cp(2), cp(1)), f.at(16, 5))
		f.assign(place(0), bin(mir.Add, cp(t), imm(1000)), f.at(16, 6))
		f.ret(f.at(16, 7))
	}

	// RcDivShift: x = a; q = x / b; r = x % b; s = x << 3; return q + r*100 + s*10000
	{
		_, f := newFn("RcDivShift", i64x2, types.I64, 0)
		x, q, r, s, r1, s1, t := f.local(types.I64), f.local(types.I64), f.local(types.I64), f.local(types.I64),
			f.local(types.I64), f.local(types.I64), f.local(types.I64)
		f.assign(place(x), use(cp(1)), f.at(17, 1))
		f.assign(place(q), bin(mir.Div, cp(x), cp(2)), f.at(17, 2))
		f.assign(place(r), bin(mir.Rem, cp(x), cp(2)), f.at(17, 3))
		f.assign(place(s), bin(mir.Shl, cp(x), mir.Imm(types.U32, 3)), f.at(17, 4))
		f.assign(place(r1), bin(mir.Mul, cp(r), imm(100)), f.at(17, 5))
		f.assign(place(s1), bin(mir.Mul, cp(s), imm(10000)), f.at(17, 6))
		f.assign(place(t), bin(mir.Add, cp(q), cp(r1)), f.at(17, 7))
		f.assign(place(0), bin(mir.Add, cp(t), cp(s1)), f.at(17, 8))
		f.ret(f.at(17, 9))
	}

	// RcIndexStep: arr = [11, 22, 33, 44]; i = 1; v1 = arr[i]; i = i + 2;
	// v2 = arr[i]; return v1*100 + v2 + a*100 + b
	{
		_, f := newFn("RcIndexStep", i64x2, types.I64, 0)
		arr := array(f, 11, 22, 33, 44)
		i, j, v1, v2, m, n, p := f.local(types.Int), f.local(types.Int), f.local(types.I64), f.local(types.I64),
			f.local(types.I64), f.local(types.I64), f.local(types.I64)
		f.assign(place(i), use(mir.Imm(types.Int, 1)), f.at(18, 1))
		f.assign(place(v1), use(elem(f, arr, i)), f.at(18, 2))
		f.assign(place(j), bin(mir.Add, cp(i), mir.Imm(types.Int, 2)), f.at(18, 3))
		f.assign(place(i), use(mir.Move(place(j))), f.at(18, 4))
		f.assign(place(v2), use(elem(f, arr, i)), f.at(18, 5))
		f.assign(place(m), bin(mir.Mul, cp(v1), imm(100)), f.at(18, 6))
		f.assign(place(n), bin(mir.Mul, cp(1), imm(100)), f.at(18, 7))
		f.assign(place(p), bin(mir.Add, cp(m), cp(v2)), f.at(18, 8))
		f.assign(place(m), bin(mir.Add, cp(p), cp(n)), f.at(18, 9))
		f.assign(place(0), bin(mir.Add, cp(m), cp(2)), f.at(18, 10))
		f.ret(f.at(18, 11))
	}

	// RcFallible: q = 0; q = RcDivE(a, b) else { return -1 }; return q + 1
	{
		_, f := newFn("RcFallible", i64x2, types.I64, 0)
		q, eb := f.local(types.I64), f.local(e.tt.ErrorSetType(errSet))
		f.assign(place(q), use(imm(0)), f.at(19, 1))
		ok, bad := f.newBlock(), f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: divEID}},
			Args:   f.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: cp(1)}, mir.Arg{Mode: mir.ArgMove, Operand: cp(2)}),
			Dest:   place(q), Target: ok,
			HasErr: true, Err: mir.ErrorEdge{Error: eb, Block: bad}, Span: f.at(19, 2)})
		f.cur = ok
		f.assign(place(0), bin(mir.Add, cp(q), imm(1)), f.at(19, 3))
		f.ret(f.at(19, 4))
		f.cur = bad
		f.assign(place(0), use(imm(-1)), f.at(19, 5))
		f.ret(f.at(19, 6))
	}

	// RcIndexStoreU8 and RcIndexStoreI8: farr = [1.0, 2.0, 3.0, 4.0];
	// f = Trunc[f64](b); i = Trunc[u8 or i8](a); farr[i] = f; return the
	// elements combined. The float store leaves the narrow index in RAX
	// while the element address is built in RDI.
	f64arr := e.tt.Array(types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, 4)}, types.F64)
	for _, it := range []struct {
		name string
		idx  types.TypeID
	}{{"RcIndexStoreU8", types.U8}, {"RcIndexStoreI8", types.I8}} {
		_, f := newFn(it.name, i64x2, types.I64, 0)
		farr := f.local(f64arr)
		var ops []mir.Operand
		for _, v := range []float64{1, 2, 3, 4} {
			ops = append(ops, mir.Imm(types.F64, math.Float64bits(v)))
		}
		f.assign(place(farr), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggArray, Type: f64arr, Ops: f.b.AddOperands(ops...)}, f.at(21, 1))
		fv, i := f.local(types.F64), f.local(it.idx)
		f.assign(place(fv), cast(mir.CastTrunc, cp(2), types.F64), f.at(21, 2))
		f.assign(place(i), cast(mir.CastTrunc, cp(1), it.idx), f.at(21, 3))
		f.assign(f.b.Place(farr, mir.Projection{Kind: mir.ProjIndex, A: uint32(i), Type: types.F64}), use(cp(fv)), f.at(21, 4))
		acc := f.local(types.I64)
		f.assign(place(acc), use(imm(0)), f.at(21, 5))
		for j, scale := range []int64{1, 100, 10000, 1000000} {
			ej, tj, mj, sj := f.local(types.Int), f.local(types.I64), f.local(types.I64), f.local(types.I64)
			f.assign(place(ej), use(mir.Imm(types.Int, uint64(j))), f.at(21, 6))
			f.assign(place(tj), cast(mir.CastTrunc, mir.Copy(f.b.Place(farr, mir.Projection{Kind: mir.ProjIndex, A: uint32(ej), Type: types.F64})), types.I64), f.at(21, 7))
			f.assign(place(mj), bin(mir.Mul, cp(tj), imm(scale)), f.at(21, 8))
			f.assign(place(sj), bin(mir.Add, cp(acc), cp(mj)), f.at(21, 9))
			f.assign(place(acc), use(cp(sj)), f.at(21, 10))
		}
		f.assign(place(0), use(cp(acc)), f.at(21, 11))
		f.ret(f.at(21, 12))
	}

	// RcRetNarrow: r = RcLow32(a); s = RcLow16(a); return i64(r)*10 + i64(s)
	{
		_, f := newFn("RcRetNarrow", i64x2, types.I64, 0)
		r, s, r64, s64, m := f.local(types.U32), f.local(types.I16), f.local(types.I64), f.local(types.I64), f.local(types.I64)
		call(f, low32ID, r, cp(1))
		call(f, low16ID, s, cp(1))
		f.assign(place(r64), cast(mir.CastLossless, cp(r), types.I64), f.at(20, 1))
		f.assign(place(s64), cast(mir.CastLossless, cp(s), types.I64), f.at(20, 2))
		f.assign(place(m), bin(mir.Mul, cp(r64), imm(10)), f.at(20, 3))
		f.assign(place(0), bin(mir.Add, cp(m), cp(s64)), f.at(20, 4))
		f.ret(f.at(20, 5))
	}
	return e, unitOf(e, bodies)
}

// regCacheHarnessIR is the harness h_main: it calls every case with every
// input and prints the results separated by spaces.
func regCacheHarnessIR(sysv bool) string {
	cc := ""
	if sysv {
		cc = "x86_64_sysvcc "
	}
	var b strings.Builder
	b.WriteString("@s.rcsp = private constant [1 x i8] c\" \"\n")
	for _, c := range regCacheCases {
		fmt.Fprintf(&b, "declare %si64 @\"mk.main.%s\"(i64, i64)\n", cc, c.fn)
	}
	b.WriteString("\ndefine internal void @h_main() nounwind {\n")
	n := 0
	for _, c := range regCacheCases {
		for _, in := range c.args {
			fmt.Fprintf(&b, "  %%r%d = call %si64 @\"mk.main.%s\"(i64 %d, i64 %d)\n", n, cc, c.fn, in[0], in[1])
			fmt.Fprintf(&b, "  call void @h_num(i64 %%r%d)\n  call void @h_write(ptr @s.rcsp, i64 1)\n", n)
			n++
		}
	}
	b.WriteString("  call void @h_write(ptr @s.nl, i64 1)\n  ret void\n}\n")
	return b.String()
}

// regCacheVerdict compares the harness output with Go's result of every call.
func regCacheVerdict(t *testing.T, flavor, out string, code int) {
	t.Helper()
	if code != 0 {
		t.Fatalf("%s: exit %d, output %q", flavor, code, out)
	}
	got := strings.Fields(out)
	n := 0
	for _, c := range regCacheCases {
		for _, in := range c.args {
			want := c.want(in[0], in[1])
			if n >= len(got) {
				t.Fatalf("%s: output %q ends before %s(%d, %d)", flavor, out, c.fn, in[0], in[1])
			}
			if g, err := strconv.ParseInt(got[n], 10, 64); err != nil || g != want {
				t.Errorf("%s: %s(%d, %d) = %s, want %d", flavor, c.fn, in[0], in[1], got[n], want)
			}
			n++
		}
	}
	if n != len(got) {
		t.Errorf("%s: %d results, want %d: %q", flavor, len(got), n, out)
	}
}

func TestNativeRegCacheWin64(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("Windows COFF native execution test")
	}
	needLLVM(t)
	e, u := buildRegCacheUnit()
	pack := emitPackObj(t, e, u, Config{Target: types.X86_64Windows, Profile: types.Dev})
	out, code := homeLinkWindows(t, t.TempDir(), "rcwin64", pack, regCacheHarnessIR(false))
	regCacheVerdict(t, "x86_64-windows", out, code)
}

// TestNativeRegCacheSysV runs the x86_64-linux code of the unit on a Windows
// host: emitted for System V, written as COFF, called through x86_64_sysvcc.
func TestNativeRegCacheSysV(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("System V code in a COFF object runs on a Windows host")
	}
	needLLVM(t)
	e, u := buildRegCacheUnit()
	cfg := Config{Target: types.X86_64Linux, Profile: types.Dev}
	emitPackObj(t, e, u, cfg) // validates the MIR, emits the ELF
	pe := newPackEmit(u, 0, e, cfg)
	if r := pe.canEmitPack(); r != "" {
		t.Fatalf("x86_64-linux pack falls back: %s", r)
	}
	mod, err := pe.emit()
	if err != nil {
		t.Fatal(err)
	}
	pack, err := buildCOFF(mod)
	if err != nil {
		t.Fatal(err)
	}
	out, code := homeLinkWindows(t, t.TempDir(), "rcsysv", pack, regCacheHarnessIR(true))
	regCacheVerdict(t, "x86_64 System V", out, code)
}
