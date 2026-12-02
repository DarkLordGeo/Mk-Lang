// Why: mono shares one body between instances whose code is the same, and
// the sharing instance has no body and no pack of its own, so nothing
// defines its symbol: a native pack must call the shared body's symbol.
//
// What: TestNativeCallsSharedBody.
//
// How: builds a unit whose Suite calls an instance with Alias set to Pred's
// body, emits the pack for Windows and Linux, and checks the object names
// Pred and never the shared instance's symbol.

package native

import (
	"bytes"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

func TestNativeCallsSharedBody(t *testing.T) {
	t.Parallel()
	for _, target := range []types.Target{types.X86_64Windows, types.X86_64Linux} {
		e := newTestEnv()
		predID := e.fn("Pred", []types.TypeID{types.I64}, types.I64, 0)
		pred := e.body(predID)
		pred.assign(place(0), bin(mir.Add, mir.Copy(place(1)), mir.Imm(types.I64, 1)), pred.at(1, 1))
		pred.ret(pred.at(1, 2))

		sharedID := e.fn("PredShared", []types.TypeID{types.I64}, types.I64, 0)

		suiteID := e.fn("Suite", []types.TypeID{types.I64}, types.I64, 0)
		s := e.body(suiteID)
		after := s.newBlock()
		s.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: sharedID}},
			Args:   s.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: mir.Copy(place(1))}),
			Dest:   place(0), Target: after, Span: s.at(2, 1)})
		s.cur = after
		s.ret(s.at(2, 2))

		u := unitOf(e, []*mir.Body{pred.b, s.b}, sharedID)
		shared := len(u.Funcs) - 1
		u.Funcs[shared].Alias = 1 // Pred is Funcs[0]
		u.Funcs[shared].Symbol = "mk.main.PredShared"

		obj := emitPackObj(t, e, u, Config{Target: target, Profile: types.Dev})
		if bytes.Contains(obj, []byte("PredShared")) {
			t.Errorf("%s: the object names the shared instance mk.main.PredShared; a call to it must name Pred's body", target.Name)
		}
		if !bytes.Contains(obj, []byte("mk.main.Pred")) {
			t.Errorf("%s: the object does not name mk.main.Pred", target.Name)
		}
	}
}
