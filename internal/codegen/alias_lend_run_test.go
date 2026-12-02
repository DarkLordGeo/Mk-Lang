// Why: lending a `mut T` parameter on whole to a call ends its alias scopes
// only when the callee could make T reach other memory. A T without any
// pointer, reference or slice (a cursor of ints, a [16]u8, a struct with an
// inline array) can only have its own bytes rewritten, so the caller keeps
// the scopes that let LLVM separate it from its slice parameters; a T that
// holds slices anywhere inside must lose them.
// What: TestAliasLendProgramRun runs tests/programs/aliaslend in every mode
// against aliaslend.out; TestAliasLendProgramScopes checks, per target,
// that K1..K5 keep the lent parameter's scope and their slice parameter's,
// and that H1..H5 carry none for the lent parameter.
// How: both use the helpers of alias_swap_run_test.go.

package codegen

import (
	"strings"
	"testing"
)

func TestAliasLendProgramRun(t *testing.T) {
	t.Parallel()
	needLLVM(t)
	runAliasProgram(t, "aliaslend")
}

func TestAliasLendProgramScopes(t *testing.T) {
	t.Parallel()
	needLLVM(t)
	keep := []string{"K1", "K2", "K3", "K4", "K5"}
	without := []string{"H1", "H2", "H3", "H4", "H5"}
	for _, target := range aliasTargets {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			have := aliasProgramScopes(t, "aliaslend", target)
			for _, fn := range keep {
				s := aliasScopesOf(have, fn)
				if !s["param 0 header"] || !s["param 1"] {
					t.Errorf("%s lends a plain `mut` referent yet lost its parameter scopes: has %v, want param 0 header and param 1", fn, s)
				}
			}
			for _, fn := range without {
				for l := range aliasScopesOf(have, fn) {
					if strings.HasPrefix(l, "param 0") {
						t.Errorf("%s has scope %q although the callee may retarget the lent parameter's slices", fn, l)
					}
				}
			}
		})
	}
}
