// Why: FuncFacts and CallEdge round-trip through .mki Interface and
// FuncResult entries and must not depend on interning order.
//
// What: TestFuncFactsAndEdgesRoundTrip and TestComputeFuncFacts.
//
// How: builds a body calling a callee, taking a fn ref, referencing a global,
// and forwarding a parameter via tail call, then checks ComputeFuncFacts and
// Encode/Decode parity across fresh sessions.

package iface

import (
	"reflect"
	"testing"

	"mk/internal/mir"
	"mk/internal/source"
	"mk/internal/types"
)

func TestComputeFuncFacts(t *testing.T) {
	s, _ := ifaceSession(false)
	fn := s.id("geo.Main")
	add := s.id("geo.Add")
	gl := s.item(s.mod, types.KeyFromString("geo.G"), "G", types.KindGlobal, true)
	s.items.Get(gl).Decl = &types.GlobalDecl{Type: types.Int}

	b := mir.NewBody(fn, source.Span{}, types.Int)
	p := b.AddParam(types.Int, s.in.Intern("p"), 0)
	tmp := b.AddLocal(mir.Local{Type: s.tab.Fn(types.FnType{Params: []types.FnParam{{Type: types.Int}, {Type: types.Int}}, Result: types.Int}), Kind: mir.LocalTemp})
	b0 := b.AddBlock(mir.OriginBody, mir.NoDefer)
	b1 := b.AddBlock(mir.OriginBody, mir.NoDefer)
	b.Blocks[b0].Stmts = []mir.Statement{
		{Kind: mir.StAssign, Place: mir.LocalPlace(tmp), Rvalue: mir.Rvalue{Kind: mir.RvFnRef, Fn: mir.FnRef{Item: add}}},
		{Kind: mir.StAssign, Place: mir.LocalPlace(tmp), Rvalue: mir.Rvalue{Kind: mir.RvGlobalRef, Item: gl}},
	}
	b.Blocks[b0].Term = mir.Terminator{
		Kind:   mir.TermCall,
		Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: add}},
		Args:   b.AddArgs(mir.Arg{Operand: mir.Copy(mir.LocalPlace(p))}, mir.Arg{Operand: mir.Imm(types.Int, 1)}),
		Dest:   mir.LocalPlace(mir.ReturnLocal),
		Target: b1,
		Spawn:  mir.NoLocal,
	}
	b.Blocks[b1].Term = mir.Terminator{
		Kind:   mir.TermTailCall,
		Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: add}},
		Args:   b.AddArgs(mir.Arg{Operand: mir.Copy(mir.LocalPlace(p))}, mir.Arg{Operand: mir.Imm(types.Int, 2)}),
		Spawn:  mir.NoLocal,
	}

	facts, edges := ComputeFuncFacts(s.items, s.consts, b, false)
	if !facts.Has || !facts.SmallFn || !facts.ValueFn || !facts.HasTailCall || facts.HasLoops || facts.HasAsms {
		t.Fatalf("unexpected facts: %+v", facts)
	}
	if facts.BodyOps != 4 {
		t.Fatalf("BodyOps = %d, want 4", facts.BodyOps)
	}
	if facts.TailForwards != 1 || facts.NonVarParams != 1 {
		t.Fatalf("masks = (tail %b, nonvar %b), want (1, 1)", facts.TailForwards, facts.NonVarParams)
	}
	wantEdges := []CallEdge{
		{Kind: EdgeCall, Target: types.KeyFromString("geo.Add"), Tail: false},
		{Kind: EdgeCall, Target: types.KeyFromString("geo.Add"), Tail: true},
		{Kind: EdgeFnRef, Target: types.KeyFromString("geo.Add")},
		{Kind: EdgeGlobal, Target: types.KeyFromString("geo.G")},
	}
	if !reflect.DeepEqual(edges, wantEdges) {
		t.Fatalf("edges = %+v, want %+v", edges, wantEdges)
	}
}

func TestFuncFactsAndEdgesRoundTrip(t *testing.T) {
	s, f := ifaceSession(false)
	ifc := geoInterface(s, f)
	ifc.Funcs[0].Facts = FuncFacts{
		Has:          true,
		SmallFn:      true,
		ValueFn:      true,
		BodyOps:      7,
		HasTailCall:  true,
		TailForwards: 1,
		NonVarParams: 3,
	}
	ifc.Funcs[0].Edges = []CallEdge{
		{Kind: EdgeGlobal, Target: types.KeyFromString("geo.K")},
		{Kind: EdgeCall, Target: types.KeyFromString("geo.Add"), Args: []types.GenericArg{types.TypeArg(types.I32)}, Tail: false},
		{Kind: EdgeFnRef, Target: types.KeyFromString("geo.Add")},
	}
	raw := EncodeInterface(s.env, s.h, ifc)
	into := loadSession(bodyText)
	got, err := DecodeInterface(into.env, raw)
	if err != nil {
		t.Fatalf("DecodeInterface: %v", err)
	}
	var gotMain FuncRef
	for _, fr := range got.Funcs {
		if fr.Item == types.KeyFromString("geo.Main") {
			gotMain = fr
			break
		}
	}
	if gotMain.Facts != ifc.Funcs[0].Facts {
		t.Fatalf("decoded Facts = %+v, want %+v", gotMain.Facts, ifc.Funcs[0].Facts)
	}
	if len(gotMain.Edges) != 3 {
		t.Fatalf("decoded Edges len = %d, want 3: %+v", len(gotMain.Edges), gotMain.Edges)
	}

	frEnc := EncodeFuncResult(s.env, s.h, &FuncResult{
		Item:   types.KeyFromString("geo.Main"),
		Accept: true,
		Facts:  ifc.Funcs[0].Facts,
		Edges:  ifc.Funcs[0].Edges,
	})
	frDec, err := DecodeFuncResult(into.env, frEnc)
	if err != nil {
		t.Fatalf("DecodeFuncResult: %v", err)
	}
	if frDec.Facts != ifc.Funcs[0].Facts || !reflect.DeepEqual(frDec.Edges, gotMain.Edges) {
		t.Fatalf("FuncResult roundtrip mismatch: %+v", frDec)
	}
}
