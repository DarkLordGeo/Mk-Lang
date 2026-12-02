// Why: `if T is X` narrows T to X, and a narrowing must never reach a type
// that names T inside an error set (`E!int` holding E), nor put a type that
// is not an error set where T stands as an error set (`fn(): E!int`, E
// narrowed to int); both made the substitution fail. A bound of a
// parameter read by a loop or a fields visit names the narrowed parameter
// as the branch reads it.
// What: TestIfTypeIsSelfInErrorSet, TestIfTypeIsSetParam and
// TestNarrowedLoopBounds.
// How: body cases compared by code and position: every position an error
// set can hold the subject in (an error union's set, a fn type's set, a
// set under a constructor, a chain of branches), every position the
// subject can stand as a set in (parameters, result, bounds, an owner's
// fields, the body, an enclosing narrowing), and the forms that stay
// accepted (a set, another parameter, a set naming the subject itself).

package check

import "testing"

func TestIfTypeIsSelfInErrorSet(t *testing.T) {
	t.Parallel()
	const errA = "error A\n\n" // lines 1-2
	runBodyCases(t, []bodyCase{
		{"E is E!int", "F[E](x: E) {\n\tif E is E!int {\n\t\ty: E = x\n\t}\n}\n", "E0701@2:7"},
		{"E is ?(E!int)", "F[E](x: E) {\n\tif E is ?(E!int) {\n\t}\n}\n", "E0701@2:7"},
		{"E is (E | A)!int", errA + "F[E](x: E) {\n\tif E is (E | A)!int {\n\t}\n}\n", "E0701@4:7"},
		{"T is fn(): T!void", "F[T](x: T) {\n\tif T is fn(): T!void {\n\t}\n}\n", "E0701@2:7"},
		{"T is fn(int): T!int", "F[T](x: T) {\n\tif T is fn(int): T!int {\n\t}\n}\n", "E0701@2:7"},
		{"T is ?(T | A)", errA + "F[T](x: T) {\n\tif T is ?(T | A) {\n\t}\n}\n", "E0701@4:7"},
		{"T is []fn(): T!int", "F[T](x: T) {\n\tif T is []fn(): T!int {\n\t}\n}\n", "E0701@2:7"},
		{"U is E!int then E is U", "F[E, U](x: E): int {\n\tif U is E!int {\n\t\tif E is U {\n\t\t\treturn 1\n\t\t}\n\t}\n\treturn 0\n}\n", "E0701@3:8"},
		{"U is fn(): E!void then E is U", "F[E, U](x: E): int {\n\tif U is fn(): E!void {\n\t\tif E is U {\n\t\t\treturn 1\n\t\t}\n\t}\n\treturn 0\n}\n", "E0701@3:8"},
		// A set naming its subject among its members is a set: E is A | E
		// holds where A is in E, and narrows E to that set.
		{"E is E | A", errA + "F[E](x: E) {\n\tif E is E | A {\n\t\ty: E = x\n\t\tz: E | A = y\n\t}\n}\n", ""},
		{"E is A | E", errA + "F[E](f: fn(): E!int): int {\n\tif E is A | E {\n\t\tg: fn(): (A | E)!int = f\n\t\t_ = g\n\t}\n\treturn 0\n}\n", ""},
	})
}

func TestIfTypeIsSetParam(t *testing.T) {
	t.Parallel()
	const errA = "error A\n\n"                                 // lines 1-2
	const get = "interface Get[T] {\n\tValue(&self): T\n}\n\n" // lines 1-4
	const box = "struct S[E] {\n\tf: fn(): E!int\n}\n\n"       // lines 1-4
	const wrap = "struct W[E] {\n\tf: fn(): E!int\n}\n\n"      // lines 1-4
	runBodyCases(t, []bodyCase{
		// E stands as an error set: no type but a set or a parameter is E.
		{"fn parameter's set", "F[E](f: fn(): E!int): int {\n\tif E is int {\n\t\tg := f\n\t\th := g\n\t\treturn 1\n\t}\n\treturn 0\n}\n", "E0701@2:7"},
		{"fn parameter's set, struct X", "struct P {\n\tn: int\n}\n\nF[E](f: fn(): E!int): int {\n\tif E is P {\n\t\tg := f\n\t\treturn 1\n\t}\n\treturn 0\n}\n", "E0701@6:7"},
		{"fn parameter's set, optional X", "F[E](f: fn(): E!int): int {\n\tif E is ?int {\n\t\tg := f\n\t\treturn 1\n\t}\n\treturn 0\n}\n", "E0701@2:7"},
		{"fn parameter's set, error union X", errA + "F[E](f: fn(): E!int): int {\n\tif E is A!int {\n\t\tg := f\n\t\treturn 1\n\t}\n\treturn 0\n}\n", "E0701@4:7"},
		{"result's set", "F[E](x: int): E!int {\n\tif E is int {\n\t\treturn 1\n\t}\n\treturn 2\n}\n", "E0701@2:7"},
		{"set beside an error", errA + "F[E](f: fn(): (E | A)!int): int {\n\tif E is bool {\n\t\tg := f\n\t\treturn 1\n\t}\n\treturn 0\n}\n", "E0701@4:7"},
		{"bound's set", get + "F[E, U: Get[E!int]](u: &U): int {\n\tif E is int {\n\t\treturn 1\n\t}\n\treturn 0\n}\n", "E0701@6:7"},
		{"owner's field", box + "S[E].M(&self): int {\n\tif E is int {\n\t\tg := self.f\n\t\treturn 1\n\t}\n\treturn 0\n}\n", "E0701@6:7"},
		{"body only", "F[E](x: int): int {\n\tif E is int {\n\t\ty: ?(E!int) = none\n\t\treturn 1\n\t}\n\treturn 0\n}\n", "E0701@2:7"},
		{"body after the branch", "F[E](x: int): int {\n\tif E is int {\n\t\treturn 1\n\t}\n\ty: ?(E!int) = none\n\treturn 0\n}\n", "E0701@2:7"},
		{"body union", errA + "F[E](x: int): int {\n\tif E is int {\n\t\treturn 1\n\t}\n\ty: ?((E | A)!int) = none\n\treturn 0\n}\n", "E0701@4:7"},
		{"struct argument", wrap + "F[E](w: &W[E]): int {\n\tif E is int {\n\t\tg := w.f\n\t\treturn 1\n\t}\n\treturn 0\n}\n", "E0701@6:7"},
		{"struct argument nested", wrap + "struct Two[E] {\n\tw: W[E]\n}\n\nF[E](t: &Two[E]): int {\n\tif E is int {\n\t\treturn 1\n\t}\n\treturn 0\n}\n", "E0701@10:7"},
		{"enum argument", "enum V[E] {\n\tOne(f: fn(): E!int)\n\tTwo\n}\n\nF[E](v: &V[E]): int {\n\tif E is int {\n\t\treturn 1\n\t}\n\treturn 0\n}\n", "E0701@7:7"},
		{"recursive struct argument", "struct L[E] {\n\tnext: ?Box[L[E]]\n\tf: fn(): E!int\n}\n\nF[E](l: &L[E]): int {\n\tif E is int {\n\t\treturn 1\n\t}\n\treturn 0\n}\n", "E0701@7:7"},
		{"struct argument, no set field", "struct P[E] {\n\tv: E\n}\n\nF[E: Plain](p: &P[E]): E {\n\tif E is int {\n\t\treturn p.v + 1\n\t}\n\treturn p.v\n}\n", ""},
		{"recursive struct, no set field", "struct L[E] {\n\tnext: ?Box[L[E]]\n\tv: E\n}\n\nF[E](l: &L[E]): int {\n\tif E is int {\n\t\treturn l.v + 1\n\t}\n\treturn 0\n}\n", ""},
		// Through an enclosing narrowing: E is U there, so U stands as a set.
		{"chain to int", "F[E, U](f: fn(): E!int): int {\n\tif E is U {\n\t\tif U is int {\n\t\t\tg := f\n\t\t\treturn 1\n\t\t}\n\t}\n\treturn 0\n}\n", "E0701@3:8"},
		{"chain through a set", errA + "F[E, U](f: fn(): E!int): int {\n\tif E is U | A {\n\t\tif U is int {\n\t\t\treturn 1\n\t\t}\n\t}\n\treturn 0\n}\n", "E0701@5:8"},
		{"chain through a fn type", "F[T, E](x: T): int {\n\tif T is fn(): E!int {\n\t\tif E is int {\n\t\t\treturn 1\n\t\t}\n\t}\n\treturn 0\n}\n", "E0701@3:8"},
		{"chain through an error union", "F[T, E](x: T): int {\n\tif T is ?(E!int) {\n\t\tif E is bool {\n\t\t\treturn 1\n\t\t}\n\t}\n\treturn 0\n}\n", "E0701@3:8"},
		// Accepted: a set, another parameter, and a parameter no set names.
		{"set X", errA + "F[E](f: fn(): E!int): int {\n\tif E is A {\n\t\tg: fn(): A!int = f\n\t\t_ = g\n\t}\n\treturn 0\n}\n", ""},
		{"union X", errA + "error B\n\nF[E](f: fn(): E!int): int {\n\tif E is A | B {\n\t\tg: fn(): (A | B)!int = f\n\t\t_ = g\n\t}\n\treturn 0\n}\n", ""},
		{"parameter X", "F[E, U](f: fn(): E!int): int {\n\tif E is U {\n\t\tg: fn(): U!int = f\n\t\t_ = g\n\t}\n\treturn 0\n}\n", ""},
		{"chain to a set", errA + "F[E, U](f: fn(): E!int): int {\n\tif E is U {\n\t\tif U is A {\n\t\t\tg: fn(): A!int = f\n\t\t\t_ = g\n\t\t}\n\t}\n\treturn 0\n}\n", ""},
		{"other parameter is the set", "F[E, T: Plain](f: fn(): E!int, x: T): T {\n\tif T is int {\n\t\treturn x + 1\n\t}\n\treturn x\n}\n", ""},
		{"no set position", "F[T: Plain](x: T): T {\n\tif T is int {\n\t\treturn x + 1\n\t}\n\treturn x\n}\n", ""},
		{"error union value X", "F[T](x: T): int {\n\tif T is ?int {\n\t\treturn 1\n\t}\n\treturn 0\n}\n", ""},
	})
}

func TestNarrowedLoopBounds(t *testing.T) {
	t.Parallel()
	const it = "interface It[T] {\n\tNext(mut self): ?T\n}\n\n" // lines 1-4
	const get = "interface Get[T] {\n\tValue(&self): T\n}\n\n"
	runBodyCases(t, []bodyCase{
		{"for over a bound naming T", it + "F[T: Plain, U: Plain + It[T]](u: U): int {\n\tif T is int {\n\t\tvar s := 0\n\t\tfor v in u {\n\t\t\tn: int = v\n\t\t\ts = s + n\n\t\t}\n\t\treturn s\n\t}\n\treturn -1\n}\n", ""},
		{"for over a bound naming T, other type", it + "F[T: Plain, U: Plain + It[T]](u: U): int {\n\tif T is bool {\n\t\tvar s := 0\n\t\tfor v in u {\n\t\t\tn: int = v\n\t\t\ts = s + n\n\t\t}\n\t\treturn s\n\t}\n\treturn -1\n}\n", "E0301@9:13"},
		{"for over a bound naming T, outside", it + "F[T: Plain, U: Plain + It[T]](u: U): int {\n\tvar s := 0\n\tfor v in u {\n\t\tn: int = v\n\t\ts = s + n\n\t}\n\treturn s\n}\n", "E0301@8:12"},
		{"for through a chain", it + "F[T: Plain, V: Plain, U: Plain + It[T]](u: U): int {\n\tif T is V {\n\t\tif V is int {\n\t\t\tvar s := 0\n\t\t\tfor v in u {\n\t\t\t\tn: int = v\n\t\t\t\ts = s + n\n\t\t\t}\n\t\t\treturn s\n\t\t}\n\t}\n\treturn -1\n}\n", ""},
		{"fields bound naming T", get + "F[T, A: Plain + Fields[Get[T]]](a: A): int {\n\tif T is int {\n\t\tvar s := 0\n\t\tfor _, v in fields(&a) {\n\t\t\ts = s + v.Value()\n\t\t}\n\t\treturn s\n\t}\n\treturn 0\n}\n", ""},
	})
}
