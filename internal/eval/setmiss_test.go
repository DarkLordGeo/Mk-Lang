// Why: an instance the Program refuses (BodySetMiss: the generic's body
// writes a parameter as an error, the instance gives it a type that is no
// set) has no body, so the evaluation that needs it must stop with an
// error the caller reports once, never run on or end in an internal error.
// What: TestSetMissConst (a const reaching the refused instance through
// another instance: the error, its trace, its reads, one report, a reader
// const's poison, the rendering) and TestSetMissCall (a call request of
// the refused instance itself).
// How: the test world serves Outer[int]'s instance body, which calls
// V[int], and V[int] as BodySetMiss.

package eval

import (
	"slices"
	"testing"

	"mk/internal/diag"
	"mk/internal/source"
	"mk/internal/types"
)

// setMiss declares lib.V[T0] and lib.Outer[T0], serves Outer[int] as a
// body calling V[int] on its parameter and V[int] as refused, with one
// read of its instantiation; it returns V, Outer, the call's span and that
// read.
func (w *world) setMiss() (v, outer types.ItemID, call source.Span, read types.Read) {
	v = w.genericFn("lib", "V", 1, types.Int, w.tab.Param(0))
	outer = w.genericFn("lib", "Outer", 1, types.Int, w.tab.Param(0))
	x := w.instBody(outer, types.Int, types.Int)
	b1 := x.block()
	sp := x.callG(0, v, []types.TypeID{types.Int}, lp(0), b1, cp(1))
	x.ret(b1)
	w.setInstance(outer, targs(types.Int), x.b)
	read = types.Read{Kind: types.ReadNoImpl, Key: types.ItemKey("lib", "Free"), Name: "int"}
	w.mu.Lock()
	w.inst[instKey(v, targs(types.Int))] = &Body{State: BodySetMiss, Hash: source.HashString("test.inst", "V[int]"),
		Reads: []types.Read{read}, Instance: "lib.V[int]", SetArg: types.Int}
	w.mu.Unlock()
	return v, outer, x.b.Span(sp), read
}

func TestSetMissConst(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	v, outer, call, read := w.setMiss()
	n := w.constItem("main", "N", types.Int, 0)
	x := w.body(n, types.Int)
	b1 := x.block()
	nCall := x.b.Span(x.callG(0, outer, []types.TypeID{types.Int}, lp(0), b1, imm(types.Int, 1)))
	x.ret(b1)
	x.done()
	m := w.constPlus("main", "M", n, 1)
	e := w.evaluator(0)

	r := e.Eval(constReq(w, n, types.StageBodies))
	if r.Err == nil || r.Err.Kind != types.EvalSetParam || r.Value != types.NoConst {
		t.Fatalf("N: %+v (value %d), want EvalSetParam", r.Err, r.Value)
	}
	if r.Err.Instance != "lib.V[int]" || r.Err.Arg != "int" {
		t.Errorf("instance %q arg %q", r.Err.Instance, r.Err.Arg)
	}
	if !slices.Equal(r.Err.Items, []types.ItemID{n, outer, v}) || !slices.Equal(r.Err.Trace, []source.Span{nCall, call, call}) || r.Err.At != call {
		t.Errorf("trace %v at %v, want [N Outer V] at %v %v %v", r.Err.Items, r.Err.Trace, nCall, call, call)
	}
	// The refused instance is entered: its ReadBody and the reads its
	// instantiation made are the evaluation's.
	if !hasExactRead(r.Reads, types.Read{Kind: types.ReadBody, Key: w.items.Get(v).Key, Hash: source.HashString("test.inst", "V[int]")}) ||
		!hasExactRead(r.Reads, read) {
		t.Errorf("reads %v lack V's", r.Reads.Sorted())
	}
	d := Render(r.Err, constReq(w, n, types.StageBodies), w.items, w.in)
	var keys []string
	for _, f := range d.Facts {
		keys = append(keys, f.Key)
	}
	if d.Code != diag.E0701 || d.Message != "lib.V[int] puts `int` where its body has an error set" ||
		!slices.Equal(keys, []string{"type", "instance", "trace"}) || d.At != w.items.Get(n).Span {
		t.Errorf("rendered %v %q facts %v at %v", d.Code, d.Message, keys, d.At)
	}
	if tr, _ := d.FactValue("trace"); len(tr.List) != 3 || tr.List[0].List[0].Str != "V" || tr.List[2].List[0].Str != "N" {
		t.Errorf("trace %+v, want V first and N last", tr)
	}

	// One cause, one report: N's own failure goes to its first declaration
	// evaluation only, and a reader of N gets poison.
	if r := e.Eval(constReq(w, n, types.StageBodies)); r.Err != nil || r.Value != types.NoConst {
		t.Errorf("N again: %+v (value %d), want poison", r.Err, r.Value)
	}
	if r := e.Eval(constReq(w, m, types.StageBodies)); r.Err != nil || r.Value != types.NoConst {
		t.Errorf("M: %+v (value %d), want poison", r.Err, r.Value)
	}
}

func TestSetMissCall(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	v, _, _, _ := w.setMiss()
	site := source.Span{File: 1, Start: 1, End: 2}
	r := w.evaluator(0).Eval(&types.EvalRequest{What: types.EvalCall, Item: v, GenericArgs: targs(types.Int),
		Args: []types.ConstID{w.intVal(types.Int, 1)}, Stage: types.StageBodies, Module: w.module("main"), Site: site,
		Target: types.X86_64Windows})
	if r.Err == nil || r.Err.Kind != types.EvalSetParam || !slices.Equal(r.Err.Items, []types.ItemID{v}) ||
		!slices.Equal(r.Err.Trace, []source.Span{site}) {
		t.Fatalf("V[int](1): %+v, want EvalSetParam traced to V at the site", r.Err)
	}
}
