// Why: fallible call splits and try error paths need static cold branch
// weights so hot fallthrough stays compact, and internal 17 to 24-byte
// GP-only aggregates (E![]T, E!mut []T, E!str, 3-scalar records) need
// 3-register return IR and assembly without stack temporaries or memcpy.
//
// What: TestColdErrorBranchWeightsAndTailPlacement,
// TestRet3InternalABIIRAndAsm, and TestRet3AndColdErrorRun.
//
// How: build MIR units for fallible calls, try switches, E![]T/E!str, and
// 3-scalar structs; verify LLVM IR (!prof, return types, zero sret/tmp
// alloca/memcpy), clang -O2 -S assembly block placement and registers across
// x86-64 and AArch64, and native execution at -O0 and -O2.

package codegen

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/pgo"
	"mk/internal/types"
)

func clangAsm(t *testing.T, target types.Target, dir, name, ll, opt string) string {
	t.Helper()
	bin := needLLVM(t)
	src := filepath.Join(dir, name+".ll")
	if err := os.WriteFile(src, []byte(ll), 0o644); err != nil {
		t.Fatal(err)
	}
	asm := filepath.Join(dir, name+".s")
	args := append([]string{tool(bin, "clang"), "--target=" + target.LLVMTriple, "-S"}, strings.Fields(opt)...)
	runTool(t, append(args, "-Wno-override-module", "-fverify-intermediate-code", "-o", asm, src)...)
	b, err := os.ReadFile(asm)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func ret3AsmFunc(asm, sym string) string {
	idx := strings.Index(asm, "\n\""+sym+"\":")
	if idx < 0 {
		idx = strings.Index(asm, "\n"+sym+":")
	}
	if idx < 0 {
		idx = strings.Index(asm, "\n_"+sym+":")
	}
	if idx < 0 {
		return ""
	}
	rest := asm[idx+1:]
	for _, endTok := range []string{"\t.seh_endproc", ".Lfunc_end", "\t.cfi_endproc"} {
		if end := strings.Index(rest, endTok); end > 0 {
			rest = rest[:end]
		}
	}
	return rest
}

func makeErrTypes(e *testEnv) (errItem types.ItemID, errSet types.ErrorSetID, errSetT types.TypeID, payItem types.ItemID, paySet types.ErrorSetID, paySetT types.TypeID) {
	errItem = e.errItem("Boom")
	errSet = e.tt.ErrorSet([]types.ErrorMember{{Item: errItem}})
	errSetT = e.tt.ErrorSetType(errSet)

	payItem = e.errItem("Coded", types.I32)
	paySet = e.tt.ErrorSet([]types.ErrorMember{{Item: payItem}})
	paySetT = e.tt.ErrorSetType(paySet)
	return
}

func buildRetErrUnionUnit(e *testEnv, addrTaken bool) (*Unit, map[string]types.TypeID) {
	errItem, errSet, errSetT, payItem, paySet, paySetT := makeErrTypes(e)

	sliceU8 := e.tt.Slice(types.U8)
	mutSliceI32 := e.tt.MutSlice(types.I32)
	arrU8 := e.tt.Array(types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, 4), Type: types.Int}, types.U8)
	arrI32 := e.tt.Array(types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, 4), Type: types.Int}, types.I32)
	refArrU8 := e.tt.Ref(arrU8)
	mutArrI32 := e.tt.Mut(arrI32)
	rec3I := e.structT("Rec3I", types.I64, types.I64, types.I64)
	rec3P := e.structT("Rec3P", e.tt.RawPtr(types.U8), types.I64, types.I64)
	s12 := e.structT("S12", types.I32, types.I32, types.I32)
	s16 := e.structT("S16", types.I64, types.I64)

	retMap := map[string]types.TypeID{
		"ErStr":   e.tt.ReturnType(types.Str, errSet),
		"ErSlice": e.tt.ReturnType(sliceU8, errSet),
		"ErMut":   e.tt.ReturnType(mutSliceI32, errSet),
		"ErPay":   e.tt.ReturnType(types.Str, paySet),
		"Rec3I":   rec3I,
		"Rec3P":   rec3P,
		"ErS12":   e.tt.ReturnType(s12, errSet),
		"ErS16":   e.tt.ReturnType(s16, errSet),
	}

	// Helpers returning E!T / 3-scalar structs based on flag parameter.
	mkStr := e.fn("MkStr", []types.TypeID{types.I64}, types.Str, errSet)
	fStr := e.body(mkStr)
	{
		sp := fStr.at(1, 1)
		flag := fStr.local(types.Bool)
		bOk, bErr := fStr.newBlock(), fStr.newBlock()
		fStr.assign(place(flag), bin(mir.Eq, mir.Copy(place(1)), mir.Imm(types.I64, 0)), sp)
		fStr.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(flag)),
			Cases: fStr.b.AddCases(mir.SwitchCase{Value: 1, Target: bOk}), Default: bErr, Span: sp})
		fStr.cur = bOk
		s := fStr.local(types.Str)
		fStr.assign(place(s), use(strConst(e, "hello-ret3")), sp)
		fStr.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggOk, Ops: fStr.b.AddOperands(mir.Move(place(s))), Type: retMap["ErStr"]}, sp)
		fStr.ret(sp)
		fStr.cur = bErr
		ev := fStr.local(errSetT)
		fStr.assign(place(ev), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggError, Item: errItem, Type: errSetT}, sp)
		fStr.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggErr, Ops: fStr.b.AddOperands(mir.Move(place(ev))), Type: retMap["ErStr"]}, sp)
		fStr.term(mir.Terminator{Kind: mir.TermReturn, Exit: mir.ExitFail, NewError: true, Span: sp})
	}

	mkSlice := e.fn("MkSlice", []types.TypeID{refArrU8, types.I64}, sliceU8, errSet)
	fSl := e.body(mkSlice)
	{
		sp := fSl.at(2, 1)
		flag := fSl.local(types.Bool)
		bOk, bErr := fSl.newBlock(), fSl.newBlock()
		fSl.assign(place(flag), bin(mir.Eq, mir.Copy(place(2)), mir.Imm(types.I64, 0)), sp)
		fSl.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(flag)),
			Cases: fSl.b.AddCases(mir.SwitchCase{Value: 1, Target: bOk}), Default: bErr, Span: sp})
		fSl.cur = bOk
		sl := fSl.local(sliceU8)
		ap := fSl.b.Place(1, mir.Projection{Kind: mir.ProjDeref, Type: arrU8})
		fSl.assign(place(sl), mir.Rvalue{Kind: mir.RvSlice, Place: ap, Borrow: mir.Shared}, sp)
		fSl.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggOk, Ops: fSl.b.AddOperands(mir.Move(place(sl))), Type: retMap["ErSlice"]}, sp)
		fSl.ret(sp)
		fSl.cur = bErr
		ev := fSl.local(errSetT)
		fSl.assign(place(ev), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggError, Item: errItem, Type: errSetT}, sp)
		fSl.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggErr, Ops: fSl.b.AddOperands(mir.Move(place(ev))), Type: retMap["ErSlice"]}, sp)
		fSl.term(mir.Terminator{Kind: mir.TermReturn, Exit: mir.ExitFail, NewError: true, Span: sp})
	}

	mkMut := e.fn("MkMutSlice", []types.TypeID{mutArrI32, types.I64}, mutSliceI32, errSet)
	fMut := e.body(mkMut)
	{
		sp := fMut.at(3, 1)
		flag := fMut.local(types.Bool)
		bOk, bErr := fMut.newBlock(), fMut.newBlock()
		fMut.assign(place(flag), bin(mir.Eq, mir.Copy(place(2)), mir.Imm(types.I64, 0)), sp)
		fMut.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(flag)),
			Cases: fMut.b.AddCases(mir.SwitchCase{Value: 1, Target: bOk}), Default: bErr, Span: sp})
		fMut.cur = bOk
		sl := fMut.local(mutSliceI32)
		ap := fMut.b.Place(1, mir.Projection{Kind: mir.ProjDeref, Type: arrI32})
		fMut.assign(place(sl), mir.Rvalue{Kind: mir.RvSlice, Place: ap, Borrow: mir.Exclusive}, sp)
		fMut.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggOk, Ops: fMut.b.AddOperands(mir.Move(place(sl))), Type: retMap["ErMut"]}, sp)
		fMut.ret(sp)
		fMut.cur = bErr
		ev := fMut.local(errSetT)
		fMut.assign(place(ev), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggError, Item: errItem, Type: errSetT}, sp)
		fMut.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggErr, Ops: fMut.b.AddOperands(mir.Move(place(ev))), Type: retMap["ErMut"]}, sp)
		fMut.term(mir.Terminator{Kind: mir.TermReturn, Exit: mir.ExitFail, NewError: true, Span: sp})
	}

	mkPay := e.fn("MkPayStr", []types.TypeID{types.I64}, types.Str, paySet)
	fPay := e.body(mkPay)
	{
		sp := fPay.at(4, 1)
		flag := fPay.local(types.Bool)
		bOk, bErr := fPay.newBlock(), fPay.newBlock()
		fPay.assign(place(flag), bin(mir.Eq, mir.Copy(place(1)), mir.Imm(types.I64, 0)), sp)
		fPay.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(flag)),
			Cases: fPay.b.AddCases(mir.SwitchCase{Value: 1, Target: bOk}), Default: bErr, Span: sp})
		fPay.cur = bOk
		s := fPay.local(types.Str)
		fPay.assign(place(s), use(strConst(e, "ok-pay")), sp)
		fPay.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggOk, Ops: fPay.b.AddOperands(mir.Move(place(s))), Type: retMap["ErPay"]}, sp)
		fPay.ret(sp)
		fPay.cur = bErr
		ev := fPay.local(paySetT)
		fPay.assign(place(ev), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggError, Item: payItem, Ops: fPay.b.AddOperands(mir.Imm(types.I32, 77)), Type: paySetT}, sp)
		fPay.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggErr, Ops: fPay.b.AddOperands(mir.Move(place(ev))), Type: retMap["ErPay"]}, sp)
		fPay.term(mir.Terminator{Kind: mir.TermReturn, Exit: mir.ExitFail, NewError: true, Span: sp})
	}

	mkRec3I := e.fn("MkRec3I", []types.TypeID{types.I64}, rec3I, 0)
	fRec3I := e.body(mkRec3I)
	{
		sp := fRec3I.at(5, 1)
		b := fRec3I.local(types.I64)
		c := fRec3I.local(types.I64)
		fRec3I.assign(place(b), bin(mir.AddWrap, mir.Copy(place(1)), mir.Imm(types.I64, 10)), sp)
		fRec3I.assign(place(c), bin(mir.AddWrap, mir.Copy(place(1)), mir.Imm(types.I64, 20)), sp)
		fRec3I.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(rec3I).Item,
			Ops: fRec3I.b.AddOperands(mir.Copy(place(1)), mir.Copy(place(b)), mir.Copy(place(c))), Type: rec3I}, sp)
		fRec3I.ret(sp)
	}

	mkRec3P := e.fn("MkRec3P", []types.TypeID{e.tt.RawPtr(types.U8), types.I64}, rec3P, 0)
	fRec3P := e.body(mkRec3P)
	{
		sp := fRec3P.at(6, 1)
		capv := fRec3P.local(types.I64)
		fRec3P.assign(place(capv), bin(mir.MulWrap, mir.Copy(place(2)), mir.Imm(types.I64, 2)), sp)
		fRec3P.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(rec3P).Item,
			Ops: fRec3P.b.AddOperands(mir.Copy(place(1)), mir.Copy(place(2)), mir.Copy(place(capv))), Type: rec3P}, sp)
		fRec3P.ret(sp)
	}

	mkS12 := e.fn("MkErrS12", []types.TypeID{types.I64}, s12, errSet)
	fS12 := e.body(mkS12)
	{
		sp := fS12.at(7, 1)
		flag := fS12.local(types.Bool)
		bOk, bErr := fS12.newBlock(), fS12.newBlock()
		fS12.assign(place(flag), bin(mir.Eq, mir.Copy(place(1)), mir.Imm(types.I64, 0)), sp)
		fS12.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(flag)),
			Cases: fS12.b.AddCases(mir.SwitchCase{Value: 1, Target: bOk}), Default: bErr, Span: sp})
		fS12.cur = bOk
		v := fS12.local(s12)
		fS12.assign(place(v), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(s12).Item,
			Ops: fS12.b.AddOperands(mir.Imm(types.I32, 11), mir.Imm(types.I32, 22), mir.Imm(types.I32, 33)), Type: s12}, sp)
		fS12.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggOk, Ops: fS12.b.AddOperands(mir.Move(place(v))), Type: retMap["ErS12"]}, sp)
		fS12.ret(sp)
		fS12.cur = bErr
		ev := fS12.local(errSetT)
		fS12.assign(place(ev), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggError, Item: errItem, Type: errSetT}, sp)
		fS12.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggErr, Ops: fS12.b.AddOperands(mir.Move(place(ev))), Type: retMap["ErS12"]}, sp)
		fS12.term(mir.Terminator{Kind: mir.TermReturn, Exit: mir.ExitFail, NewError: true, Span: sp})
	}

	mkS16 := e.fn("MkErrS16", []types.TypeID{types.I64}, s16, errSet)
	fS16 := e.body(mkS16)
	{
		sp := fS16.at(8, 1)
		v := fS16.local(s16)
		fS16.assign(place(v), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(s16).Item,
			Ops: fS16.b.AddOperands(mir.Copy(place(1)), mir.Imm(types.I64, 99)), Type: s16}, sp)
		fS16.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggOk, Ops: fS16.b.AddOperands(mir.Move(place(v))), Type: retMap["ErS16"]}, sp)
		fS16.ret(sp)
	}

	// Extern C ABI function returning Rec3I (must remain sret!).
	extRec3 := e.fn("ExtRec3I", []types.TypeID{types.I64}, rec3I, 0)
	e.items.Get(extRec3).Decl.(*types.FuncDecl).Sig.Extern = true
	extErrStr := e.fn("ExtErrStr", []types.TypeID{types.I64}, types.Str, errSet)
	e.items.Get(extErrStr).Decl.(*types.FuncDecl).Sig.Extern = true

	// Callers exercising finishCall with try and else edges, plus tryUnion on a local E!str.
	multiTry := e.fn("MultiTry", []types.TypeID{types.I64, types.I64}, types.Str, errSet)
	fMulti := e.body(multiTry)
	{
		sp := fMulti.at(9, 1)
		s1 := fMulti.local(types.Str)
		s2 := fMulti.local(types.Str)
		ev1 := fMulti.local(errSetT)
		ev2 := fMulti.local(errSetT)
		bErr1, bMid, bErr2, bDone := fMulti.newBlock(), fMulti.newBlock(), fMulti.newBlock(), fMulti.newBlock()
		fMulti.term(mir.Terminator{Kind: mir.TermCall, Span: sp,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: mkStr}},
			Args:   fMulti.b.AddArgs(mir.Arg{Operand: mir.Copy(place(1)), Mode: mir.ArgCopy}),
			Dest:   place(s1), Target: bMid,
			HasErr: true, Err: mir.ErrorEdge{Kind: mir.EdgeTry, Block: bErr1, Error: ev1}, Spawn: mir.NoLocal})
		fMulti.cur = bErr1
		fMulti.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggErr, Ops: fMulti.b.AddOperands(mir.Move(place(ev1))), Type: retMap["ErStr"]}, sp)
		fMulti.term(mir.Terminator{Kind: mir.TermReturn, Exit: mir.ExitTry, Span: sp})
		fMulti.cur = bMid
		fMulti.term(mir.Terminator{Kind: mir.TermCall, Span: sp,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: mkStr}},
			Args:   fMulti.b.AddArgs(mir.Arg{Operand: mir.Copy(place(2)), Mode: mir.ArgCopy}),
			Dest:   place(s2), Target: bDone,
			HasErr: true, Err: mir.ErrorEdge{Kind: mir.EdgeTry, Block: bErr2, Error: ev2}, Spawn: mir.NoLocal})
		fMulti.cur = bErr2
		fMulti.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggErr, Ops: fMulti.b.AddOperands(mir.Move(place(ev2))), Type: retMap["ErStr"]}, sp)
		fMulti.term(mir.Terminator{Kind: mir.TermReturn, Exit: mir.ExitTry, Span: sp})
		fMulti.cur = bDone
		fMulti.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggOk, Ops: fMulti.b.AddOperands(mir.Move(place(s2))), Type: retMap["ErStr"]}, sp)
		fMulti.ret(sp)
	}

	tryUnion := e.fn("TryUnionLocal", []types.TypeID{retMap["ErStr"]}, types.Str, errSet)
	fTryU := e.body(tryUnion)
	{
		sp := fTryU.at(10, 1)
		dv := fTryU.local(types.U64)
		bOk, bErr := fTryU.newBlock(), fTryU.newBlock()
		fTryU.assign(place(dv), mir.Rvalue{Kind: mir.RvDiscriminant, Place: place(1)}, sp)
		fTryU.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(dv)),
			Cases: fTryU.b.AddCases(mir.SwitchCase{Value: 0, Target: bOk}), Default: bErr, Span: sp})
		fTryU.cur = bOk
		okP := fTryU.b.Place(1, mir.Projection{Kind: mir.ProjDowncast, Sel: mir.SelOk, Type: retMap["ErStr"]},
			mir.Projection{Kind: mir.ProjField, A: 0, Type: types.Str})
		s := fTryU.local(types.Str)
		fTryU.assign(place(s), use(mir.Copy(okP)), sp)
		fTryU.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggOk, Ops: fTryU.b.AddOperands(mir.Move(place(s))), Type: retMap["ErStr"]}, sp)
		fTryU.ret(sp)
		fTryU.cur = bErr
		errP := fTryU.b.Place(1, mir.Projection{Kind: mir.ProjDowncast, Sel: mir.SelErr, Type: errSetT})
		ev := fTryU.local(errSetT)
		fTryU.assign(place(ev), use(mir.Copy(errP)), sp)
		fTryU.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggErr, Ops: fTryU.b.AddOperands(mir.Move(place(ev))), Type: retMap["ErStr"]}, sp)
		fTryU.term(mir.Terminator{Kind: mir.TermReturn, Exit: mir.ExitTry, Span: sp})
	}

	// Exported C-callable driver function exercising all internal returns and extern sret calls.
	runCheck := e.fn("RunCheck", []types.TypeID{types.I64, mutArrI32, refArrU8, e.tt.RawPtr(types.U8)}, types.I64, 0)
	e.items.Get(runCheck).Decl.(*types.FuncDecl).Sig.Extern = true

	fChk := e.body(runCheck)
	{
		sp := fChk.at(11, 1)
		flag := place(1)
		mutArr := place(2)
		refArr := place(3)
		u8p := place(4)

		// Call MkStr, MkSlice, MkMutSlice, MkPayStr, MkRec3I, MkRec3P, MkErrS12, MkErrS16, MultiTry, TryUnionLocal.
		// Build a comprehensive check returning 0 when all checks succeed, or a unique non-zero code on mismatch.
		s1 := fChk.local(types.Str)
		e1 := fChk.local(errSetT)
		bStrErr, bStrOk := fChk.newBlock(), fChk.newBlock()
		fChk.term(mir.Terminator{Kind: mir.TermCall, Span: sp,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: mkStr}},
			Args:   fChk.b.AddArgs(mir.Arg{Operand: mir.Copy(flag), Mode: mir.ArgCopy}),
			Dest:   place(s1), Target: bStrOk,
			HasErr: true, Err: mir.ErrorEdge{Kind: mir.EdgeElse, Block: bStrErr, Error: e1}, Spawn: mir.NoLocal})

		// bStrErr: verify error code is non-zero when flag != 0, then return 101 (expected err signal for flag=1).
		fChk.cur = bStrErr
		ed1 := fChk.local(types.U64)
		bErrPay, bFail := fChk.newBlock(), fChk.newBlock()
		fChk.assign(place(ed1), mir.Rvalue{Kind: mir.RvDiscriminant, Place: place(e1)}, sp)
		cond1 := fChk.local(types.Bool)
		fChk.assign(place(cond1), bin(mir.Eq, mir.Copy(place(ed1)), mir.Imm(types.U64, 0)), sp)
		fChk.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(cond1)),
			Cases: fChk.b.AddCases(mir.SwitchCase{Value: 1, Target: bFail}), Default: bErrPay, Span: sp})

		// Check MkPayStr error path returns payload 77.
		fChk.cur = bErrPay
		psErrOut := fChk.local(types.Str)
		pe := fChk.local(paySetT)
		bPayErr, bPayFail := fChk.newBlock(), fChk.newBlock()
		fChk.term(mir.Terminator{Kind: mir.TermCall, Span: sp,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: mkPay}},
			Args:   fChk.b.AddArgs(mir.Arg{Operand: mir.Imm(types.I64, 1), Mode: mir.ArgCopy}),
			Dest:   place(psErrOut), Target: bPayFail,
			HasErr: true, Err: mir.ErrorEdge{Kind: mir.EdgeElse, Block: bPayErr, Error: pe}, Spawn: mir.NoLocal})
		fChk.cur = bPayErr
		payF := fChk.b.Place(pe, mir.Projection{Kind: mir.ProjDowncast, Sel: mir.SelCase, A: uint32(payItem), Type: paySetT},
			mir.Projection{Kind: mir.ProjField, A: 0, Type: types.I32})
		pc := fChk.local(types.Bool)
		bPayOk := fChk.newBlock()
		fChk.assign(place(pc), bin(mir.Eq, mir.Copy(payF), mir.Imm(types.I32, 77)), sp)
		fChk.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(pc)),
			Cases: fChk.b.AddCases(mir.SwitchCase{Value: 1, Target: bPayOk}), Default: bPayFail, Span: sp})
		fChk.cur = bPayOk
		fChk.assign(place(0), use(mir.Imm(types.I64, 77)), sp)
		fChk.ret(sp)
		fChk.cur = bPayFail
		fChk.assign(place(0), use(mir.Imm(types.I64, 901)), sp)
		fChk.ret(sp)

		// bStrOk: check len(s1) == 10 ("hello-ret3"), then test slice, mut slice, pay ok, Rec3I, Rec3P, S12, S16, MultiTry, TryUnionLocal.
		fChk.cur = bStrOk
		ln1 := fChk.local(types.Int)
		fChk.assign(place(ln1), mir.Rvalue{Kind: mir.RvLen, Place: place(s1)}, sp)
		ok1 := fChk.local(types.Bool)
		bNext2 := fChk.newBlock()
		fChk.assign(place(ok1), bin(mir.Eq, mir.Copy(place(ln1)), mir.Imm(types.Int, 10)), sp)
		fChk.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(ok1)),
			Cases: fChk.b.AddCases(mir.SwitchCase{Value: 1, Target: bNext2}), Default: bFail, Span: sp})

		// MkSlice
		fChk.cur = bNext2
		sl1 := fChk.local(sliceU8)
		esl := fChk.local(errSetT)
		bNext3 := fChk.newBlock()
		fChk.term(mir.Terminator{Kind: mir.TermCall, Span: sp,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: mkSlice}},
			Args:   fChk.b.AddArgs(mir.Arg{Operand: mir.Copy(refArr), Mode: mir.ArgCopy}, mir.Arg{Operand: mir.Imm(types.I64, 0), Mode: mir.ArgCopy}),
			Dest:   place(sl1), Target: bNext3,
			HasErr: true, Err: mir.ErrorEdge{Kind: mir.EdgeElse, Block: bFail, Error: esl}, Spawn: mir.NoLocal})

		fChk.cur = bNext3
		ln2 := fChk.local(types.Int)
		fChk.assign(place(ln2), mir.Rvalue{Kind: mir.RvLen, Place: place(sl1)}, sp)
		elem1 := fChk.local(types.U8)
		fChk.assign(place(elem1), use(mir.Copy(fChk.b.Place(sl1, mir.Projection{Kind: mir.ProjIndex, A: uint32(fChk.localImm(types.Int, 1, sp)), Type: types.U8}))), sp)
		ok2 := fChk.local(types.Bool)
		bNext4 := fChk.newBlock()
		fChk.assign(place(ok2), bin(mir.BitAnd,
			mir.Copy(fChk.localBin(types.Bool, mir.Eq, mir.Copy(place(ln2)), mir.Imm(types.Int, 4), sp)),
			mir.Copy(fChk.localBin(types.Bool, mir.Eq, mir.Copy(place(elem1)), mir.Imm(types.U8, 'e'), sp))), sp)
		fChk.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(ok2)),
			Cases: fChk.b.AddCases(mir.SwitchCase{Value: 1, Target: bNext4}), Default: bFail, Span: sp})

		// MkMutSlice
		fChk.cur = bNext4
		ms1 := fChk.local(mutSliceI32)
		ems := fChk.local(errSetT)
		bNext5 := fChk.newBlock()
		fChk.term(mir.Terminator{Kind: mir.TermCall, Span: sp,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: mkMut}},
			Args:   fChk.b.AddArgs(mir.Arg{Operand: mir.Move(mutArr), Mode: mir.ArgMove}, mir.Arg{Operand: mir.Imm(types.I64, 0), Mode: mir.ArgCopy}),
			Dest:   place(ms1), Target: bNext5,
			HasErr: true, Err: mir.ErrorEdge{Kind: mir.EdgeElse, Block: bFail, Error: ems}, Spawn: mir.NoLocal})

		fChk.cur = bNext5
		mln := fChk.local(types.Int)
		fChk.assign(place(mln), mir.Rvalue{Kind: mir.RvLen, Place: place(ms1)}, sp)
		bNext6 := fChk.newBlock()
		fChk.term(mir.Terminator{Kind: mir.TermSwitch,
			On:    mir.Copy(fChk.localBin(types.Bool, mir.Eq, mir.Copy(place(mln)), mir.Imm(types.Int, 4), sp)),
			Cases: fChk.b.AddCases(mir.SwitchCase{Value: 1, Target: bNext6}), Default: bFail, Span: sp})

		// MkPayStr ok path
		fChk.cur = bNext6
		ps1 := fChk.local(types.Str)
		epay := fChk.local(paySetT)
		bNext7 := fChk.newBlock()
		fChk.term(mir.Terminator{Kind: mir.TermCall, Span: sp,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: mkPay}},
			Args:   fChk.b.AddArgs(mir.Arg{Operand: mir.Imm(types.I64, 0), Mode: mir.ArgCopy}),
			Dest:   place(ps1), Target: bNext7,
			HasErr: true, Err: mir.ErrorEdge{Kind: mir.EdgeElse, Block: bFail, Error: epay}, Spawn: mir.NoLocal})

		fChk.cur = bNext7
		pln := fChk.local(types.Int)
		fChk.assign(place(pln), mir.Rvalue{Kind: mir.RvLen, Place: place(ps1)}, sp)
		bNext8 := fChk.newBlock()
		fChk.term(mir.Terminator{Kind: mir.TermSwitch,
			On:    mir.Copy(fChk.localBin(types.Bool, mir.Eq, mir.Copy(place(pln)), mir.Imm(types.Int, 6), sp)),
			Cases: fChk.b.AddCases(mir.SwitchCase{Value: 1, Target: bNext8}), Default: bFail, Span: sp})

		// MkRec3I & MkRec3P
		fChk.cur = bNext8
		r3i := fChk.local(rec3I)
		bNext9 := fChk.newBlock()
		fChk.term(mir.Terminator{Kind: mir.TermCall, Span: sp,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: mkRec3I}},
			Args:   fChk.b.AddArgs(mir.Arg{Operand: mir.Imm(types.I64, 5), Mode: mir.ArgCopy}),
			Dest:   place(r3i), Target: bNext9, Spawn: mir.NoLocal})

		fChk.cur = bNext9
		sum3 := fChk.localBin(types.I64, mir.AddWrap,
			mir.Copy(fChk.b.Place(r3i, mir.Projection{Kind: mir.ProjField, A: 0, Type: types.I64})),
			mir.Copy(fChk.b.Place(r3i, mir.Projection{Kind: mir.ProjField, A: 2, Type: types.I64})), sp)
		r3p := fChk.local(rec3P)
		bNext10 := fChk.newBlock()
		fChk.term(mir.Terminator{Kind: mir.TermCall, Span: sp,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: mkRec3P}},
			Args:   fChk.b.AddArgs(mir.Arg{Operand: mir.Copy(u8p), Mode: mir.ArgCopy}, mir.Arg{Operand: mir.Imm(types.I64, 7), Mode: mir.ArgCopy}),
			Dest:   place(r3p), Target: bNext10, Spawn: mir.NoLocal})

		fChk.cur = bNext10
		capVal := fChk.b.Place(r3p, mir.Projection{Kind: mir.ProjField, A: 2, Type: types.I64})
		total := fChk.localBin(types.I64, mir.AddWrap, mir.Copy(sum3), mir.Copy(capVal), sp)

		// MkErrS12 (off == 4, size == 12 partial-word fields!)
		vs12 := fChk.local(s12)
		es12 := fChk.local(errSetT)
		bNext11 := fChk.newBlock()
		fChk.term(mir.Terminator{Kind: mir.TermCall, Span: sp,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: mkS12}},
			Args:   fChk.b.AddArgs(mir.Arg{Operand: mir.Imm(types.I64, 0), Mode: mir.ArgCopy}),
			Dest:   place(vs12), Target: bNext11,
			HasErr: true, Err: mir.ErrorEdge{Kind: mir.EdgeElse, Block: bFail, Error: es12}, Spawn: mir.NoLocal})

		fChk.cur = bNext11
		f2v := fChk.b.Place(vs12, mir.Projection{Kind: mir.ProjField, A: 2, Type: types.I32})
		bNext12 := fChk.newBlock()
		fChk.term(mir.Terminator{Kind: mir.TermSwitch,
			On:    mir.Copy(fChk.localBin(types.Bool, mir.Eq, mir.Copy(f2v), mir.Imm(types.I32, 33), sp)),
			Cases: fChk.b.AddCases(mir.SwitchCase{Value: 1, Target: bNext12}), Default: bFail, Span: sp})

		// MkErrS16 + MultiTry
		fChk.cur = bNext12
		vs16 := fChk.local(s16)
		es16 := fChk.local(errSetT)
		bNext13 := fChk.newBlock()
		fChk.term(mir.Terminator{Kind: mir.TermCall, Span: sp,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: mkS16}},
			Args:   fChk.b.AddArgs(mir.Arg{Operand: mir.Imm(types.I64, 3), Mode: mir.ArgCopy}),
			Dest:   place(vs16), Target: bNext13,
			HasErr: true, Err: mir.ErrorEdge{Kind: mir.EdgeElse, Block: bFail, Error: es16}, Spawn: mir.NoLocal})

		fChk.cur = bNext13
		ms2 := fChk.local(types.Str)
		em2 := fChk.local(errSetT)
		bNext14 := fChk.newBlock()
		fChk.term(mir.Terminator{Kind: mir.TermCall, Span: sp,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: multiTry}},
			Args:   fChk.b.AddArgs(mir.Arg{Operand: mir.Imm(types.I64, 0), Mode: mir.ArgCopy}, mir.Arg{Operand: mir.Imm(types.I64, 0), Mode: mir.ArgCopy}),
			Dest:   place(ms2), Target: bNext14,
			HasErr: true, Err: mir.ErrorEdge{Kind: mir.EdgeElse, Block: bFail, Error: em2}, Spawn: mir.NoLocal})

		fChk.cur = bNext14
		mln2 := fChk.local(types.Int)
		fChk.assign(place(mln2), mir.Rvalue{Kind: mir.RvLen, Place: place(ms2)}, sp)
		// Also run TryUnionLocal on an AggOk value.
		inU := fChk.local(retMap["ErStr"])
		fChk.assign(place(inU), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggOk, Ops: fChk.b.AddOperands(mir.Move(place(ms2))), Type: retMap["ErStr"]}, sp)
		tuOut := fChk.local(types.Str)
		etu := fChk.local(errSetT)
		bNext15 := fChk.newBlock()
		fChk.term(mir.Terminator{Kind: mir.TermCall, Span: sp,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: tryUnion}},
			Args:   fChk.b.AddArgs(mir.Arg{Operand: mir.Move(place(inU)), Mode: mir.ArgMove}),
			Dest:   place(tuOut), Target: bNext15,
			HasErr: true, Err: mir.ErrorEdge{Kind: mir.EdgeElse, Block: bFail, Error: etu}, Spawn: mir.NoLocal})

		fChk.cur = bNext15
		tuln := fChk.local(types.Int)
		fChk.assign(place(tuln), mir.Rvalue{Kind: mir.RvLen, Place: place(tuOut)}, sp)
		tuln64 := fChk.local(types.I64)
		fChk.assign(place(tuln64), mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastLossless, A: mir.Copy(place(tuln)), Type: types.I64}, sp)
		// total = (5 + 25) + 14 = 44; tuln = 10 -> 54.
		res := fChk.localBin(types.I64, mir.AddWrap, mir.Copy(total), mir.Copy(place(tuln64)), sp)
		fChk.assign(place(0), use(mir.Copy(res)), sp)
		fChk.ret(sp)

		fChk.cur = bFail
		fChk.assign(place(0), use(mir.Imm(types.I64, 999)), sp)
		fChk.ret(sp)
	}

	// Non-runnable IR/asm functions testing extern sret preservation and non-inlined cold tail placement.
	extTap := e.fn("ExtTap", []types.TypeID{types.I64}, types.I64, 0)
	e.items.Get(extTap).Decl.(*types.FuncDecl).Sig.Extern = true

	directStep := e.fn("DirectStep", []types.TypeID{types.I64}, types.Str, errSet)
	fDS := e.body(directStep)
	{
		sp := fDS.at(12, 1)
		tapped := fDS.local(types.I64)
		bSw := fDS.newBlock()
		fDS.term(mir.Terminator{Kind: mir.TermCall, Span: sp,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: extTap}},
			Args:   fDS.b.AddArgs(mir.Arg{Operand: mir.Copy(place(1)), Mode: mir.ArgCopy}),
			Dest:   place(tapped), Target: bSw, Spawn: mir.NoLocal})
		fDS.cur = bSw
		flag := fDS.local(types.Bool)
		bOk, bErr := fDS.newBlock(), fDS.newBlock()
		fDS.assign(place(flag), bin(mir.Eq, mir.Copy(place(tapped)), mir.Imm(types.I64, 0)), sp)
		fDS.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(flag)),
			Cases: fDS.b.AddCases(mir.SwitchCase{Value: 1, Target: bOk}), Default: bErr, Span: sp})
		fDS.cur = bOk
		s := fDS.local(types.Str)
		fDS.assign(place(s), use(strConst(e, "step")), sp)
		fDS.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggOk, Ops: fDS.b.AddOperands(mir.Move(place(s))), Type: retMap["ErStr"]}, sp)
		fDS.ret(sp)
		fDS.cur = bErr
		ev := fDS.local(errSetT)
		fDS.assign(place(ev), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggError, Item: errItem, Type: errSetT}, sp)
		fDS.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggErr, Ops: fDS.b.AddOperands(mir.Move(place(ev))), Type: retMap["ErStr"]}, sp)
		fDS.term(mir.Terminator{Kind: mir.TermReturn, Exit: mir.ExitFail, NewError: true, Span: sp})
	}

	coldChain := e.fn("ColdChain", []types.TypeID{types.I64, types.I64}, types.Str, errSet)
	fCC := e.body(coldChain)
	{
		sp := fCC.at(13, 1)
		s1, s2 := fCC.local(types.Str), fCC.local(types.Str)
		ev1, ev2 := fCC.local(errSetT), fCC.local(errSetT)
		bErr1, bMid, bErr2, bDone := fCC.newBlock(), fCC.newBlock(), fCC.newBlock(), fCC.newBlock()
		fCC.term(mir.Terminator{Kind: mir.TermCall, Span: sp,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: directStep}},
			Args:   fCC.b.AddArgs(mir.Arg{Operand: mir.Copy(place(1)), Mode: mir.ArgCopy}),
			Dest:   place(s1), Target: bMid,
			HasErr: true, Err: mir.ErrorEdge{Kind: mir.EdgeTry, Block: bErr1, Error: ev1}, Spawn: mir.NoLocal})
		fCC.cur = bErr1
		fCC.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggErr, Ops: fCC.b.AddOperands(mir.Move(place(ev1))), Type: retMap["ErStr"]}, sp)
		fCC.term(mir.Terminator{Kind: mir.TermReturn, Exit: mir.ExitTry, Span: sp})
		fCC.cur = bMid
		fCC.term(mir.Terminator{Kind: mir.TermCall, Span: sp,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: directStep}},
			Args:   fCC.b.AddArgs(mir.Arg{Operand: mir.Copy(place(2)), Mode: mir.ArgCopy}),
			Dest:   place(s2), Target: bDone,
			HasErr: true, Err: mir.ErrorEdge{Kind: mir.EdgeTry, Block: bErr2, Error: ev2}, Spawn: mir.NoLocal})
		fCC.cur = bErr2
		fCC.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggErr, Ops: fCC.b.AddOperands(mir.Move(place(ev2))), Type: retMap["ErStr"]}, sp)
		fCC.term(mir.Terminator{Kind: mir.TermReturn, Exit: mir.ExitTry, Span: sp})
		fCC.cur = bDone
		fCC.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggOk, Ops: fCC.b.AddOperands(mir.Move(place(s2))), Type: retMap["ErStr"]}, sp)
		fCC.ret(sp)
	}

	checkNoTmp := e.fn("CheckDirectNoTmp", []types.TypeID{types.I64, mutArrI32, refArrU8, e.tt.RawPtr(types.U8)}, types.I64, 0)
	fNoTmp := e.body(checkNoTmp)
	{
		sp := fNoTmp.at(14, 1)
		s1 := fNoTmp.local(types.Str)
		e1 := fNoTmp.local(errSetT)
		sl1 := fNoTmp.local(sliceU8)
		esl := fNoTmp.local(errSetT)
		ms1 := fNoTmp.local(mutSliceI32)
		ems := fNoTmp.local(errSetT)
		ps1 := fNoTmp.local(types.Str)
		epay := fNoTmp.local(paySetT)
		b1, b2, b3, b4, bErr := fNoTmp.newBlock(), fNoTmp.newBlock(), fNoTmp.newBlock(), fNoTmp.newBlock(), fNoTmp.newBlock()
		fNoTmp.term(mir.Terminator{Kind: mir.TermCall, Span: sp,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: mkStr}},
			Args:   fNoTmp.b.AddArgs(mir.Arg{Operand: mir.Copy(place(1)), Mode: mir.ArgCopy}),
			Dest:   place(s1), Target: b1,
			HasErr: true, Err: mir.ErrorEdge{Kind: mir.EdgeElse, Block: bErr, Error: e1}, Spawn: mir.NoLocal})
		fNoTmp.cur = b1
		fNoTmp.term(mir.Terminator{Kind: mir.TermCall, Span: sp,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: mkSlice}},
			Args:   fNoTmp.b.AddArgs(mir.Arg{Operand: mir.Copy(place(3)), Mode: mir.ArgCopy}, mir.Arg{Operand: mir.Imm(types.I64, 0), Mode: mir.ArgCopy}),
			Dest:   place(sl1), Target: b2,
			HasErr: true, Err: mir.ErrorEdge{Kind: mir.EdgeElse, Block: bErr, Error: esl}, Spawn: mir.NoLocal})
		fNoTmp.cur = b2
		fNoTmp.term(mir.Terminator{Kind: mir.TermCall, Span: sp,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: mkMut}},
			Args:   fNoTmp.b.AddArgs(mir.Arg{Operand: mir.Move(place(2)), Mode: mir.ArgMove}, mir.Arg{Operand: mir.Imm(types.I64, 0), Mode: mir.ArgCopy}),
			Dest:   place(ms1), Target: b3,
			HasErr: true, Err: mir.ErrorEdge{Kind: mir.EdgeElse, Block: bErr, Error: ems}, Spawn: mir.NoLocal})
		fNoTmp.cur = b3
		fNoTmp.term(mir.Terminator{Kind: mir.TermCall, Span: sp,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: mkPay}},
			Args:   fNoTmp.b.AddArgs(mir.Arg{Operand: mir.Imm(types.I64, 0), Mode: mir.ArgCopy}),
			Dest:   place(ps1), Target: b4,
			HasErr: true, Err: mir.ErrorEdge{Kind: mir.EdgeElse, Block: bErr, Error: epay}, Spawn: mir.NoLocal})
		fNoTmp.cur = b4
		ln := fNoTmp.local(types.Int)
		fNoTmp.assign(place(ln), mir.Rvalue{Kind: mir.RvLen, Place: place(ps1)}, sp)
		fNoTmp.assign(place(0), mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastLossless, A: mir.Copy(place(ln)), Type: types.I64}, sp)
		fNoTmp.ret(sp)
		fNoTmp.cur = bErr
		fNoTmp.assign(place(0), use(mir.Imm(types.I64, 999)), sp)
		fNoTmp.ret(sp)
	}

	callsExt := e.fn("CallsExt", []types.TypeID{types.I64}, rec3I, 0)
	fCallsExt := e.body(callsExt)
	{
		sp := fCallsExt.at(12, 1)
		s := fCallsExt.local(types.Str)
		ev := fCallsExt.local(errSetT)
		bOk, bErr := fCallsExt.newBlock(), fCallsExt.newBlock()
		fCallsExt.term(mir.Terminator{Kind: mir.TermCall, Span: sp,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: extErrStr}},
			Args:   fCallsExt.b.AddArgs(mir.Arg{Operand: mir.Copy(place(1)), Mode: mir.ArgCopy}),
			Dest:   place(s), Target: bOk,
			HasErr: true, Err: mir.ErrorEdge{Kind: mir.EdgeElse, Block: bErr, Error: ev}, Spawn: mir.NoLocal})
		fCallsExt.cur = bErr
		bRet := fCallsExt.newBlock()
		fCallsExt.term(mir.Terminator{Kind: mir.TermCall, Span: sp,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: extRec3}},
			Args:   fCallsExt.b.AddArgs(mir.Arg{Operand: mir.Imm(types.I64, 1), Mode: mir.ArgCopy}),
			Dest:   place(0), Target: bRet, Spawn: mir.NoLocal})
		fCallsExt.cur = bOk
		fCallsExt.term(mir.Terminator{Kind: mir.TermCall, Span: sp,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: extRec3}},
			Args:   fCallsExt.b.AddArgs(mir.Arg{Operand: mir.Imm(types.I64, 2), Mode: mir.ArgCopy}),
			Dest:   place(0), Target: bRet, Spawn: mir.NoLocal})
		fCallsExt.cur = bRet
		fCallsExt.ret(sp)
	}

	bodies := []*mir.Body{
		fStr.b, fSl.b, fMut.b, fPay.b, fRec3I.b, fRec3P.b,
		fS12.b, fS16.b, fMulti.b, fTryU.b, fChk.b, fNoTmp.b,
		fDS.b, fCC.b, fCallsExt.b,
	}
	u := unitOf(e, bodies, extRec3, extErrStr, extTap)
	if addrTaken {
		u.Funcs[0].AddrTaken = true
	}
	return u, retMap
}

func (f *fnb) localImm(t types.TypeID, v uint64, sp mir.SpanID) mir.LocalID {
	l := f.local(t)
	f.assign(place(l), use(mir.Imm(t, v)), sp)
	return l
}

func (f *fnb) localBin(t types.TypeID, op mir.BinOp, a, b mir.Operand, sp mir.SpanID) mir.Place {
	l := f.local(t)
	f.assign(place(l), bin(op, a, b), sp)
	return place(l)
}

func TestColdErrorBranchWeightsAndTailPlacement(t *testing.T) {
	t.Parallel()
	for _, target := range []types.Target{types.X86_64Windows, types.X86_64Linux, types.Aarch64Linux, types.Aarch64Macos} {
		t.Run(target.Name, func(t *testing.T) {
			e := newTestEnv()
			u, _ := buildRetErrUnionUnit(e, false)
			ll := emit(t, e, u, target, types.Release)

			id2000 := mdID(ll, `!{!"branch_weights", i32 2000, i32 1}`)
			if id2000 == "" {
				t.Fatalf("missing !{!\"branch_weights\", i32 2000, i32 1} metadata in IR:\n%s", ll)
			}
			idSwitch := mdID(ll, `!{!"branch_weights", i32 1, i32 2000}`)
			if idSwitch == "" {
				t.Fatalf("missing !{!\"branch_weights\", i32 1, i32 2000} metadata for try switch in IR:\n%s", ll)
			}

			multi := fnText(ll, "mk.main.MultiTry")
			if strings.Count(multi, ", !prof "+id2000) != 2 {
				t.Fatalf("MultiTry: want 2 fallible call branches with !prof %s:\n%s", id2000, multi)
			}

			tryU := fnText(ll, "mk.main.TryUnionLocal")
			if !strings.Contains(tryU, ", !prof "+idSwitch) {
				t.Fatalf("TryUnionLocal: want switch with !prof %s:\n%s", idSwitch, tryU)
			}

			asm := clangAsm(t, target, t.TempDir(), "cold", ll, "-O2")
			mAsm := ret3AsmFunc(asm, "mk.main.ColdChain")
			if mAsm == "" {
				t.Fatalf("ColdChain missing from assembly:\n%s", asm)
			}
			// Verify hot fallthrough keeps the two DirectStep calls adjacent before cold error tail:
			// after the first DirectStep call and before the second DirectStep call there must be no return instruction.
			callTok := "callq\t"
			retTok := "\tretq"
			if target.Arch == types.ArchArm64 {
				callTok = "\tbl\t"
				retTok = "\tret"
			}
			firstCall := strings.Index(mAsm, callTok)
			secondCall := strings.Index(mAsm[firstCall+len(callTok):], callTok)
			if firstCall < 0 || secondCall < 0 {
				t.Fatalf("ColdChain asm did not keep two calls:\n%s", mAsm)
			}
			between := mAsm[firstCall : firstCall+len(callTok)+secondCall]
			if strings.Contains(between, retTok) {
				t.Fatalf("ColdChain placed return/error path between hot calls:\n%s", mAsm)
			}
		})
	}
}

func TestColdErrorPGOOverridesStaticWeights(t *testing.T) {
	t.Parallel()
	e := newTestEnv()
	u, _ := buildRetErrUnionUnit(e, false)
	for _, f := range u.Funcs {
		if f.Body != nil {
			if err := f.Body.Validate(&mir.Env{Types: e.tt}); err != nil {
				t.Fatalf("%s: %v", f.Symbol, err)
			}
		}
	}
	multiIdx := -1
	for i, f := range u.Funcs {
		if f.Symbol == "mk.main.MultiTry" {
			multiIdx = i
			break
		}
	}
	if multiIdx < 0 {
		t.Fatal("MultiTry not found")
	}
	// MultiTry entry=100; first call edges: ok=50, err=50 -> 50:50 overrides 2000:1.
	pl := planCounters(u.Funcs[multiIdx].Body)
	cnts := make([]uint64, pl.n)
	cnts[0] = 100
	base0 := int(pl.base[0])
	cnts[base0] = 50
	cnts[base0+1] = 50
	prof := &pgo.Profile{
		Records: []pgo.Record{{
			Key:      "mk.main.MultiTry",
			Checksum: pgoChecksum(u.Funcs[multiIdx].Body),
			Counts:   cnts,
		}},
	}
	var out strings.Builder
	if _, err := EmitPack(u, 0, e, Config{Target: types.X86_64Linux, Profile: types.Release, PGO: prof}, &out); err != nil {
		t.Fatal(err)
	}
	ll := out.String()
	id50 := mdID(ll, `!{!"branch_weights", i32 50, i32 50}`)
	if id50 == "" {
		t.Fatalf("expected PGO weights 50:50 in IR:\n%s", fnText(ll, "mk.main.MultiTry"))
	}
	if !strings.Contains(fnText(ll, "mk.main.MultiTry"), ", !prof "+id50) {
		t.Fatalf("MultiTry did not use PGO weights:\n%s", fnText(ll, "mk.main.MultiTry"))
	}
}

func TestRet3InternalABIIRAndAsm(t *testing.T) {
	t.Parallel()
	for _, target := range types.Targets() {
		t.Run(target.Name, func(t *testing.T) {
			e := newTestEnv()
			u, _ := buildRetErrUnionUnit(e, false)
			ll := emit(t, e, u, target, types.Release)

			internalFns := []string{
				"mk.main.MkStr",
				"mk.main.MkSlice",
				"mk.main.MkMutSlice",
				"mk.main.MkPayStr",
				"mk.main.MkRec3I",
				"mk.main.MkRec3P",
			}
			for _, sym := range internalFns {
				txt := fnText(ll, sym)
				if txt == "" {
					t.Fatalf("%s missing", sym)
				}
				head := txt[:strings.IndexByte(txt, '\n')]
				if strings.Contains(head, "sret(") {
					t.Errorf("%s uses sret:\n%s", sym, head)
				}
				if target.Arch == types.ArchArm64 {
					if !strings.Contains(head, "[3 x i64]") {
						t.Errorf("%s on %s does not return [3 x i64]:\n%s", sym, target.Name, head)
					}
				} else {
					if sym == "mk.main.MkRec3P" {
						if !strings.Contains(head, "{ ptr, i64, i64 }") {
							t.Errorf("%s on %s return = %s, want { ptr, i64, i64 }", sym, target.Name, head)
						}
					} else if sym == "mk.main.MkRec3I" || sym == "mk.main.MkPayStr" {
						if !strings.Contains(head, "{ i64, i64, i64 }") {
							t.Errorf("%s on %s return = %s, want { i64, i64, i64 }", sym, target.Name, head)
						}
					} else if !strings.Contains(head, "{ i32, i64, i64 }") {
						t.Errorf("%s on %s return = %s, want { i32, i64, i64 }", sym, target.Name, head)
					}
				}
			}

			// Callers unpacking Direct 3-register E!T and 3-scalar structs must not emit
			// 24-byte call-result stack temporaries or memcpy calls.
			noTmp := fnText(ll, "mk.main.CheckDirectNoTmp")
			if strings.Contains(noTmp, "llvm.memcpy") {
				t.Errorf("CheckDirectNoTmp emitted llvm.memcpy:\n%s", noTmp)
			}
			if strings.Contains(noTmp, "alloca [24 x i8]") {
				t.Errorf("CheckDirectNoTmp emitted 24-byte stack tmp alloca:\n%s", noTmp)
			}
			multiTxt := fnText(ll, "mk.main.MultiTry")
			if strings.Count(multiTxt, "alloca [24 x i8]") != 1 {
				t.Errorf("MultiTry has extra 24-byte stack tmp allocas (%d):\n%s",
					strings.Count(multiTxt, "alloca [24 x i8]"), multiTxt)
			}

			// Extern functions keep C ABI sret([24 x i8]).
			extTxt := fnText(ll, "mk.main.CallsExt")
			if !strings.Contains(extTxt, "@ExtRec3I(ptr sret([24 x i8])") || !strings.Contains(extTxt, "@ExtErrStr(ptr sret([24 x i8])") {
				t.Errorf("extern calls must stay sret:\n%s", extTxt)
			}
			if !strings.Contains(ll, "void @ExtRec3I(ptr sret([24 x i8])") ||
				!strings.Contains(ll, "void @ExtErrStr(ptr sret([24 x i8])") {
				t.Errorf("extern declarations must keep sret([24 x i8]):\n%s", ll)
			}

			// Assemble -O2 with clang and verify 3-register returns in asm.
			asm := clangAsm(t, target, t.TempDir(), "ret3", ll, "-O2")
			rec3Asm := ret3AsmFunc(asm, "mk.main.MkRec3I")
			if rec3Asm == "" {
				t.Fatalf("MkRec3I missing in asm:\n%s", asm)
			}
			if target.Arch == types.ArchX64 {
				// Return registers on x86-64: RAX/RDX/RCX.
				if !strings.Contains(rec3Asm, "rax") || !strings.Contains(rec3Asm, "rdx") || !strings.Contains(rec3Asm, "rcx") {
					t.Errorf("%s MkRec3I asm missing RAX/RDX/RCX:\n%s", target.Name, rec3Asm)
				}
			} else {
				// Return registers on AArch64: x0/x1/x2.
				if !strings.Contains(rec3Asm, "x0") || !strings.Contains(rec3Asm, "x1") || !strings.Contains(rec3Asm, "x2") {
					t.Errorf("%s MkRec3I asm missing x0/x1/x2:\n%s", target.Name, rec3Asm)
				}
			}

			// Address-taken callee falls back to C ABI sret!
			eAddr := newTestEnv()
			uAddr, _ := buildRetErrUnionUnit(eAddr, true)
			llAddr := emit(t, eAddr, uAddr, target, types.Release)
			mkStrAddr := fnText(llAddr, "mk.main.MkStr")
			headAddr := mkStrAddr[:strings.IndexByte(mkStrAddr, '\n')]
			if !strings.Contains(headAddr, "sret([24 x i8])") {
				t.Errorf("%s address-taken MkStr must keep C ABI sret:\n%s", target.Name, headAddr)
			}
		})
	}
}

func TestRet3AndColdErrorRun(t *testing.T) {
	t.Parallel()
	for _, target := range runTargets {
		for _, tc := range []struct {
			name string
			prof types.Profile
			opt  string
		}{
			{"O0", types.Dev, "-O0"},
			{"O2", types.Release, "-O2"},
		} {
			t.Run(target.Name+"-"+tc.name, func(t *testing.T) {
				e := newTestEnv()
				u, _ := buildRetErrUnionUnit(e, false)
				// Drop non-linkable IR/asm test helpers (fDS, fCC, CallsExt + bodiless externs).
				u.Funcs = u.Funcs[:len(u.Funcs)-6]
				u.Packs[0] = u.Packs[0][:len(u.Packs[0])-3]

				ll := emit(t, e, u, target, tc.prof)
				dir := t.TempDir()
				osIR, kernel := harnessOS(target)
				harness := osIR + fmt.Sprintf(`
declare i64 @"mk.main.RunCheck"(i64, ptr, ptr, ptr) nounwind

@buf_i32 = private global [4 x i32] [i32 10, i32 20, i32 30, i32 40], align 4
@buf_u8 = private global [4 x i8] c"test", align 1

define void @"mk.std.task.Start"(ptr %%sp) noreturn nounwind {
  %%ok = call i64 @"mk.main.RunCheck"(i64 0, ptr @buf_i32, ptr @buf_u8, ptr @buf_u8)
  %%c1 = icmp eq i64 %%ok, 54
  br i1 %%c1, label %%second, label %%fail
second:
  %%err = call i64 @"mk.main.RunCheck"(i64 1, ptr @buf_i32, ptr @buf_u8, ptr @buf_u8)
  %%c2 = icmp eq i64 %%err, 77
  br i1 %%c2, label %%pass, label %%fail
pass:
  call void @h_exit(i32 0)
  unreachable
fail:
  %%s1 = trunc i64 %%ok to i32
  call void @h_exit(i32 %%s1)
  unreachable
}
`)
				sup := clangC(t, target, dir, "support", supportLL(t, target), "-O2")
				mkObj := clangC(t, target, dir, "mk", ll, tc.opt)
				hObj := clangC(t, target, dir, "harness", harness, "-O0")
				exe := linkExe(t, target, dir, []string{sup, mkObj, hObj}, linkOpts{kernel: kernel, release: tc.prof == types.Release})
				if _, code := runExe(t, target, exe, ""); code != 0 {
					t.Fatalf("exit status %d, want 0", code)
				}
			})
		}
	}
}
