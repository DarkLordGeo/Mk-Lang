// Why: an instance the Program refuses for Signature.SharedBeforeFail
// (BodySharedBeforeFail or SharedBeforeFailChecker) must stop the evaluation
// with EvalSharedBeforeFail, preserve its reads and trace, report once, and
// render as E0411.
// What: TestSharedBeforeFailConst and TestSharedBeforeFailFnRef.
// How: configures the test world with BodySharedBeforeFail and a
// SharedBeforeFailChecker over an RvFnRef, and checks the error, trace, reads
// and Render output.

package eval

import (
	"slices"
	"testing"

	"mk/internal/diag"
	"mk/internal/mir"
	"mk/internal/source"
	"mk/internal/types"
)

type sharedCheckWorld struct {
	*world
	refused types.ItemID
	read    types.Read
}

func (s *sharedCheckWorld) CheckSharedBeforeFail(fn types.ItemID, args []types.GenericArg) (Body, bool) {
	if fn == s.refused && len(args) > 0 && !args[0].IsConst && args[0].Type == types.Int {
		return Body{
			State:     BodySharedBeforeFail,
			Reads:     []types.Read{s.read},
			Instance:  "lib.Put[W]",
			Callee:    "Put",
			Param:     "T",
			SharedArg: "W",
		}, true
	}
	return Body{}, false
}

func TestSharedBeforeFailConst(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	put := w.genericFn("lib", "Put", 1, types.Int, w.tab.Param(0))
	outer := w.genericFn("lib", "Outer", 1, types.Int, w.tab.Param(0))
	x := w.instBody(outer, types.Int, types.Int)
	b1 := x.block()
	call := x.b.Span(x.callG(0, put, []types.TypeID{types.Int}, lp(0), b1, cp(1)))
	x.ret(b1)
	w.setInstance(outer, targs(types.Int), x.b)
	read := types.Read{Kind: types.ReadFields, Key: types.ItemKey("lib", "W"), Name: "all"}
	w.mu.Lock()
	w.inst[instKey(put, targs(types.Int))] = &Body{
		State:     BodySharedBeforeFail,
		Hash:      source.HashString("test.inst", "Put[W]"),
		Reads:     []types.Read{read},
		Instance:  "lib.Put[W]",
		Callee:    "Put",
		Param:     "T",
		SharedArg: "W",
	}
	w.mu.Unlock()

	n := w.constItem("main", "N", types.Int, 0)
	nb := w.body(n, types.Int)
	nb1 := nb.block()
	nCall := nb.b.Span(nb.callG(0, outer, []types.TypeID{types.Int}, lp(0), nb1, imm(types.Int, 1)))
	nb.ret(nb1)
	nb.done()
	m := w.constPlus("main", "M", n, 1)
	e := w.evaluator(0)

	r := e.Eval(constReq(w, n, types.StageBodies))
	if r.Err == nil || r.Err.Kind != types.EvalSharedBeforeFail || r.Value != types.NoConst {
		t.Fatalf("N: %+v (value %d), want EvalSharedBeforeFail", r.Err, r.Value)
	}
	if r.Err.Instance != "lib.Put[W]" || r.Err.Callee != "Put" || r.Err.Param != "T" || r.Err.Arg != "W" {
		t.Errorf("got %+v, want lib.Put[W] Put T W", r.Err)
	}
	if !slices.Equal(r.Err.Items, []types.ItemID{n, outer, put}) || !slices.Equal(r.Err.Trace, []source.Span{nCall, call, call}) || r.Err.At != call {
		t.Errorf("trace %v at %v, want [N Outer Put]", r.Err.Items, r.Err.Trace)
	}
	if !hasExactRead(r.Reads, types.Read{Kind: types.ReadBody, Key: w.items.Get(put).Key, Hash: source.HashString("test.inst", "Put[W]")}) ||
		!hasExactRead(r.Reads, read) {
		t.Errorf("reads %v lack Put's", r.Reads.Sorted())
	}
	d := Render(r.Err, constReq(w, n, types.StageBodies), w.items, w.in)
	var keys []string
	for _, f := range d.Facts {
		keys = append(keys, f.Key)
	}
	if d.Code != diag.E0411 || !slices.Equal(keys, []string{"callee", "type", "instance", "trace"}) || d.At != w.items.Get(n).Span {
		t.Errorf("rendered %v facts %v at %v", d.Code, keys, d.At)
	}
	// One cause, one report: second eval and reader const get poison.
	if r := e.Eval(constReq(w, n, types.StageBodies)); r.Err != nil || r.Value != types.NoConst {
		t.Errorf("N again: %+v (value %d), want poison", r.Err, r.Value)
	}
	if r := e.Eval(constReq(w, m, types.StageBodies)); r.Err != nil || r.Value != types.NoConst {
		t.Errorf("M: %+v (value %d), want poison", r.Err, r.Value)
	}
}

func TestSharedBeforeFailFnRef(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	put := w.genericFn("lib", "Put", 1, types.Int, w.tab.Param(0))
	fnT := w.tab.Fn(types.FnType{Params: []types.FnParam{{Type: types.Int}}, Result: types.Int})
	c := w.constItem("main", "BadFn", fnT, 0)
	cb := w.body(c, fnT)
	args := cb.b.AddGenericArgs(types.TypeArg(types.Int))
	cb.assign(0, lp(0), mir.Rvalue{Kind: mir.RvFnRef, Fn: mir.FnRef{Item: put, Args: args}, Type: fnT})
	cb.ret(0)
	cb.done()

	read := types.Read{Kind: types.ReadFields, Key: types.ItemKey("lib", "W"), Name: "all"}
	sw := &sharedCheckWorld{world: w, refused: put, read: read}
	e := New(Config{Types: w.tab, Items: w.items, Consts: w.consts, Interner: w.in, Program: sw, Target: types.X86_64Windows})

	r := e.Eval(constReq(w, c, types.StageBodies))
	if r.Err == nil || r.Err.Kind != types.EvalSharedBeforeFail || r.Value != types.NoConst {
		t.Fatalf("BadFn: %+v (value %d), want EvalSharedBeforeFail", r.Err, r.Value)
	}
	if !hasExactRead(r.Reads, read) {
		t.Errorf("reads %v lack %v", r.Reads.Sorted(), read)
	}
	if !slices.Equal(r.Err.Items, []types.ItemID{c, put}) {
		t.Errorf("trace items %v, want [BadFn Put]", r.Err.Items)
	}
}
