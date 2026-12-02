// Why: an assignment to a var parameter makes it name another value, so a
// call that ends it afterwards ends that value, not the caller's argument;
// a var parameter must never prove `ends`, declared or inferred.
//
// What: TestEndsVarParam: the same body (one call that ends the whole
// parameter) with the parameter var and not var, through InferMustEnd and
// through endsDecl's E1102 under a declared `ends r`.
//
// How: hand-built MIR bodies over the test kit's Res and a FreeIt method
// that declares `ends self`.

package borrow

import (
	"slices"
	"testing"

	"mk/internal/diag"
	"mk/internal/mir"
	"mk/internal/types"
)

func TestEndsVarParam(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		isVar     bool
		wantInfer []types.ParamIndex
		wantE1102 bool
	}{
		{"not var", false, []types.ParamIndex{1}, false},
		{"var", true, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := newKit(t)
			free := k.method("Res", "FreeIt", types.ByValue, k.Res, nil, types.Void, types.EmptyErrors)
			free.Flows.Ends = []types.ParamIndex{1}
			p := k.param("r", k.Res)
			p.Var = tc.isVar
			sig := k.fn("Wrap", []types.Param{p}, types.Void, types.EmptyErrors)
			m := k.body(sig)
			m.callv("Res.FreeIt", nil, argMove(m.local(1)))
			m.ret(mir.ExitNormal)
			if got := InferMustEnd(m.b, k.env(sig)); !slices.Equal(got, tc.wantInfer) {
				t.Fatalf("InferMustEnd = %v, want %v", got, tc.wantInfer)
			}
			sig.Flows.Ends = []types.ParamIndex{1}
			res := Check(m.b, k.env(sig))
			has := false
			for _, d := range res.Diags {
				if d.Code == diag.E1102 {
					has = true
				}
			}
			if has != tc.wantE1102 {
				t.Fatalf("E1102 reported %v, want %v (%v)", has, tc.wantE1102, res.Diags)
			}
		})
	}
}
