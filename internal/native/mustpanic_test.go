// Why: a Must that meets an error panics through the PanicErr hook with the
// error's u32 code, as codegen's panic call does; passing the error-set
// value to PanicMsg as a str hands the runtime a pointer made of the code
// and a length made of the payload, and the report faults.
//
// What: TestNativeMustCallsPanicErr.
//
// How: one unit's functions end in a PanicMust terminator whose message is
// an error-set value (a payload-free error, one with a payload, and a
// member of a set wider than a str); another's ends in an explicit panic
// with a str. Each is emitted for Windows and Linux: the first object must
// name std.rt.PanicErr and never PanicMsg, the second the reverse.

package native

import (
	"bytes"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

func TestNativeMustCallsPanicErr(t *testing.T) {
	t.Parallel()
	for _, target := range []types.Target{types.X86_64Windows, types.X86_64Linux} {
		e := newTestEnv()
		neg := e.errItem("Neg")
		odd := e.errItem("Odd", types.I64)
		big := e.errItem("Big", types.I64, types.I64)
		wide := e.tt.ErrorSet([]types.ErrorMember{{Item: odd}, {Item: big}, {Item: neg}})
		var bodies []*mir.Body
		for i, c := range []struct {
			name   string
			set    types.ErrorSetID
			err    types.ItemID
			fields []mir.Operand
		}{
			{"MustNeg", e.tt.ErrorSet([]types.ErrorMember{{Item: neg}}), neg, nil},
			{"MustOdd", e.tt.ErrorSet([]types.ErrorMember{{Item: odd}}), odd, []mir.Operand{mir.Imm(types.I64, 5)}},
			{"MustBig", wide, big, []mir.Operand{mir.Imm(types.I64, 7), mir.Imm(types.I64, 9)}},
		} {
			f := e.body(e.fn(c.name, nil, types.I64, 0))
			sp := f.at(uint32(i)+1, 1)
			ev := f.local(e.tt.ErrorSetType(c.set))
			f.assign(place(ev), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggError, Item: c.err, Ops: f.b.AddOperands(c.fields...)}, sp)
			f.term(mir.Terminator{Kind: mir.TermPanic, Panic: types.PanicMust, HasMsg: true, Msg: mir.Move(place(ev)), Span: sp})
			bodies = append(bodies, f.b)
		}
		obj := emitPackObj(t, e, unitOf(e, bodies), Config{Target: target, Profile: types.Dev})
		if !bytes.Contains(obj, []byte("mk.std.rt.PanicErr")) || bytes.Contains(obj, []byte("mk.std.rt.PanicMsg")) {
			t.Errorf("%s: a Must's panic must call std.rt.PanicErr with the error's code, not PanicMsg", target.Name)
		}

		f := e.body(e.fn("Explicit", nil, types.I64, 0))
		sp := f.at(9, 1)
		f.term(mir.Terminator{Kind: mir.TermPanic, Panic: types.PanicExplicit, HasMsg: true,
			Msg: mir.Const(types.Str, e.strConst("boom")), Span: sp})
		obj = emitPackObj(t, e, unitOf(e, []*mir.Body{f.b}), Config{Target: target, Profile: types.Dev})
		if !bytes.Contains(obj, []byte("mk.std.rt.PanicMsg")) || bytes.Contains(obj, []byte("mk.std.rt.PanicErr")) {
			t.Errorf("%s: a panic with a str must call std.rt.PanicMsg", target.Name)
		}
	}
}
