// Why: an error-set parameter that appears only inside error sets of a
// parameter type (`f: fn(int): E!int`) is bound by another argument, and
// the argument it types must be judged against the set it is bound to, as
// with the parameter written in brackets: a function of another set is
// called with the wrong error-union layout.
// What: TestInferSetParams.
// How: checks calls, constructions and method calls whose parameter types
// name an error-set parameter only in error sets (a fn type's set, a nested
// (E | A)!T, one inside a fn parameter, a Named argument, an optional and a
// slice), in both argument orders, by inference and in brackets, and a
// generic caller passing its own set parameter; valid forms stay clean.

package check

import "testing"

func TestInferSetParams(t *testing.T) {
	t.Parallel()
	const (
		peek  = "Peek(e: &A): int { return 0 }\n"
		wrap2 = "Wrap2[E](f: fn(int): E!int, s: fn(&E): int): int { return 0 }\nWrap2r[E](s: fn(&E): int, f: fn(int): E!int): int { return 0 }\n" + peek
		wrap  = "Wrap[E](f: fn(int): (E | A)!int, e: E): int { return 0 }\nWrapR[E](e: E, f: fn(int): (E | A)!int): int { return 0 }\n"
		wrap1 = "Wrap1[E](f: fn(int): E!int, e: E): int { return 0 }\nWrap1r[E](e: E, f: fn(int): E!int): int { return 0 }\n"
		apply = "Apply[E](s: fn(E): E!void): int { return 0 }\nSinkA(e: A): A!void {\n\tfail e\n}\nMixed(e: A): B!void {\n\tfail B\n}\n"
		only  = "Only[E](f: fn(int): E!int): int { return 0 }\n"
		box   = "struct Box2[E] {\n\tf: fn(int): E!int\n\te: E\n\tn: int\n}\nstruct BoxR[E] {\n\te: E\n\tf: fn(int): E!int\n\tn: int\n}\n"
		meth  = "struct S {\n\tn: int\n}\nS.Wrap[E](&self, f: fn(int): E!int, e: E): int { return 0 }\nS.WrapR[E](&self, e: E, f: fn(int): E!int): int { return 0 }\n"
		nest  = "Nest[E](h: fn(fn(int): E!int), e: E): int { return 0 }\nTakeA(g: fn(int): A!int) {\n}\nTakeP(g: fn(int): int) {\n}\n"
		held  = "struct Hold[F] {\n\tf: F\n}\nHeld[E](h: Hold[fn(int): E!int], e: E): int { return 0 }\n"
		opt   = "Opt[E](f: ?fn(int): E!int, e: E): int { return 0 }\n"
		many  = "Many[E](fs: []fn(int): E!int, e: E): int { return 0 }\n"
		gen   = wrap1 + "G[E](f: fn(int): E!int, e: E): int {\n\treturn Wrap1(f, e)\n}\nGr[E](f: fn(int): E!int, e: E): int {\n\treturn Wrap1r(e, f)\n}\n"
		gen2  = wrap1 + "G2[E](e: E): int {\n\treturn Wrap1(Ok, e)\n}\n"
		gen2r = wrap1 + "G2r[E](e: E): int {\n\treturn Wrap1r(e, Ok)\n}\n"
		cst   = "Cst[E](const f: fn(int): E!int, s: fn(&E): int): int { return 0 }\n" + peek
		genfn = wrap2 + "GenFn[T](x: T): A!int {\n\treturn 1\n}\nGenFnB[T](x: T): B!int {\n\treturn 1\n}\n"
	)
	cases := []struct {
		name, defs, body string
		// code is reported at at (its last occurrence); "" for a clean call.
		code, at string
	}{
		// The fn type's whole set is the parameter, bound by a later or an
		// earlier argument.
		{"infallible fn, set bound later", wrap2, "\treturn Wrap2(Pure, Peek)\n", "E0301", "Pure, Peek)"},
		{"infallible fn, set bound later, in brackets", wrap2, "\treturn Wrap2[A](Pure, Peek)\n", "E0301", "Pure, Peek)"},
		{"other set, set bound later", wrap2, "\treturn Wrap2(Bound, Peek)\n", "E0301", "Bound, Peek)"},
		{"same set, set bound later", wrap2, "\treturn Wrap2(Ok, Peek)\n", "", ""},
		{"infallible fn, set bound earlier", wrap2, "\treturn Wrap2r(Peek, Pure)\n", "E0301", "Pure)"},
		{"same set, set bound earlier", wrap2, "\treturn Wrap2r(Peek, Ok)\n", "", ""},
		{"set bound by a value later", wrap1, "\treturn Wrap1(Ok, A)\n", "", ""},
		{"set bound by a value later, in brackets", wrap1, "\treturn Wrap1[A](Ok, A)\n", "", ""},
		{"other set, set bound by a value later", wrap1, "\treturn Wrap1(Bound, A)\n", "E0301", "Bound, A)"},
		{"other set, set bound by a value later, in brackets", wrap1, "\treturn Wrap1[A](Bound, A)\n", "E0301", "Bound, A)"},
		{"infallible fn, set bound by a value later", wrap1, "\treturn Wrap1(Pure, A)\n", "E0301", "Pure, A)"},
		{"set bound by a value earlier", wrap1, "\treturn Wrap1r(A, Ok)\n", "", ""},
		{"infallible fn, set bound by a value earlier", wrap1, "\treturn Wrap1r(A, Pure)\n", "E0301", "Pure)"},
		// The parameter beside a known member.
		{"union with a known member, too small", wrap, "\treturn Wrap(Ok, B)\n", "E0301", "Ok, B)"},
		{"union with a known member, too small, in brackets", wrap, "\treturn Wrap[B](Ok, B)\n", "E0301", "Ok, B)"},
		{"union with a known member", wrap, "\treturn Wrap(Either, B)\n", "", ""},
		{"union with a known member, in brackets", wrap, "\treturn Wrap[B](Either, B)\n", "", ""},
		{"union with a known member, set first, too small", wrap, "\treturn WrapR(B, Ok)\n", "E0301", "Ok)"},
		{"union with a known member, set first", wrap, "\treturn WrapR(B, Either)\n", "", ""},
		// A fn type that binds its own set through its parameter.
		{"fn type binds its own set", apply, "\treturn Apply(SinkA)\n", "", ""},
		{"fn type binds its own set, in brackets", apply, "\treturn Apply[A](SinkA)\n", "", ""},
		{"fn type binds its own set, other result set", apply, "\treturn Apply(Mixed)\n", "E0301", "Mixed)"},
		{"fn type binds its own set, other result set, in brackets", apply, "\treturn Apply[A](Mixed)\n", "E0301", "Mixed)"},
		// Nothing binds the set: it is not read from an error set.
		{"set named only in a fn type's set", only, "\treturn Only(Ok)\n", "E0711", "Only(Ok)"},
		{"set named only in a fn type's set, in brackets", only, "\treturn Only[A](Ok)\n", "", ""},
		// Constructions, both field orders.
		{"construction, infallible fn", box, "\tb := Box2(f: Pure, e: A, n: 1)\n\treturn b.n\n", "E0301", "Pure, e: A, n: 1)"},
		{"construction, other set", box, "\tb := Box2(f: Bound, e: A, n: 1)\n\treturn b.n\n", "E0301", "Bound, e: A, n: 1)"},
		{"construction", box, "\tb := Box2(f: Ok, e: A, n: 1)\n\treturn b.n\n", "", ""},
		{"construction, set first, infallible fn", box, "\tb := BoxR(e: A, f: Pure, n: 1)\n\treturn b.n\n", "E0301", "Pure, n: 1)"},
		{"construction, set first", box, "\tb := BoxR(e: A, f: Ok, n: 1)\n\treturn b.n\n", "", ""},
		// A method's own generic, both orders.
		{"method, infallible fn", meth, "\ts := S(n: 1)\n\treturn s.Wrap(Pure, A)\n", "E0301", "Pure, A)"},
		{"method", meth, "\ts := S(n: 1)\n\treturn s.Wrap(Ok, A)\n", "", ""},
		{"method, set first, other set", meth, "\ts := S(n: 1)\n\treturn s.WrapR(A, Bound)\n", "E0301", "Bound)"},
		{"method, set first", meth, "\ts := S(n: 1)\n\treturn s.WrapR(A, Ok)\n", "", ""},
		// The set deeper in the parameter type.
		{"fn type inside a fn parameter", nest, "\treturn Nest(TakeP, A)\n", "E0301", "TakeP, A)"},
		{"fn type inside a fn parameter, in brackets", nest, "\treturn Nest[A](TakeP, A)\n", "E0301", "TakeP, A)"},
		{"same fn type inside a fn parameter", nest, "\treturn Nest(TakeA, A)\n", "", ""},
		{"fn type as a generic argument", held, "\treturn Held(Hold(f: Pure), A)\n", "E0301", "Hold(f: Pure), A)"},
		{"same fn type as a generic argument", held, "\treturn Held(Hold(f: Ok), A)\n", "", ""},
		{"same fn type as a generic argument, in brackets", held, "\treturn Held[A](Hold(f: Ok), A)\n", "", ""},
		{"optional fn, infallible", opt, "\treturn Opt(some(Pure), A)\n", "E0301", "Pure), A)"},
		{"optional fn, infallible, in brackets", opt, "\treturn Opt[A](some(Pure), A)\n", "E0301", "Pure), A)"},
		{"optional fn", opt, "\treturn Opt(some(Ok), A)\n", "", ""},
		{"optional fn, none", opt, "\treturn Opt(none, A)\n", "", ""},
		{"slice of fns, infallible", many, "\tps := [Pure]\n\treturn Many(ps[..], A)\n", "E0301", "ps[..], A)"},
		{"slice of fns", many, "\tfs := [Ok]\n\treturn Many(fs[..], A)\n", "", ""},
		{"slice of fns, in brackets", many, "\tfs := [Ok]\n\treturn Many[A](fs[..], A)\n", "", ""},
		// A generic caller passing its own set parameter.
		{"caller's own set", gen, "\treturn G(Ok, A) + Gr(Ok, A)\n", "", ""},
		{"caller's own set, fixed fn", gen2, "\treturn G2(A)\n", "E0301", "Ok, e)"},
		{"caller's own set first, fixed fn", gen2r, "\treturn G2r(A)\n", "E0301", "Ok)"},
		// A const fn parameter, and an instance of a generic fn.
		{"const fn parameter", cst, "\treturn Cst(Ok, Peek)\n", "", ""},
		{"const fn parameter, in brackets", cst, "\treturn Cst[A](Ok, Peek)\n", "", ""},
		{"const fn parameter, other set", cst, "\treturn Cst(Bound, Peek)\n", "E0301", "Bound, Peek)"},
		{"const fn parameter, other set, in brackets", cst, "\treturn Cst[A](Bound, Peek)\n", "E0301", "Bound, Peek)"},
		{"generic fn instance", genfn, "\treturn Wrap2(GenFn[int], Peek)\n", "", ""},
		{"generic fn instance, in brackets", genfn, "\treturn Wrap2[A](GenFn[int], Peek)\n", "", ""},
		{"generic fn instance, other set", genfn, "\treturn Wrap2(GenFnB[int], Peek)\n", "E0301", "GenFnB[int], Peek)"},
		{"generic fn instance, other set, in brackets", genfn, "\treturn Wrap2[A](GenFnB[int], Peek)\n", "E0301", "GenFnB[int], Peek)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			src := errSetsPre + "Either(n: int): (B | A)!int {\n\treturn n\n}\n" + tc.defs + "F(): int {\n" + tc.body + "}\n"
			want := ""
			if tc.code != "" {
				want = tc.code + "@" + posOf(t, src, tc.at)
			}
			checkBody(t, newWorld(t, true), want, src)
		})
	}
}
