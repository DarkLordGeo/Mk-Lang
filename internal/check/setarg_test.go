// Why: a type parameter its declaration writes as an error (`fn(): E!int`
// in a signature, a field or an alias) is an error set in every instance,
// so an argument that is no set gives that declaration no instance; the
// substitution that would build one failed inside the compiler.
// What: TestSetParamArgument: brackets of a call and of a fn value, a type
// expression, a construction and an alias given a type that is no set are
// E0701 at the argument's use; a set, an error set alias and a type
// parameter are accepted, and so is a parameter named in a set only by the
// callee's body, which is judged per instance.
// How: body cases compared by code and position.

package check

import "testing"

func TestSetParamArgument(t *testing.T) {
	t.Parallel()
	// Lines 1-21; a case's first line is 22.
	const decls = "error A\n\nstruct W[E] {\n\tf: fn(): E!int\n}\n\ntype R[E] = E!int\n\nH[E](f: fn(): E!int): int {\n\treturn 0\n}\n\nTwo(): int {\n\treturn 2\n}\n\nOne(): A!int {\n\treturn 1\n}\n\nG[E](x: &E): int {\n"
	const g = "\tif E is E | A {\n\t\treturn 1\n\t}\n\treturn 0\n}\n\n" // lines 22-27
	runBodyCases(t, []bodyCase{
		{"call brackets", decls + g + "F(): int {\n\treturn H[int](Two)\n}\n", "E0701@29:9"},
		{"fn value brackets", decls + g + "F(): int {\n\th := H[bool]\n\t_ = h\n\treturn 0\n}\n", "E0701@29:7"},
		{"type expression", decls + g + "F(): int {\n\tw: ?W[int] = none\n\t_ = w\n\treturn 0\n}\n", "E0701@29:6"},
		{"construction", decls + g + "F(): int {\n\tw := W[u8](f: Two)\n\t_ = w\n\treturn 0\n}\n", "E0701@29:7"},
		{"alias", decls + g + "F(): int {\n\tr: ?R[int] = none\n\t_ = r\n\treturn 0\n}\n", "E0701@29:6"},
		{"parameter type", decls + g + "F(w: &W[int]): int {\n\treturn 0\n}\n", "E0701@28:7"},
		// Accepted: a set, an alias of one, a type parameter, and a
		// parameter only the callee's body names in a set.
		{"set", decls + g + "F(): int {\n\tw: ?W[A] = none\n\t_ = w\n\treturn H[A](One)\n}\n", ""},
		{"set alias", decls + g + "type S = A\n\nF(): int {\n\tr: ?R[S] = none\n\t_ = r\n\treturn H[S](One)\n}\n", ""},
		{"type parameter", decls + g + "F[T](f: fn(): T!int): int {\n\tw: ?W[T] = none\n\t_ = w\n\treturn H[T](f)\n}\n", ""},
		{"body only", decls + g + "F(): int {\n\ta := 1\n\treturn G(&a)\n}\n", ""},
	})
}
