// Why: endsProven and InferMustEnd guard every `ends` obligation on success
// exit paths; a fallible call whose own error edge returns without ending
// the target must never look proven.
//
// What: Targeted regressions for endsProven, endsDecl (E1102), and InferMustEnd
// across fallible calls (EdgeElse returning ExitNormal vs EdgeTry returning
// ExitTry) and multi-branch path intersections.
//
// How: Constructs minimal validated MIR bodies with testkit's mb builder and
// verifies both Check diagnostics and InferMustEnd results.

package borrow

import (
	"slices"
	"testing"

	"mk/internal/diag"
	"mk/internal/mir"
	"mk/internal/types"
)

func TestEndsAudit_FallibleCallsAndIntersections(t *testing.T) {
	t.Parallel()

	build := func(t *testing.T, declareEnds bool, mode string) (*kit, *types.Signature, *mb) {
		t.Helper()
		k := newKit(t)
		ri := refI32(k)
		ort := k.tab.Optional(ri)
		k.structItem(k.main, "O", 0, false, false, field("r", ort))
		ot := k.named("O")
		errs := k.errs("Failed")

		inner := k.fn("Inner", []types.Param{k.param("o", k.tab.Mut(ot))}, types.Void, errs)
		inner.Flows.Ends = []types.ParamIndex{1}

		okInner := k.fn("OkInner", []types.Param{k.param("o", k.tab.Mut(ot))}, types.Void, types.EmptyErrors)
		okInner.Flows.Ends = []types.ParamIndex{1}

		params := []types.Param{k.param("o", k.tab.Mut(ot))}
		if mode == "branch_missing_arm" {
			params = append(params, k.param("flag", types.Bool))
		}
		wrap := k.fn("Wrap", params, types.Void, errs)
		if declareEnds {
			wrap.Flows.Ends = []types.ParamIndex{1}
		}

		m := k.body(wrap)
		switch mode {
		case "else_return_no_end":
			ok, bad := m.block(), m.block()
			e := m.temp(k.tab.ErrorSetType(errs))
			d := m.temp(types.Void)
			m.callErr(inner.Item, nil, []mir.Arg{argReborrow(m.local(1))}, m.local(d), ok, mir.EdgeElse, bad, e)
			m.at(bad)
			m.end(e, d)
			m.okVoid()
			m.at(ok)
			m.end(d)
			m.okVoid()

		case "else_return_with_end":
			ok, bad, doneBad := m.block(), m.block(), m.block()
			e := m.temp(k.tab.ErrorSetType(errs))
			d := m.temp(types.Void)
			m.callErr(inner.Item, nil, []mir.Arg{argReborrow(m.local(1))}, m.local(d), ok, mir.EdgeElse, bad, e)
			m.at(bad)
			m.end(e, d)
			d2 := m.temp(types.Void)
			m.call(okInner.Item, nil, []mir.Arg{argReborrow(m.local(1))}, m.local(d2), doneBad)
			m.at(doneBad)
			m.end(d2)
			m.okVoid()
			m.at(ok)
			m.end(d)
			m.okVoid()

		case "try_edge":
			ok, bad := m.block(), m.block()
			e := m.temp(k.tab.ErrorSetType(errs))
			d := m.temp(types.Void)
			m.callErr(inner.Item, nil, []mir.Arg{argReborrow(m.local(1))}, m.local(d), ok, mir.EdgeTry, bad, e)
			m.at(bad)
			m.set(0, m.agg(mir.AggErr, types.NoItem, m.b.Locals[0].Type, cp(m.local(e))))
			m.end(e, d)
			m.ret(mir.ExitTry)
			m.at(ok)
			m.end(d)
			m.okVoid()

		case "branch_missing_arm":
			yes, no, doneYes := m.block(), m.block(), m.block()
			m.branch(cp(m.local(2)), yes, no)
			m.at(yes)
			d := m.temp(types.Void)
			m.call(okInner.Item, nil, []mir.Arg{argReborrow(m.local(1))}, m.local(d), doneYes)
			m.at(doneYes)
			m.end(d)
			m.okVoid()
			m.at(no)
			m.okVoid()

		default:
			t.Fatalf("unknown mode %q", mode)
		}
		return k, wrap, m
	}

	cases := []struct {
		name     string
		mode     string
		wantDecl bool
	}{
		{"else_return_no_end", "else_return_no_end", false},
		{"else_return_with_end", "else_return_with_end", true},
		{"try_edge", "try_edge", true},
		{"branch_missing_arm", "branch_missing_arm", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			kDecl, _, mDecl := build(t, true, tc.mode)
			res := mDecl.check(t)
			if tc.wantDecl {
				if len(res.Diags) != 0 {
					t.Fatalf("unexpected diagnostics with declared ends: %v", res.Diags)
				}
			} else {
				var gotE1102 int
				for _, d := range res.Diags {
					if d.Code == diag.E1102 {
						gotE1102++
					}
				}
				if gotE1102 == 0 {
					t.Fatalf("expected E1102 on %s, got %v", tc.mode, res.Diags)
				}
			}
			_ = kDecl

			kInf, sigInf, mInf := build(t, false, tc.mode)
			mInf.validate(t)
			got := InferMustEnd(mInf.b, kInf.env(sigInf))
			var want []types.ParamIndex
			if tc.wantDecl {
				want = []types.ParamIndex{1}
			}
			if !slices.Equal(got, want) {
				t.Fatalf("InferMustEnd(%s) = %v, want %v", tc.mode, got, want)
			}
		})
	}
}
