// Why: 3-register internal E!T lowering and 3-module preserve_nonecc threaded
// dispatch must strictly respect C-ABI gating boundaries (extern, fn values,
// dyn, tasks) and preserve soundness when a dispatch table is mixed with normal
// calls or reaches the x86-64/Win64 register budget.
//
// What: TestRet3InternalGatingAudit, TestRet3DeepTryChainAudit,
// TestPnone3Module32OpcodeVM, and TestPnoneMixedUseAudit.
//
// How: constructs multi-pack MIR units for internal gating, 5-level E!str and
// E![]u64 try chains, a 3-module 32-opcode threaded VM (with []u8 + mut []u64
// + scalar regs), and mixed become/normal CallValue uses across Win64, Linux
// x86-64, and AArch64 IR + runtime execution.

package codegen

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

func TestRet3InternalGatingAudit(t *testing.T) {
	t.Parallel()
	// Verify LowerInternal is strictly gated OFF (must keep sret([24 x i8])) for:
	// extern, export extern (Extern=true), fn values (AddrTaken / const reloc),
	// Spawned task body, section func, and normal Main.
	e := newTestEnv()
	_, errSet, errSetT, _, _, _ := makeErrTypes(e)
	retStr := e.tt.ReturnType(types.Str, errSet)

	makeRetStrBody := func(item types.ItemID, hasErr bool) *mir.Body {
		f := e.body(item)
		sp := f.at(1, 1)
		if !hasErr {
			s := f.local(types.Str)
			f.assign(place(s), use(strConst(e, "gated")), sp)
			f.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggOk, Ops: f.b.AddOperands(mir.Move(place(s))), Type: retStr}, sp)
			f.ret(sp)
			return f.b
		}
		ev := f.local(errSetT)
		f.assign(place(ev), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggError, Item: e.tt.Members(errSet)[0].Item, Type: errSetT}, sp)
		f.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggErr, Ops: f.b.AddOperands(mir.Move(place(ev))), Type: retStr}, sp)
		f.ret(sp)
		return f.b
	}

	extItem := e.fn("GatedExportExtern", []types.TypeID{types.I64}, types.Str, errSet)
	e.items.Get(extItem).Decl.(*types.FuncDecl).Sig.Extern = true

	fnValItem := e.fn("GatedFnVal", []types.TypeID{types.I64}, types.Str, errSet)
	spawnItem := e.fn("GatedSpawned", []types.TypeID{types.I64}, types.Str, errSet)
	secItem := e.fn("GatedSection", []types.TypeID{types.I64}, types.Str, errSet)
	e.items.Get(secItem).Decl.(*types.FuncDecl).Section = ".init_array"
	internalItem := e.fn("AllowedInternal", []types.TypeID{types.I64}, types.Str, errSet)

	// Const reloc referencing GatedFnVal via a constant table (not marked AddrTaken explicitly in MIR to also test valueFns!).
	fnT := e.tt.Fn(types.FnType{Params: []types.FnParam{{Type: types.I64}}, Result: types.Str, Errors: errSet})
	tabItem, tabT := makeFnTableConst(e, "VTable", false, fnT, fnValItem)

	drvItem := e.fn("Driver", nil, types.I64, 0)
	drv := e.body(drvItem)
	sp := drv.at(2, 1)
	tl := drv.local(tabT)
	drv.assign(place(tl), mir.Rvalue{Kind: mir.RvConstRef, Item: tabItem, Type: tabT}, sp)
	drv.assign(place(0), use(mir.Imm(types.I64, 0)), sp)
	drv.ret(sp)

	u := unitOf(e, []*mir.Body{
		makeRetStrBody(extItem, false),
		makeRetStrBody(fnValItem, false),
		makeRetStrBody(spawnItem, false),
		makeRetStrBody(secItem, false),
		makeRetStrBody(internalItem, true),
		drv.b,
	})
	u.Funcs[2].Spawned = true // GatedSpawned

	for _, target := range types.Targets() {
		ll := emit(t, e, u, target, types.Release)
		for _, gated := range []string{"mk.main.GatedExportExtern", "mk.main.GatedFnVal", "mk.main.GatedSpawned", "mk.main.GatedSection"} {
			def := fnDefText(ll, gated)
			head := def[:strings.IndexByte(def, '\n')]
			if !strings.Contains(head, "sret([24 x i8])") {
				t.Errorf("%s %s must remain sret([24 x i8]):\n%s", target.Name, gated, head)
			}
		}
		intDef := fnDefText(ll, "mk.main.AllowedInternal")
		intHead := intDef[:strings.IndexByte(intDef, '\n')]
		if strings.Contains(intHead, "sret(") {
			t.Errorf("%s AllowedInternal should use 3-reg LowerInternal:\n%s", target.Name, intHead)
		}
	}
}

func TestRet3DeepTryChainAudit(t *testing.T) {
	t.Parallel()
	// 5-level deep `try` chain for BOTH E!str and E![]u64!
	e2 := newTestEnv()
	u := buildDeepTryUnit(e2)
	for _, target := range types.Targets() {
		ll := emit(t, e2, u, target, types.Release)
		for _, sym := range []string{"mk.main.TryStr5", "mk.main.TrySl5", "mk.main.LeafStr", "mk.main.LeafSl"} {
			def := fnDefText(ll, sym)
			head := def[:strings.IndexByte(def, '\n')]
			if strings.Contains(head, "sret(") {
				t.Errorf("%s %s must not use sret:\n%s", target.Name, sym, head)
			}
		}
		clangAsm(t, target, t.TempDir(), "deeptry", ll, "-O2")
	}
	for _, target := range runTargets {
		for _, prof := range []types.Profile{types.Dev, types.Release} {
			opt := "-O0"
			if prof == types.Release {
				opt = "-O2"
			}
			t.Run(target.Name+"-"+opt, func(t *testing.T) {
				ll := emit(t, e2, u, target, prof)
				dir := t.TempDir()
				osIR, kernel := harnessOS(target)
				harness := osIR + `
declare i64 @"mk.main.RunDeepTry"(i64, ptr) nounwind
@arr = private global [3 x i64] [i64 10, i64 20, i64 30], align 8
define void @"mk.std.task.Start"(ptr %sp) noreturn nounwind {
  %ok = call i64 @"mk.main.RunDeepTry"(i64 0, ptr @arr)
  %c1 = icmp eq i64 %ok, 0
  br i1 %c1, label %errp, label %fail
errp:
  %er = call i64 @"mk.main.RunDeepTry"(i64 1, ptr @arr)
  %c2 = icmp eq i64 %er, 101
  br i1 %c2, label %pass, label %fail
pass:
  call void @h_exit(i32 0)
  unreachable
fail:
  call void @h_exit(i32 1)
  unreachable
}
`
				sup := clangC(t, target, dir, "sup", supportLL(t, target), "-O2")
				mkObj := clangC(t, target, dir, "mk", ll, opt)
				hObj := clangC(t, target, dir, "h", harness, "-O0")
				exe := linkExe(t, target, dir, []string{sup, mkObj, hObj}, linkOpts{kernel: kernel, release: prof == types.Release})
				if _, code := runExe(t, target, exe, ""); code != 0 {
					t.Fatalf("deep try chain execution failed: exit %d", code)
				}
			})
		}
	}
}

func buildDeepTryUnit(e *testEnv) *Unit {
	errItem, errSet, errSetT, _, _, _ := makeErrTypes(e)
	retStr := e.tt.ReturnType(types.Str, errSet)
	slU64 := e.tt.Slice(types.U64)
	retSl := e.tt.ReturnType(slU64, errSet)
	arrU64 := e.tt.Array(types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, 3), Type: types.Int}, types.U64)

	var bodies []*mir.Body
	leafStr := e.fn("LeafStr", []types.TypeID{types.I64}, types.Str, errSet)
	{
		f := e.body(leafStr)
		sp := f.at(1, 1)
		c := f.local(types.Bool)
		f.assign(place(c), bin(mir.Eq, mir.Copy(place(1)), mir.Imm(types.I64, 0)), sp)
		bOk, bErr := f.newBlock(), f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(c)), Cases: f.b.AddCases(mir.SwitchCase{Value: 1, Target: bOk}), Default: bErr, Span: sp})
		f.cur = bOk
		s := f.local(types.Str)
		f.assign(place(s), use(strConst(e, "deep-ok")), sp)
		f.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggOk, Ops: f.b.AddOperands(mir.Move(place(s))), Type: retStr}, sp)
		f.ret(sp)
		f.cur = bErr
		ev := f.local(errSetT)
		f.assign(place(ev), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggError, Item: errItem, Type: errSetT}, sp)
		f.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggErr, Ops: f.b.AddOperands(mir.Move(place(ev))), Type: retStr}, sp)
		f.term(mir.Terminator{Kind: mir.TermReturn, Exit: mir.ExitFail, NewError: true, Span: sp})
		bodies = append(bodies, f.b)
	}

	leafSl := e.fn("LeafSl", []types.TypeID{e.tt.Ref(arrU64), types.I64}, slU64, errSet)
	{
		f := e.body(leafSl)
		sp := f.at(2, 1)
		c := f.local(types.Bool)
		f.assign(place(c), bin(mir.Eq, mir.Copy(place(2)), mir.Imm(types.I64, 0)), sp)
		bOk, bErr := f.newBlock(), f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(c)), Cases: f.b.AddCases(mir.SwitchCase{Value: 1, Target: bOk}), Default: bErr, Span: sp})
		f.cur = bOk
		sl := f.local(slU64)
		f.assign(place(sl), mir.Rvalue{Kind: mir.RvSlice, Borrow: mir.Shared, Place: f.b.Place(1, mir.Projection{Kind: mir.ProjDeref, Type: arrU64})}, sp)
		f.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggOk, Ops: f.b.AddOperands(mir.Move(place(sl))), Type: retSl}, sp)
		f.ret(sp)
		f.cur = bErr
		ev := f.local(errSetT)
		f.assign(place(ev), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggError, Item: errItem, Type: errSetT}, sp)
		f.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggErr, Ops: f.b.AddOperands(mir.Move(place(ev))), Type: retSl}, sp)
		f.term(mir.Terminator{Kind: mir.TermReturn, Exit: mir.ExitFail, NewError: true, Span: sp})
		bodies = append(bodies, f.b)
	}

	curStr, curSl := leafStr, leafSl
	for level := 1; level <= 5; level++ {
		id1 := e.fn(fmt.Sprintf("TryStr%d", level), []types.TypeID{types.I64}, types.Str, errSet)
		f1 := e.body(id1)
		sp := f1.at(3, uint32(level))
		out1 := f1.local(types.Str)
		ev1 := f1.local(errSetT)
		bE1, bO1 := f1.newBlock(), f1.newBlock()
		f1.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Callee: direct(curStr),
			Args: f1.b.AddArgs(mir.Arg{Operand: mir.Copy(place(1))}), Dest: place(out1), Target: bO1,
			HasErr: true, Err: mir.ErrorEdge{Kind: mir.EdgeTry, Block: bE1, Error: ev1}, Span: sp})
		f1.cur = bE1
		f1.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggErr, Ops: f1.b.AddOperands(mir.Move(place(ev1))), Type: retStr}, sp)
		f1.term(mir.Terminator{Kind: mir.TermReturn, Exit: mir.ExitTry, Span: sp})
		f1.cur = bO1
		f1.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggOk, Ops: f1.b.AddOperands(mir.Move(place(out1))), Type: retStr}, sp)
		f1.ret(sp)
		bodies = append(bodies, f1.b)
		curStr = id1

		id2 := e.fn(fmt.Sprintf("TrySl%d", level), []types.TypeID{e.tt.Ref(arrU64), types.I64}, slU64, errSet)
		f2 := e.body(id2)
		sp2 := f2.at(4, uint32(level))
		out2 := f2.local(slU64)
		ev2 := f2.local(errSetT)
		bE2, bO2 := f2.newBlock(), f2.newBlock()
		f2.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Callee: direct(curSl),
			Args: f2.b.AddArgs(mir.Arg{Operand: mir.Copy(place(1))}, mir.Arg{Operand: mir.Copy(place(2))}), Dest: place(out2), Target: bO2,
			HasErr: true, Err: mir.ErrorEdge{Kind: mir.EdgeTry, Block: bE2, Error: ev2}, Span: sp2})
		f2.cur = bE2
		f2.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggErr, Ops: f2.b.AddOperands(mir.Move(place(ev2))), Type: retSl}, sp2)
		f2.term(mir.Terminator{Kind: mir.TermReturn, Exit: mir.ExitTry, Span: sp2})
		f2.cur = bO2
		f2.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggOk, Ops: f2.b.AddOperands(mir.Move(place(out2))), Type: retSl}, sp2)
		f2.ret(sp2)
		bodies = append(bodies, f2.b)
		curSl = id2
	}

	drv := e.fn("RunDeepTry", []types.TypeID{types.I64, e.tt.Ref(arrU64)}, types.I64, 0)
	e.items.Get(drv).Decl.(*types.FuncDecl).Sig.Extern = true
	df := e.body(drv)
	{
		sp := df.at(5, 1)
		outS := df.local(types.Str)
		evS := df.local(errSetT)
		bSOk, bSErr := df.newBlock(), df.newBlock()
		df.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Callee: direct(curStr),
			Args: df.b.AddArgs(mir.Arg{Operand: mir.Copy(place(1))}), Dest: place(outS), Target: bSOk,
			HasErr: true, Err: mir.ErrorEdge{Kind: mir.EdgeElse, Block: bSErr, Error: evS}, Span: sp})
		df.cur = bSErr
		df.assign(place(0), use(mir.Imm(types.I64, 101)), sp)
		df.ret(sp)
		df.cur = bSOk
		outSl := df.local(slU64)
		evSl := df.local(errSetT)
		bSlOk := df.newBlock()
		df.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Callee: direct(curSl),
			Args: df.b.AddArgs(mir.Arg{Operand: mir.Copy(place(2))}, mir.Arg{Operand: mir.Copy(place(1))}), Dest: place(outSl), Target: bSlOk,
			HasErr: true, Err: mir.ErrorEdge{Kind: mir.EdgeElse, Block: bSErr, Error: evSl}, Span: sp})
		df.cur = bSlOk
		l1 := df.local(types.Int)
		l2 := df.local(types.Int)
		df.assign(place(l1), mir.Rvalue{Kind: mir.RvLen, Place: place(outS)}, sp)
		df.assign(place(l2), mir.Rvalue{Kind: mir.RvLen, Place: place(outSl)}, sp)
		sum := df.local(types.Int)
		df.assign(place(sum), bin(mir.AddWrap, mir.Copy(place(l1)), mir.Copy(place(l2))), sp)
		ext := df.local(types.I64)
		df.assign(place(ext), mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastLossless, A: mir.Copy(place(sum)), Type: types.I64}, sp)
		df.assign(place(0), bin(mir.SubWrap, mir.Copy(place(ext)), mir.Imm(types.I64, 10)), sp)
		df.ret(sp)
	}
	bodies = append(bodies, df.b)
	return unitOf(e, bodies)
}

func TestPnone3Module32OpcodeAndMixedUseAudit(t *testing.T) {
	t.Parallel()
	// 3-module 32-opcode threaded VM passing []u8 + mut []u64 + 6, 7 or 8 scalar regs
	// across `become` on Win64 & Linux, PLUS mixed use where module `vm` ALSO calls an element
	// of the handler table via normal non-become CallValue!
	for _, nScalars := range []int{6, 7, 8} {
		t.Run(fmt.Sprintf("scalars=%d", nScalars), func(t *testing.T) {
			e := newTestEnv()
			codeSl := e.tt.Slice(types.U8)
			memSl := e.tt.MutSlice(types.U64)
			params := []types.TypeID{codeSl, memSl}
			fnParams := []types.FnParam{{Type: codeSl}, {Type: memSl}}
			for i := 0; i < nScalars; i++ {
				params = append(params, types.I64)
				fnParams = append(fnParams, types.FnParam{Type: types.I64})
			}
			fnT := e.tt.Fn(types.FnType{Params: fnParams, Result: types.I64})

			var opItems [32]types.ItemID
			for op := 0; op < 32; op++ {
				mod := "ops0"
				if op >= 16 {
					mod = "ops1"
				}
				opItems[op] = e.fnIn(mod, "", fmt.Sprintf("Op%02d", op), params, types.I64, false)
				e.items.Get(opItems[op]).Exported = true
			}
			tabItem, tabT := makeExportedTableIn(e, "ops0", true, false, "Handlers", fnT, opItems[:]...)

			var bodies []*mir.Body
			var pack0, pack1, pack2 []int
			for op := 0; op < 32; op++ {
				f := e.body(opItems[op])
				sp := f.at(10, uint32(op+1))
				// p1=code, p2=mem, p3=ip, p4=acc, p5..=extra scalars.
				// Halt when ip >= 32 (return acc + p_last); else accumulate, write mem[0], become Handlers[code[ip]](...).
				cond := f.local(types.Bool)
				f.assign(place(cond), bin(mir.Ge, mir.Copy(place(3)), mir.Imm(types.I64, 32)), sp)
				doneB, stepB := f.newBlock(), f.newBlock()
				f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(cond)),
					Cases: f.b.AddCases(mir.SwitchCase{Value: 1, Target: doneB}), Default: stepB, Span: sp})

				f.cur = doneB
				lastP := mir.LocalID(2 + nScalars)
				sumDone := f.local(types.I64)
				f.assign(place(sumDone), bin(mir.AddWrap, mir.Copy(place(4)), mir.Copy(place(lastP))), sp)
				f.assign(place(0), use(mir.Copy(place(sumDone))), sp)
				f.ret(sp)

				f.cur = stepB
				nextIP := f.local(types.I64)
				f.assign(place(nextIP), bin(mir.AddWrap, mir.Copy(place(3)), mir.Imm(types.I64, 1)), sp)
				opB := f.local(types.U8)
				idxU := f.local(types.Int)
				f.assign(place(idxU), use(mir.Copy(place(3))), sp)
				f.assign(place(opB), use(mir.Copy(f.b.Place(1, mir.Projection{Kind: mir.ProjIndex, A: uint32(idxU), Type: types.U8}))), sp)
				op64 := f.local(types.Int)
				f.assign(place(op64), mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastLossless, A: mir.Copy(place(opB)), Type: types.Int}, sp)
				newAcc := f.local(types.I64)
				f.assign(place(newAcc), bin(mir.AddWrap, mir.Copy(place(4)), mir.Imm(types.I64, uint64(op+1))), sp)
				zeroIdx := f.local(types.Int)
				f.assign(place(zeroIdx), use(mir.Imm(types.Int, 0)), sp)
				memEl := f.b.Place(2, mir.Projection{Kind: mir.ProjIndex, A: uint32(zeroIdx), Type: types.U64})
				f.assign(memEl, bin(mir.AddWrap, mir.Copy(memEl), mir.Imm(types.U64, 1)), sp)

				tl := f.local(tabT)
				f.assign(place(tl), mir.Rvalue{Kind: mir.RvConstRef, Item: tabItem, Type: tabT}, sp)
				ipCall := f.b.Place(tl, mir.Projection{Kind: mir.ProjIndex, A: uint32(op64), Type: fnT})
				args := []mir.Arg{
					{Operand: mir.Copy(place(1))},
					{Operand: mir.Copy(place(2))},
					{Operand: mir.Copy(place(nextIP))},
					{Operand: mir.Copy(place(newAcc))},
				}
				for k := 2; k < nScalars; k++ {
					args = append(args, mir.Arg{Operand: mir.Copy(place(mir.LocalID(3 + k)))})
				}
				f.term(mir.Terminator{Kind: mir.TermTailCall, Callee: mir.Callee{Kind: mir.CallValue, Value: mir.Copy(ipCall)},
					Args: f.b.AddArgs(args...), Dest: place(0), Spawn: mir.NoLocal, Span: sp})

				fi := len(bodies)
				bodies = append(bodies, f.b)
				if op < 16 {
					pack0 = append(pack0, fi)
				} else {
					pack1 = append(pack1, fi)
				}
			}

			// Module `vm`: RunMixed builds code=[0..31], mem=[0], calls Handlers[0](...) via NORMAL TermCall!
			arr32 := e.tt.Array(types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, 32), Type: types.Int}, types.U8)
			arr1u64 := e.tt.Array(types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, 1), Type: types.Int}, types.U64)
			runMixed := e.fnIn("vm", "", "RunMixed", nil, types.I64, false)
			e.items.Get(runMixed).Decl.(*types.FuncDecl).Sig.Extern = true
			rf := e.body(runMixed)
			{
				sp := rf.at(99, 1)
				bc := rf.local(arr32)
				var bcOps []mir.Operand
				for i := 0; i < 32; i++ {
					bcOps = append(bcOps, mir.Imm(types.U8, uint64((i+1)%32)))
				}
				rf.assign(place(bc), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggArray, Ops: rf.b.AddOperands(bcOps...), Type: arr32}, sp)
				csl := rf.local(codeSl)
				rf.assign(place(csl), mir.Rvalue{Kind: mir.RvSlice, Borrow: mir.Shared, Place: place(bc)}, sp)
				mem := rf.local(arr1u64)
				rf.assign(place(mem), mir.Rvalue{Kind: mir.RvRepeat, A: mir.Imm(types.U64, 0), Len: types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, 1)}, Type: arr1u64}, sp)
				msl := rf.local(memSl)
				rf.assign(place(msl), mir.Rvalue{Kind: mir.RvSlice, Borrow: mir.Exclusive, Place: place(mem)}, sp)

				// Mixed use: read Handlers[0] in module `vm` via normal non-become TermCall!
				tl := rf.local(tabT)
				rf.assign(place(tl), mir.Rvalue{Kind: mir.RvConstRef, Item: tabItem, Type: tabT}, sp)
				fnLoc := rf.local(fnT)
				rf.assign(place(fnLoc), use(mir.Copy(rf.b.Place(tl, mir.Projection{Kind: mir.ProjIndex, A: 0, Type: fnT}))), sp)

				outV := rf.local(types.I64)
				callArgs := []mir.Operand{mir.Copy(place(csl)), mir.Copy(place(msl)), mir.Imm(types.I64, 0), mir.Imm(types.I64, 0)}
				for k := 2; k < nScalars; k++ {
					callArgs = append(callArgs, mir.Imm(types.I64, uint64(k+1)))
				}
				rf.callTo(mir.Callee{Kind: mir.CallValue, Value: mir.Copy(place(fnLoc))}, place(outV), mir.NoLocal, sp, callArgs...)

				// Sum of 32 op steps (op=0 + op=1..31 -> ops 0..31 -> sum(1..32) = 528) + lastScalar(nScalars)
				// + mem[0] (incremented 32 times = 32)
				wantAcc := int64(528 + nScalars)
				m0 := rf.b.Place(mem, mir.Projection{Kind: mir.ProjField, A: 0, Type: types.U64})
				m0i := rf.local(types.I64)
				rf.assign(place(m0i), mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastTrunc, A: mir.Copy(m0), Type: types.I64}, sp)
				tot := rf.local(types.I64)
				rf.assign(place(tot), bin(mir.AddWrap, mir.Copy(place(outV)), mir.Copy(place(m0i))), sp)
				rf.assign(place(0), bin(mir.SubWrap, mir.Copy(place(tot)), mir.Imm(types.I64, uint64(wantAcc+32))), sp)
				rf.ret(sp)
			}
			pack2 = append(pack2, len(bodies))
			bodies = append(bodies, rf.b)

			u := unitOf(e, bodies)
			u.Packs = [][]int{pack0, pack1, pack2}
			for p, members := range u.Packs {
				for _, fi := range members {
					u.Funcs[fi].Pack = p
					if fi < 32 {
						u.Funcs[fi].AddrTaken = true
					}
				}
			}

			for _, target := range runTargets {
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
					// 10 GP slots (scalars=6): both targets use preserve_nonecc + a $pnone
					// table. 11 (scalars=7): only Win64 does; System V caps at 10 slots
					// (r11 stays free for the stack probe). 12 (scalars=8) exceed both
					// caps. RunMixed stays C-ABI.
					hasTab := strings.Contains(ll0, "Handlers$pnone") && strings.Contains(ll1, "Handlers$pnone")
					anyTab := strings.Contains(ll0, "Handlers$pnone") || strings.Contains(ll1, "Handlers$pnone")
					if want := nScalars == 6 || nScalars == 7 && target.OS == types.OSWindows; hasTab != want || anyTab != want {
						t.Errorf("%s %d-slot $pnone companion table in packs 0 & 1: %t (any %t), want %t", target.Name, nScalars+4, hasTab, anyTab, want)
					}
					if strings.Contains(fnDefText(ll2, "mk.vm.RunMixed"), "$pnone") {
						t.Errorf("%s RunMixed must use original C-ABI table, not $pnone:\n%s", target.Name, fnDefText(ll2, "mk.vm.RunMixed"))
					}
					dir := t.TempDir()
					osIR, kernel := harnessOS(target)
					harness := osIR + `
declare i64 @"mk.vm.RunMixed"() nounwind
define void @"mk.std.task.Start"(ptr %sp) noreturn nounwind {
  %r = call i64 @"mk.vm.RunMixed"()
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
					o0 := clangC(t, target, dir, "p0", ll0, "-O2")
					o1 := clangC(t, target, dir, "p1", ll1, "-O2")
					o2 := clangC(t, target, dir, "p2", ll2, "-O2")
					ho := clangC(t, target, dir, "h", harness, "-O0")
					exe := linkExe(t, target, dir, []string{sup, o0, o1, o2, ho}, linkOpts{kernel: kernel, release: true})
					if _, code := runExe(t, target, exe, ""); code != 0 {
						t.Fatalf("3-module 32-opcode VM (%s scalars=%d) failed: exit %d", target.Name, nScalars, code)
					}
				})
			}
		})
	}
}
