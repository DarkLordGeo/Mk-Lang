// Why: a function may have more parameters than FuncFacts' masks have bits,
// and the last bit then stands for several; it must never claim a var
// parameter is not var.
// What: TestComputeFuncFactsWideNonVar.
// How: bodies of 64 to 70 parameters with chosen var parameters, checked
// bit by bit against ComputeFuncFacts' NonVarParams.

package iface

import (
	"testing"

	"mk/internal/mir"
	"mk/internal/source"
	"mk/internal/types"
)

// TestComputeFuncFactsWideNonVar: bit i of NonVarParams is set exactly when
// parameter i is not var, for i below 63; bit 63 stands for parameter 63
// and every one after it, and is set only when none of them is var.
func TestComputeFuncFactsWideNonVar(t *testing.T) {
	s, _ := ifaceSession(false)
	fn := s.id("geo.Main")
	for _, tc := range []struct {
		name   string
		params int
		vars   []int // the var parameters
	}{
		{"64 not var", 64, nil},
		{"64, the last var", 64, []int{63}},
		{"66 not var", 66, nil},
		{"66, parameter 63 var", 66, []int{63}},
		{"66, parameter 64 var", 66, []int{64}},
		{"70, the last var", 70, []int{69}},
		{"70, low and high var", 70, []int{0, 62, 68}},
	} {
		b := mir.NewBody(fn, source.Span{}, types.Int)
		for i := 0; i < tc.params; i++ {
			b.AddParam(types.Int, s.in.Intern("p"), 0)
		}
		isVar := map[int]bool{}
		for _, v := range tc.vars {
			isVar[v] = true
			b.Locals[v+1].Var = true
		}
		blk := b.AddBlock(mir.OriginBody, mir.NoDefer)
		b.Blocks[blk].Term = mir.Terminator{Kind: mir.TermReturn, Spawn: mir.NoLocal}
		facts, _ := ComputeFuncFacts(s.items, s.consts, b, false)
		for i := 0; i < 63; i++ {
			if got := facts.NonVarParams&(1<<i) != 0; got != !isVar[i] {
				t.Errorf("%s: bit %d is %v, parameter %d var %v", tc.name, i, got, i, isVar[i])
			}
		}
		allNonVar := true
		for i := 63; i < tc.params; i++ {
			allNonVar = allNonVar && !isVar[i]
		}
		if got := facts.NonVarParams&(1<<63) != 0; got != allNonVar {
			t.Errorf("%s: bit 63 is %v, want %v (parameters 63 to %d: vars %v)", tc.name, got, allNonVar, tc.params-1, tc.vars)
		}
	}
}
