// Why: `for x in it` on a value of a type parameter calls the Next of the
// interface bound that declares it; when two bounds declare Next the loop
// has no one meaning, as a call `it.Next()` has none.
// What: TestForLoopBoundNextAmbiguous.
// How: small modules through runBodyCases: two bounds declaring Next in
// either order, one bound, one bound listed twice, and a bound beside one
// that declares another method.

package check

import "testing"

// boundLoop is decls, then the generic function F[T: bounds] whose body
// loops over x: the loop's x is at line lines(decls)+3, column 11.
func boundLoop(decls, bounds string) string {
	return decls + "F[T: " + bounds + "](x: T): int {\n\tvar n := 0\n\tfor v in x {\n\t\tn += v\n\t}\n\treturn n\n}\n"
}

func TestForLoopBoundNextAmbiguous(t *testing.T) {
	t.Parallel()
	const a = "interface A {\n\tNext(mut self): ?int\n}\n\n"
	const b = "interface B {\n\tNext(mut self): ?int\n}\n\n"
	const k = "interface K {\n\tLen(&self): int\n}\n\n"
	runBodyCases(t, []bodyCase{
		{"two bounds", boundLoop(a+b, "A + B + Plain"), "E0206@11:11"},
		{"two bounds, the other order", boundLoop(a+b, "B + A + Plain"), "E0206@11:11"},
		// One bound declares Next: the loop calls it.
		{"one bound", boundLoop(a, "A + Plain"), ""},
		{"one interface listed twice", boundLoop(a, "A + A + Plain"), ""},
		{"one bound declares it", boundLoop(a+k, "A + K + Plain"), ""},
	})
}
