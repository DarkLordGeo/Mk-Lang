// Why: a fn literal written inside `if T is X` is typed under the
// narrowing of the branches that hold it, found apart from the enclosing
// unit; it must take only the narrowings the enclosing unit takes. A
// narrowing of T to T itself would make T meet every bound inside the
// literal (a linear value passed where Plain is asked), and one to a type
// naming T, or to a non-set for a set, would leave the literal's types
// unable to substitute.
// What: TestLiteralNarrowing.
// How: body cases compared by code and position, a literal under each
// branch form isBranch judges.

package check

import (
	"testing"
)

func TestLiteralNarrowing(t *testing.T) {
	t.Parallel()
	const g = gPlainSend                      // lines 1-6
	const shr = "S[V: Share](v: &V) {\n}\n\n" // lines 7-9 after g
	runBodyCases(t, []bodyCase{
		// T is T narrows nothing: T keeps its bounds in the literal too.
		{"T is T plain", g + "F[T](x: T) {\n\tif T is T {\n\t\tf := fn(y: T) {\n\t\t\tG(y)\n\t\t}\n\t\tf(x)\n\t\treturn\n\t}\n\tPanic(\"no\")\n}\n", "E0701@10:4"},
		{"T is T send", g + "F[T](x: T) {\n\tif T is T {\n\t\tf := fn(y: T) {\n\t\t\tH(y)\n\t\t}\n\t\tf(x)\n\t\treturn\n\t}\n\tPanic(\"no\")\n}\n", "E0701@10:4"},
		{"T is T share", g + shr + "F[T](x: &T) {\n\tif T is T {\n\t\tf := fn(y: &T) {\n\t\t\tS(y)\n\t\t}\n\t\tf(x)\n\t}\n}\n", "E0701@13:4"},
		{"T is T nested literal", g + "F[T](x: T) {\n\tif T is T {\n\t\tf := fn(y: T) {\n\t\t\th := fn(z: T) {\n\t\t\t\tG(z)\n\t\t\t}\n\t\t\th(y)\n\t\t}\n\t\tf(x)\n\t\treturn\n\t}\n\tPanic(\"no\")\n}\n", "E0701@11:5"},
		{"T is T bounded", g + "F[T: Plain](x: T) {\n\tif T is T {\n\t\tf := fn(y: T) {\n\t\t\tG(y)\n\t\t}\n\t\tf(x)\n\t}\n}\n", ""},
		{"chain back to T", g + "F[T, U](x: T) {\n\tif T is U {\n\t\tif U is T {\n\t\t\tf := fn(y: T) {\n\t\t\t\tG(y)\n\t\t\t}\n\t\t\tf(x)\n\t\t\treturn\n\t\t}\n\t}\n\tPanic(\"no\")\n}\n", "E0701@11:5"},
		{"chain back to T, U side", g + "F[T, U](x: U) {\n\tif T is U {\n\t\tif U is T {\n\t\t\tf := fn(y: U) {\n\t\t\t\tG(y)\n\t\t\t}\n\t\t\tf(x)\n\t\t\treturn\n\t\t}\n\t}\n\tPanic(\"no\")\n}\n", "E0701@11:5"},
		{"chain bounded", g + "F[T: Plain, U: Plain](x: T) {\n\tif T is U {\n\t\tif U is T {\n\t\t\tf := fn(y: T) {\n\t\t\t\tG(y)\n\t\t\t}\n\t\t\tf(x)\n\t\t}\n\t}\n}\n", ""},
		// A rejected branch narrows nothing in its literals: T stays T. A
		// literal that captures has the enclosing unit read again, once per
		// pass, so its `is` diagnostic comes twice here (mk check reports
		// it once).
		{"T is ?T literal", "F[T: Plain](x: T) {\n\tif T is ?T {\n\t\tf := fn(y: T) {\n\t\t\tz: ?T = some(y)\n\t\t\t_ = z\n\t\t}\n\t\tf(x)\n\t}\n}\n", "E0701@2:7"},
		{"T is fn(): T!void literal", g + "F[T](x: T) {\n\tif T is fn(): T!void {\n\t\tf := fn(y: T) {\n\t\t\tG(y)\n\t\t}\n\t}\n}\n", "E0701@10:4 E0701@8:7"},
		{"E is E!int literal", "F[E](x: &E) {\n\tif E is E!int {\n\t\tf := fn(y: &E) {\n\t\t\tz: &E = y\n\t\t\t_ = z\n\t\t}\n\t\tf(x)\n\t}\n}\n", "E0701@2:7"},
		{"set parameter literal", "F[E](f: fn(): E!int): int {\n\tif E is int {\n\t\th := fn(): int {\n\t\t\tg := f\n\t\t\t_ = g\n\t\t\treturn 1\n\t\t}\n\t\treturn h()\n\t}\n\treturn 0\n}\n", "E0701@2:7 E0701@2:7"},
		{"set parameter literal, chain", "F[E, U](f: fn(): E!int): int {\n\tif E is U {\n\t\tif U is int {\n\t\t\th := fn(): int {\n\t\t\t\tg := f\n\t\t\t\t_ = g\n\t\t\t\treturn 1\n\t\t\t}\n\t\t\treturn h()\n\t\t}\n\t}\n\treturn 0\n}\n", "E0701@3:8 E0701@3:8"},
		// A branch that holds still narrows its literals.
		{"int narrows the literal", "F[T: Plain](x: T): T {\n\tif T is int {\n\t\tf := fn(y: T): T {\n\t\t\treturn y + 1\n\t\t}\n\t\treturn f(x)\n\t}\n\treturn x\n}\n", ""},
		{"set narrows the literal", "error A\n\nF[E](f: fn(): E!int): int {\n\tif E is A {\n\t\th := fn(g: fn(): E!int): int {\n\t\t\tk: fn(): A!int = g\n\t\t\t_ = k\n\t\t\treturn 1\n\t\t}\n\t\treturn h(f)\n\t}\n\treturn 0\n}\n", ""},
		{"bare set narrows the literal", "error A\n\nF[E](x: &E) {\n\tif E is E | A {\n\t\tf := fn(y: &E) {\n\t\t\tz: &(E | A) = y\n\t\t\t_ = z\n\t\t}\n\t\tf(x)\n\t}\n}\n", ""},
	})
}
