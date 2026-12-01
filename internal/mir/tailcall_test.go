// Why: `become` lowers to TermTailCall, which must match the caller exactly
// for codegen to emit a guaranteed tail call.
// What: TestTailCall, TestTailCallGenericCallee, TestTailCallFnValueReborrow,
// and TestValidateTailABI, over the validator, tail-ABI verifier, printer
// and Successors.
// How: valid direct and fn-value tail calls print as tailcall with no
// successor; each broken form is invariant M5 or M10; ValidateTailABI verifies
// Direct register unpacking vs Indirect/Byval forwarding rules.

package mir

import (
	"fmt"
	"strings"
	"testing"

	"mk/internal/source"
	"mk/internal/types"
)

// tailBody builds Show(id) = become Load(id): one block whose terminator is
// the tail call. Load and Show share the signature NotFound!i32 (id: i64).
func (f *fixture) tailBody() *Body {
	b := NewBody(f.show, source.Span{File: 1, Start: 0, End: 10}, f.sigs[f.show].ReturnType(f.tab))
	sp := b.AddSpan(source.Span{File: 1, Start: 2, End: 8})
	x := b.AddParam(types.I64, f.in.Intern("id"), sp)
	b0 := b.AddBlock(OriginBody, NoDefer)
	b.Blocks[b0].Term = Terminator{Kind: TermTailCall, Span: sp, Callee: Callee{Kind: CallDirect, Fn: FnRef{Item: f.load}},
		Args: b.AddArgs(Arg{Operand: Copy(LocalPlace(x)), Mode: ArgCopy}), Spawn: NoLocal}
	return b
}

func tailViolation(t *testing.T, what string, brk func(f *fixture, b *Body)) {
	t.Helper()
	f := newFixture()
	b := f.tailBody()
	brk(f, b)
	err := b.Validate(f.env())
	t.Logf("%s: %v", what, err)
	if err == nil || !strings.Contains(err.Error(), "M5:") {
		t.Errorf("%s: want an M5 violation, got %v", what, err)
	}
}

// TestTailCall: a direct tail call of the caller's own signature and one
// through a fn value of that type validate, print as tailcall and have no
// successor; an error edge, a destination, a builtin or interface callee, a
// callee of another result or a wrong argument type are M5.
func TestTailCall(t *testing.T) {
	if TermTailCall != TermUnreachable+1 {
		t.Fatal("TermTailCall must be appended after TermUnreachable, so no kind is renumbered")
	}
	f := newFixture()
	b := f.tailBody()
	wantOK(t, f, b, "a direct tail call")
	if s := (&Printer{Types: f.tab, Items: f.items}).term(b, &b.Blocks[0].Term); !strings.HasPrefix(s, "tailcall ") || !strings.Contains(s, "Load(copy _1)") {
		t.Errorf("printed %q", s)
	}
	if succ := b.Successors(0, nil); len(succ) != 0 {
		t.Errorf("successors %v", succ)
	}
	_ = b.CFGChecksum()

	viaValue := func(f *fixture, b *Body, result types.TypeID) {
		ft := f.tab.Fn(types.FnType{Params: []types.FnParam{{Type: types.I64, Into: types.NoParam}}, Result: result, Errors: f.sigs[f.load].Errors})
		fv := local(b, ft)
		b.Blocks[0].Term.Callee = Callee{Kind: CallValue, Value: Copy(LocalPlace(fv))}
	}
	f = newFixture()
	b = f.tailBody()
	viaValue(f, b, types.I32)
	wantOK(t, f, b, "a tail call through a fn value")

	tailViolation(t, "an error edge", func(f *fixture, b *Body) {
		e := local(b, f.tab.ErrorSetType(f.sigs[f.load].Errors))
		b.Blocks[0].Term.HasErr, b.Blocks[0].Term.Err = true, ErrorEdge{Kind: EdgeTry, Block: 0, Error: e}
	})
	tailViolation(t, "a destination", func(f *fixture, b *Body) {
		b.Blocks[0].Term.Dest = LocalPlace(local(b, types.I32))
	})
	tailViolation(t, "a spawn", func(f *fixture, b *Body) { b.Blocks[0].Term.Spawn = 1 })
	tailViolation(t, "a builtin", func(f *fixture, b *Body) {
		b.Blocks[0].Term.Callee = Callee{Kind: CallBuiltin, Builtin: BuiltinEvalArena}
	})
	tailViolation(t, "an interface callee", func(f *fixture, b *Body) {
		b.Blocks[0].Term.Callee = Callee{Kind: CallInterface, Iface: f.nf, SelfType: types.I32}
	})
	tailViolation(t, "no item", func(f *fixture, b *Body) { b.Blocks[0].Term.Callee.Fn.Item = types.NoItem })
	tailViolation(t, "another result", func(f *fixture, b *Body) {
		f.sigs[f.load].Result = types.I64
	})
	tailViolation(t, "another error set", func(f *fixture, b *Body) {
		f.sigs[f.load].Errors = types.EmptyErrors
	})
	tailViolation(t, "an argument of another type", func(f *fixture, b *Body) {
		f.sigs[f.load].Params[0].Type = types.I32
	})
	tailViolation(t, "a fn value of another result", func(f *fixture, b *Body) { viaValue(f, b, types.I64) })
}

// TestTailCallGenericCallee: a tail call of a generic callee gives all
// its generic arguments, as a call does (the shared genericCount, M5), and
// its result is not compared with the body's: with a generic callee the
// declared comparison is check's E0312, so a callee of another result
// validates.
func TestTailCallGenericCallee(t *testing.T) {
	generic := func(f *fixture, b *Body, args ...types.GenericArg) {
		f.sigs[f.load].Generics = []types.GenericParam{{Name: f.in.Intern("T")}}
		b.Blocks[0].Term.Callee.Fn.Args = b.AddGenericArgs(args...)
	}
	f := newFixture()
	b := f.tailBody()
	generic(f, b, types.TypeArg(types.I32))
	wantOK(t, f, b, "a tail call of a generic callee")
	f = newFixture()
	b = f.tailBody()
	generic(f, b, types.TypeArg(types.I32))
	f.sigs[f.load].Result = types.I64
	wantOK(t, f, b, "a generic callee of another result (E0312 is check's)")
	tailViolation(t, "a generic callee without its generic arguments", func(f *fixture, b *Body) { generic(f, b) })
	tailViolation(t, "a generic callee with too many generic arguments", func(f *fixture, b *Body) {
		generic(f, b, types.TypeArg(types.I32), types.TypeArg(types.I64))
	})
}

// TestTailCallFnValueReborrow: through a fn value, a reborrow goes into a
// mut parameter only (M10, the check call shares), and an argument past the
// fn type's parameters is an environment argument (M5).
func TestTailCallFnValueReborrow(t *testing.T) {
	viaValue := func(f *fixture, b *Body, param types.TypeID) LocalID {
		ft := f.tab.Fn(types.FnType{Params: []types.FnParam{{Type: param, Into: types.NoParam}}, Result: types.I32, Errors: f.sigs[f.load].Errors})
		fv := local(b, ft)
		b.Blocks[0].Term.Callee = Callee{Kind: CallValue, Value: Copy(LocalPlace(fv))}
		m := local(b, f.tab.Mut(types.I64))
		b.Args[b.Blocks[0].Term.Args.Start] = Arg{Operand: Copy(LocalPlace(m)), Mode: ArgReborrow}
		return m
	}
	f := newFixture()
	b := f.tailBody()
	viaValue(f, b, f.tab.Mut(types.I64))
	wantOK(t, f, b, "a reborrow into a fn value's mut parameter")

	f = newFixture()
	b = f.tailBody()
	viaValue(f, b, types.I64)
	err := b.Validate(f.env())
	t.Logf("a reborrow into a fn value's i64 parameter: %v", err)
	if err == nil || !strings.Contains(err.Error(), "M10:") || !strings.Contains(err.Error(), "reborrow into a parameter") {
		t.Errorf("a reborrow into a fn value's i64 parameter: want M10, got %v", err)
	}

	tailViolation(t, "a fn value with an extra argument that is no environment", func(f *fixture, b *Body) {
		m := viaValue(f, b, f.tab.Mut(types.I64))
		b.Blocks[0].Term.Args = b.AddArgs(Arg{Operand: Copy(LocalPlace(m)), Mode: ArgReborrow}, Arg{Operand: Copy(LocalPlace(local(b, types.I64))), Mode: ArgCopy})
	})

	tailViolation(t, "a fn value with wrong argument type", func(f *fixture, b *Body) {
		ft := f.tab.Fn(types.FnType{Params: []types.FnParam{{Type: types.I64, Into: types.NoParam}}, Result: types.I32, Errors: f.sigs[f.load].Errors})
		fv := local(b, ft)
		b.Blocks[0].Term.Callee = Callee{Kind: CallValue, Value: Copy(LocalPlace(fv))}
		x32 := local(b, types.I32)
		b.Args[b.Blocks[0].Term.Args.Start] = Arg{Operand: Copy(LocalPlace(x32)), Mode: ArgCopy}
	})
}

func TestValidateTailABI(t *testing.T) {
	f := newFixture()
	sliceT := f.tab.Slice(types.I64)
	optIntT := f.tab.Optional(types.I64)
	bigT := f.tab.Array(types.ConstArg{Kind: types.CAValue, Type: types.Int}, types.I64) // placeholder non-pair indirect type
	pairStruct := f.items.AddItem(&types.Item{
		Module: f.items.Get(f.show).Module,
		Name:   f.in.Intern("Pair"),
		Kind:   types.KindStruct,
		Key:    types.ItemKey("main", "Pair"),
		Decl: &types.StructDecl{Fields: []types.FieldDecl{
			{Name: f.in.Intern("a"), Type: types.I64},
			{Name: f.in.Intern("b"), Type: types.I64},
		}},
	})
	pairT := f.tab.Named(pairStruct, nil)

	stepSeq := 0
	build := func(argTypes []types.TypeID, modifyFirst, markVar, viaFn bool) (*Body, *Env) {
		stepSeq++
		name := fmt.Sprintf("Step%d", stepSeq)
		it := f.items.AddItem(&types.Item{
			Module: f.items.Get(f.show).Module,
			Name:   f.in.Intern(name),
			Kind:   types.KindFunc,
			Key:    types.ItemKey("main", name),
		})
		params := make([]types.Param, len(argTypes))
		fnParams := make([]types.FnParam, len(argTypes))
		for i, pt := range argTypes {
			params[i] = types.Param{Name: f.in.Intern("p"), Type: pt}
			fnParams[i] = types.FnParam{Type: pt, Into: types.NoParam}
		}
		sig := &types.Signature{Item: it, Params: params, Result: types.I64}
		f.sigs[it] = sig
		b := NewBody(it, source.Span{File: 1, Start: 0, End: 10}, types.I64)
		sp := b.AddSpan(source.Span{File: 1, Start: 2, End: 8})
		pLocals := make([]LocalID, len(argTypes))
		for i, pt := range argTypes {
			pLocals[i] = b.AddParam(pt, f.in.Intern("p"), sp)
		}
		if markVar {
			b.Locals[pLocals[0]].Var = true
		}
		b0 := b.AddBlock(OriginBody, NoDefer)
		args := make([]Arg, len(argTypes))
		for i, l := range pLocals {
			mode := ArgCopy
			if f.tab.Kind(argTypes[i]) == types.KMutSlice {
				mode = ArgReborrow
			}
			args[i] = Arg{Operand: Copy(LocalPlace(l)), Mode: mode}
		}
		if modifyFirst {
			updated := b.AddLocal(Local{Type: argTypes[0], Kind: LocalTemp, Loop: NoLoop, Span: sp})
			b.Blocks[b0].Stmts = append(b.Blocks[b0].Stmts, Statement{
				Kind:   StAssign,
				Place:  LocalPlace(updated),
				Rvalue: Rvalue{Kind: RvUse, A: Copy(LocalPlace(pLocals[0]))},
				Span:   sp,
			})
			mode := args[0].Mode
			if mode == ArgReborrow {
				// Reborrow of updated mut []T local.
				mode = ArgReborrow
			}
			args[0] = Arg{Operand: Copy(LocalPlace(updated)), Mode: mode}
		}
		callee := Callee{Kind: CallDirect, Fn: FnRef{Item: it}}
		if viaFn {
			ft := f.tab.Fn(types.FnType{Params: fnParams, Result: types.I64})
			fv := b.AddLocal(Local{Type: ft, Kind: LocalTemp, Loop: NoLoop, Span: sp})
			callee = Callee{Kind: CallValue, Value: Copy(LocalPlace(fv))}
		}
		b.Blocks[b0].Term = Terminator{Kind: TermTailCall, Span: sp, Callee: callee, Args: b.AddArgs(args...), Spawn: NoLocal}
		env := &Env{
			Types:  f.tab,
			Sig:    sig,
			Callee: func(id types.ItemID) *types.Signature { return f.sigs[id] },
		}
		return b, env
	}

	// LowerTail-style classifier: slices, str, ?int, Pair are Direct; bigT is Indirect.
	tailWin64 := func(params []types.TypeID, _ types.TypeID, i int) TailParamKind {
		if params[i] == bigT {
			return TailParamIndirect
		}
		return TailParamDirect
	}
	legacyWin64 := func(params []types.TypeID, _ types.TypeID, i int) TailParamKind {
		if params[i] != types.I64 {
			return TailParamIndirect
		}
		return TailParamDirect
	}

	for _, tc := range []struct {
		name string
		typ  types.TypeID
	}{
		{"slice", sliceT},
		{"mut-slice", f.tab.MutSlice(types.I32)},
		{"str", types.Str},
		{"opt-int", optIntT},
		{"pair-struct", pairT},
	} {
		b, env := build([]types.TypeID{tc.typ, types.I64}, true, false, true)
		if err := b.ValidateTailABI(env, tailWin64); err != nil {
			t.Errorf("%s under LowerTail classifier failed unexpectedly: %v", tc.name, err)
		}
		if err := b.ValidateTailABI(env, legacyWin64); err == nil || !strings.Contains(err.Error(), "M5:") {
			t.Errorf("%s under legacy indirect classifier expected M5, got %v", tc.name, err)
		}
	}

	// Big (>16B) Indirect param succeeds only when forwarded unchanged without var.
	bOK, envOK := build([]types.TypeID{bigT, types.I64}, false, false, false)
	if err := bOK.ValidateTailABI(envOK, tailWin64); err != nil {
		t.Errorf("forwarded unchanged indirect param failed: %v", err)
	}
	bMod, envMod := build([]types.TypeID{bigT, types.I64}, true, false, false)
	if err := bMod.ValidateTailABI(envMod, tailWin64); err == nil || !strings.Contains(err.Error(), "M5:") {
		t.Errorf("modified indirect param expected M5, got %v", err)
	}
	bVar, envVar := build([]types.TypeID{bigT, types.I64}, false, true, false)
	if err := bVar.ValidateTailABI(envVar, tailWin64); err == nil || !strings.Contains(err.Error(), "M5:") {
		t.Errorf("var indirect param expected M5, got %v", err)
	}

	// Byval param rejected on CallValue, accepted on unchanged CallDirect.
	byvalCls := func([]types.TypeID, types.TypeID, int) TailParamKind { return TailParamByval }
	bDirect, envDirect := build([]types.TypeID{bigT}, false, false, false)
	if err := bDirect.ValidateTailABI(envDirect, byvalCls); err != nil {
		t.Errorf("direct byval forward failed: %v", err)
	}
	bFn, envFn := build([]types.TypeID{bigT}, false, false, true)
	if err := bFn.ValidateTailABI(envFn, byvalCls); err == nil || !strings.Contains(err.Error(), "M5:") || !strings.Contains(err.Error(), "byval") {
		t.Errorf("fn-value byval expected M5 byval error, got %v", err)
	}
}
