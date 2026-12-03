// Why: a body type must not reach lowering with an unevaluated const argument.
// What: TestFailedTypeConstArgument_TracksOwningConst.
// How: the checker identifies the failing type argument and its owner
// while still checking the whole body. A successful argument lowers.

package lower

import (
	"slices"
	"testing"

	"mk/internal/diag"
	"mk/internal/types"
)

type typeArgEval struct {
	value types.ConstID
}

func (e typeArgEval) Eval(req *types.EvalRequest) types.EvalResult {
	if req.What != types.EvalConst {
		return types.EvalResult{}
	}
	if e.value != types.NoConst {
		return types.EvalResult{Value: e.value}
	}
	return types.EvalResult{Err: &types.EvalError{
		Kind: types.EvalSetParam, Instance: "lib.Inner[int]", Arg: "int",
	}}
}

func TestFailedTypeConstArgument_TracksOwningConst(t *testing.T) {
	for _, tc := range []struct {
		name, head, typ, extra string
		want                   []diag.Code
		valid                  bool
	}{
		{name: "named", head: "F()", typ: "Buf[Bad]"},
		{name: "generic", head: "F[T: Plain]()", typ: "Buf[Bad]"},
		{name: "nested", head: "F[T: Plain]()", typ: "[2]Buf[Bad]"},
		{name: "computed", head: "F()", typ: "Buf[Bad + 1]"},
		{name: "array", head: "F[T: Plain]()", typ: "[Bad]T"},
		{name: "unrelated type error", head: "F()", typ: "Buf[Bad]", extra: "    var n: int = true\n    _ = n\n", want: []diag.Code{diag.E0301}},
		{name: "valid value", head: "F()", typ: "Buf[Bad]", valid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t, false)
			ev := typeArgEval{}
			if tc.valid {
				ev.value = w.consts.Intern(types.ConstValue{Type: types.Int, Align: 8, Bytes: []byte{2, 0, 0, 0, 0, 0, 0, 0}})
			}
			w.cfg.Eval = ev
			w.add("lib", opt{}, "export Value(): int { return 2 }\n").wantClean(t)
			b := w.add("m", opt{}, `import lib

const Bad: int = lib.Value()

struct Buf[const N: int] {
    data: [N]int
}

`+tc.head+" {\n    var x: "+tc.typ+"\n    _ = x\n"+tc.extra+"}\n")
			b.wantClean(t)

			body := w.c.Check(b.m, b.item("F"))
			if tc.valid {
				if len(body.Diags) != 0 || body.FailedTypeArg.IsValid() {
					t.Fatalf("valid type argument was rejected: %s", dump(w, body.Diags))
				}
				cfg := w.lowerCfg()
				Lower(cfg, FromCheck(cfg, w.c, body))
				return
			}
			bad := b.item("Bad")
			if _, ds := w.c.EvalConst(b.m, bad); len(ds) != 1 || ds[0].Code != diag.E0701 {
				t.Fatalf("const evaluation: want only E0701, got %s", dump(w, ds))
			}
			var got []diag.Code
			for _, d := range body.Diags {
				got = append(got, d.Code)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("body diagnostics: got %v, want %v\n%s", got, tc.want, dump(w, body.Diags))
			}
			if !slices.Equal(body.PoisonReads, []types.ItemID{bad}) {
				t.Errorf("failed const reads: got %v, want [%v]", body.PoisonReads, bad)
			}
			if !body.FailedTypeArg.IsValid() {
				t.Error("failed type argument did not block lowering")
			}
		})
	}
}
