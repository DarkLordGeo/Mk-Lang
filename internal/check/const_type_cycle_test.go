// Why: forming a type can recursively ask for a const's initializer.
// What: TestConstTypeArgument_Cycle.
// How: the same cycle appears in an alias and a field; both report E0909
// at the least-key const without continuing the recursive fold.

package check

import "testing"

func TestConstTypeArgument_Cycle(t *testing.T) {
	const chain = "const A: int = B + 1\nconst B: int = A\n\n"
	for _, tc := range []struct{ name, decl string }{
		{"alias", "type T = [A]int\n"},
		{"field", "struct T {\n    data: [B]int\n}\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkCodes(t, newWorld(t, false), "m", opt{}, "E0909@1:7", chain+tc.decl)
		})
	}
}
