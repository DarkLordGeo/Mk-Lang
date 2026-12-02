// Why: a fn literal written inside `if T is X` is typed under the
// narrowing of the branches that hold it, found apart from the enclosing
// unit; it must take only the narrowings the enclosing unit takes. A
// narrowing of T to T itself would make T meet every bound inside the
// literal (a linear value passed where Plain is asked), and one to a type
// naming T, or to a non-set for a set, would leave the literal's types
// unable to substitute.
// What: TestLiteralNarrowing and TestLiteralNarrowingFacts.
// How: body cases compared by code and position, a literal under each
// branch form isBranch judges; then FactsIn on an unbounded T, which must
// stay linear and not Send or Share, and narrowsTo, which must keep a
// narrowing of T to a type naming T out of every literal's Env.

package check

import (
	"testing"

	"mk/internal/types"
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
		{"set parameter in the literal's signature", "F[E](f: fn(): E!int): int {\n\tif E is int {\n\t\th := fn(g: fn(): E!int): int {\n\t\t\tk := g\n\t\t\t_ = k\n\t\t\treturn 1\n\t\t}\n\t\treturn h(f)\n\t}\n\treturn 0\n}\n", "E0701@2:7"},
		{"set parameter in the literal's body", "F[E](x: &E): int {\n\tif E is int {\n\t\th := fn(y: &E): int {\n\t\t\tz: ?(E!int) = none\n\t\t\t_ = z\n\t\t\t_ = y\n\t\t\treturn 1\n\t\t}\n\t\treturn h(x)\n\t}\n\treturn 0\n}\n", "E0701@2:7"},
		// A branch that holds still narrows its literals.
		{"int narrows the literal", "F[T: Plain](x: T): T {\n\tif T is int {\n\t\tf := fn(y: T): T {\n\t\t\treturn y + 1\n\t\t}\n\t\treturn f(x)\n\t}\n\treturn x\n}\n", ""},
		{"set narrows the literal", "error A\n\nF[E](f: fn(): E!int): int {\n\tif E is A {\n\t\th := fn(g: fn(): E!int): int {\n\t\t\tk: fn(): A!int = g\n\t\t\t_ = k\n\t\t\treturn 1\n\t\t}\n\t\treturn h(f)\n\t}\n\treturn 0\n}\n", ""},
		{"bare set narrows the literal", "error A\n\nF[E](x: &E) {\n\tif E is E | A {\n\t\tf := fn(y: &E) {\n\t\t\tz: &(E | A) = y\n\t\t\t_ = z\n\t\t}\n\t\tf(x)\n\t}\n}\n", ""},
	})
}

// TestLiteralNarrowingFacts: an unbounded T is linear, not Send and not
// Share; narrowsTo keeps a narrowing of T to T, or to a type naming T,
// out of a literal's Env, whose facts would follow it, and lets one to
// another parameter or a plain type through.
func TestLiteralNarrowingFacts(t *testing.T) {
	t.Parallel()
	h := newHand(t)
	gen := []types.GenericParam{{Name: h.in.Intern("T")}, {Name: h.in.Intern("U")}}
	p0, p1 := h.tab.Param(0), h.tab.Param(1)
	env := h.c.NewEnv(gen)
	f := h.c.FactsIn(env, p0)
	if f.Kind != types.Linear || f.Send || f.Share {
		t.Fatalf("unbounded T: %+v", f)
	}
	for _, x := range []types.TypeID{p0, h.tab.Optional(p0)} {
		if h.m.narrowsTo(nil, nil, env, 0, x) {
			t.Errorf("T narrowed to %s", h.tab.TypeString(x, gen))
		}
	}
	if !h.m.narrowsTo(nil, nil, env, 0, p1) || !h.m.narrowsTo(nil, nil, env, 0, types.Int) {
		t.Errorf("T is U or T is int narrows nothing")
	}
	chain := env.Narrow(0, p1)
	if h.m.narrowsTo(nil, nil, chain, 1, p1) {
		t.Errorf("U is U narrowed")
	}
}
