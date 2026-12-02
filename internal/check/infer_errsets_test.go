// Why: a generic call infers its type arguments from the arguments, and an
// argument accepted there must be one the instantiated parameter accepts:
// a function whose error set differs from the fn type it is passed as is
// called with the wrong error-union layout.
// What: TestInferErrorSets.
// How: checks calls, constructions and method calls whose arguments differ
// from the parameter only in an error set (a fn type's, one nested in a fn
// parameter, one held as a generic argument) by inference and in brackets,
// and checks that the valid forms (the same set, the same set in another
// order, an outer E!T widening) stay clean.

package check

import (
	"strconv"
	"strings"
	"testing"
)

// errSetsPre declares two errors and three functions over int: one failing
// with B, one with A, one that cannot fail.
const errSetsPre = "error A\nerror B\nBound(n: int): B!int {\n\treturn n\n}\nOk(n: int): A!int {\n\treturn n\n}\nPure(n: int): int {\n\treturn n\n}\n"

// posOf is the "line:col" of the last occurrence of needle in src.
func posOf(t *testing.T, src, needle string) string {
	t.Helper()
	i := strings.LastIndex(src, needle)
	if i < 0 {
		t.Fatalf("%q not in source", needle)
	}
	line := 1 + strings.Count(src[:i], "\n")
	col := i - strings.LastIndex(src[:i], "\n")
	return strconv.Itoa(line) + ":" + strconv.Itoa(col)
}

func TestInferErrorSets(t *testing.T) {
	t.Parallel()
	const (
		invoke  = "Invoke[T](f: fn(T): A!int, x: T): int { return 0 }\n"
		invoke2 = "Invoke2[T](x: T, f: fn(T): A!int): int { return 0 }\n"
		run     = "Run[T](f: fn(T): int, x: T): int { return 0 }\n"
		wide    = "Wide[T](f: fn(T): (A | B)!int, x: T): int { return 0 }\n"
		outer   = "Outer[T](h: fn(fn(T): A!int), x: T): int { return 0 }\nTakeB(g: fn(int): B!int) {\n}\nTakeA(g: fn(int): A!int) {\n}\n"
		pick    = "Pick[T](f: fn(T): A, x: T): int { return 0 }\nMkB(n: int): B {\n\treturn B\n}\nMkA(n: int): A {\n\treturn A\n}\n"
		pair    = "struct P[T, U] {\n\ta: T\n\tb: U\n}\nTake[T](p: P[T, A]): int { return 0 }\n"
		box     = "struct Box[T] {\n\tf: fn(T): A!int\n\tx: T\n}\n"
		meth    = "struct S {\n\tn: int\n}\nS.Run[U](&self, f: fn(U): A!int, u: U): int { return 0 }\n"
		either  = "Either(n: int): (B | A)!int {\n\treturn n\n}\n"
		// Later's U is bound after f; ByErr's E only by its last argument.
		later    = "Later[T, U](f: fn(T): A!int, x: T, u: U): int { return 0 }\n"
		setParam = "ByErr[E, T](f: fn(T): E!int, x: T, e: E): int { return 0 }\n"
	)
	cases := []struct {
		name, defs, body string
		// at is the text E0301 is reported at (its last occurrence), ""
		// for a clean call.
		at string
	}{
		{"fn error set differs", invoke, "\treturn Invoke(Bound, 7)\n", "Bound, 7)"},
		{"fn error set differs in brackets", invoke, "\treturn Invoke[int](Bound, 7)\n", "Bound, 7)"},
		{"fn error set differs after a late literal", invoke2, "\treturn Invoke2(7, Bound)\n", "Bound)"},
		{"same fn error set", invoke, "\treturn Invoke(Ok, 7)\n", ""},
		{"same fn error set after a late literal", invoke2, "\treturn Invoke2(7, Ok)\n", ""},
		{"fallible fn for an infallible fn type", run, "\treturn Run(Bound, 7)\n", "Bound, 7)"},
		{"fallible fn for an infallible fn type in brackets", run, "\treturn Run[int](Bound, 7)\n", "Bound, 7)"},
		{"infallible fn for a fallible fn type", invoke, "\treturn Invoke(Pure, 7)\n", "Pure, 7)"},
		{"infallible fn for an infallible fn type", run, "\treturn Run(Pure, 7)\n", ""},
		{"no widening inside a fn type", wide, "\treturn Wide(Ok, 7)\n", "Ok, 7)"},
		{"no widening inside a fn type in brackets", wide, "\treturn Wide[int](Ok, 7)\n", "Ok, 7)"},
		{"same set in another order", wide, "\treturn Wide(Either, 7)\n", ""},
		{"fn type nested in a fn parameter", outer, "\treturn Outer(TakeB, 7)\n", "TakeB, 7)"},
		{"fn type nested in a fn parameter in brackets", outer, "\treturn Outer[int](TakeB, 7)\n", "TakeB, 7)"},
		{"same fn type nested in a fn parameter", outer, "\treturn Outer(TakeA, 7)\n", ""},
		{"error set as a fn result", pick, "\treturn Pick(MkB, 7)\n", "MkB, 7)"},
		{"same error set as a fn result", pick, "\treturn Pick(MkA, 7)\n", ""},
		{"error set as a generic argument", pair, "\treturn Take(P(a: 1, b: B))\n", "P(a: 1, b: B))"},
		{"same error set as a generic argument", pair, "\treturn Take(P(a: 1, b: A))\n", ""},
		{"construction", box, "\tb := Box(f: Bound, x: 7)\n\treturn b.x\n", "Bound, x: 7)"},
		{"same set in a construction", box, "\tb := Box(f: Ok, x: 7)\n\treturn b.x\n", ""},
		{"method's own generic", meth, "\ts := S(n: 1)\n\treturn s.Run(Bound, 7)\n", "Bound, 7)"},
		{"same set in a method's own generic", meth, "\ts := S(n: 1)\n\treturn s.Run(Ok, 7)\n", ""},
		// A slot still unbound when the fn type is met: the set is
		// judged once every argument is bound.
		{"wider fn error set while a slot is open", later, "\treturn Later(Either, 7, 1)\n", "Either, 7, 1)"},
		{"same fn error set while a slot is open", later, "\treturn Later(Ok, 7, 1)\n", ""},
		{"error-set parameter bound by a later argument", setParam, "\treturn ByErr(Bound, 7, B)\n", ""},
		{"error-set parameter bound to another set", setParam, "\treturn ByErr(Bound, 7, A)\n", "Bound, 7, A)"},
		{"error-set parameter in brackets", setParam, "\treturn ByErr[B, int](Bound, 7, B)\n", ""},
		{"error-set parameter in brackets, other set", setParam, "\treturn ByErr[A, int](Bound, 7, A)\n", "Bound, 7, A)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			src := errSetsPre + tc.defs + either + "F(): int {\n" + tc.body + "}\n"
			want := ""
			if tc.at != "" {
				want = "E0301@" + posOf(t, src, tc.at)
			}
			checkBody(t, newWorld(t, true), want, src)
		})
	}
	t.Run("cross-module", func(t *testing.T) {
		t.Parallel()
		lib := "export error E\nexport Invoke[T](f: fn(T): E!int, x: T): int { return 0 }\n"
		for _, c := range []struct{ fn, at string }{
			{"Bound(n: int): B!int {\n\treturn n\n}\n", "Bound, 7)"},
			{"Bound(n: int): lib.E!int {\n\treturn n\n}\n", ""},
		} {
			src := "import lib\nerror B\n" + c.fn + "F(): int {\n\treturn lib.Invoke(Bound, 7)\n}\n"
			want := ""
			if c.at != "" {
				want = "E0301@" + posOf(t, src, c.at)
			}
			w := newWorld(t, true)
			w.add("lib", opt{}, lib)
			checkBody(t, w, want, src)
		}
	})
}
