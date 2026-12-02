// Why: `if T is X` with X naming T (`T is T`, `T is ?T`, a chain that comes
// back to T) once made a narrowing that every reader followed until the
// stack ran out; a const parameter tested with `is` left its branch
// unchecked; and a bound naming a narrowed parameter (U: Get[T] inside
// `if T is int`) disagreed with what the branch asks of U.
// What: TestIfTypeIsSelf, TestIfTypeIsConstSubject,
// TestNarrowedOwnBounds and TestSatisfiesCyclicNarrowing.
// How: body cases compared by code and position; then satisfies on a
// hand-built environment whose narrowing is a cycle, which must answer and
// return rather than recurse.

package check

import (
	"testing"

	"mk/internal/types"
)

// gPlainSend is lines 1-6: G asks Plain, H asks Send.
const gPlainSend = "G[V: Plain](v: V) {\n}\n\nH[V: Send](v: V) {\n}\n\n"

func TestIfTypeIsSelf(t *testing.T) {
	t.Parallel()
	const g = gPlainSend
	const box = "struct Box[V] {\n\tv: V\n}\n\n" // lines 7-10 after g
	runBodyCases(t, []bodyCase{
		// T is T holds and narrows nothing: T keeps its own bounds.
		{"T is T unbounded", g + "F[T](x: T) {\n\tif T is T {\n\t\tG(x)\n\t}\n}\n", "E0701@9:3"},
		{"T is T unbounded send", g + "F[T](x: T) {\n\tif T is T {\n\t\tH(x)\n\t}\n}\n", "E0701@9:3"},
		{"T is T plain", g + "F[T: Plain](x: T) {\n\tif T is T {\n\t\tG(x)\n\t}\n}\n", ""},
		{"T is T send", g + "F[T: Send](x: T) {\n\tif T is T {\n\t\tH(x)\n\t}\n}\n", ""},
		{"T is T twice", g + "F[T: Plain](x: T) {\n\tif T is T {\n\t\tif T is T {\n\t\t\tG(x)\n\t\t}\n\t}\n}\n", ""},
		{"T is T body still checked", "F[T](x: T) {\n\tif T is T {\n\t\ty: u8 = 300\n\t}\n}\n", "E0303@3:11"},
		{"T is T else still checked", "F[T](x: T) {\n\tif T is T {\n\t} else {\n\t\ty: u8 = 300\n\t}\n}\n", "E0303@4:11"},
		{"T is T after int", g + "F[T: Plain](x: T): T {\n\tif T is int {\n\t\tif T is T {\n\t\t\tG(x)\n\t\t\treturn x + 1\n\t\t}\n\t}\n\treturn x\n}\n", ""},
		{"T is T keeps T opaque", "F[T: Plain](x: T): T {\n\tif T is T {\n\t\treturn x + 1\n\t}\n\treturn x\n}\n", "E0703@3:14"},
		// X holding T inside a constructor never holds.
		{"T is ?T", g + "F[T: Plain](x: T) {\n\tif T is ?T {\n\t\tG(x)\n\t}\n}\n", "E0701@8:7"},
		{"T is []T", "F[T: Plain](x: T) {\n\tif T is []T {\n\t}\n}\n", "E0701@2:7"},
		{"T is &T", "F[T](x: T) {\n\tif T is &T {\n\t}\n}\n", "E0701@2:7"},
		{"T is [2]T", "F[T: Plain](x: T) {\n\tif T is [2]T {\n\t}\n}\n", "E0701@2:7"},
		{"T is fn(T): T", "F[T](x: T) {\n\tif T is fn(T): T {\n\t}\n}\n", "E0701@2:7"},
		{"T is fn(): ?T", "F[T](x: T) {\n\tif T is fn(): ?T {\n\t}\n}\n", "E0701@2:7"},
		{"T is Box[T]", g + box + "F[T](x: T) {\n\tif T is Box[T] {\n\t}\n}\n", "E0701@12:7"},
		{"T is Box[?T]", g + box + "F[T](x: T) {\n\tif T is Box[?T] {\n\t}\n}\n", "E0701@12:7"},
		// A rejected branch is not checked; the else branch and the code
		// after it keep T opaque and are checked.
		{"rejected branch body", "F[T](x: T) {\n\tif T is ?T {\n\t\ty: u8 = 300\n\t}\n}\n", "E0701@2:7"},
		{"rejected branch else", "F[T: Plain](x: T) {\n\tif T is ?T {\n\t} else {\n\t\ty := x + 1\n\t}\n}\n", "E0701@2:7 E0703@4:12"},
		{"rejected branch then else if", g + "F[T: Plain](x: T) {\n\tif T is ?T {\n\t} else if T is T {\n\t\tG(x)\n\t}\n}\n", "E0701@8:7"},
		{"rejected branch after", "F[T: Plain](x: T): T {\n\tif T is ?T {\n\t\treturn x\n\t}\n\treturn x + 1\n}\n", "E0701@2:7 E0703@5:13"},
		// Chains: X is read under the enclosing narrowing.
		{"T is U then U is T", g + "F[T: Plain, U: Plain](x: T) {\n\tif T is U {\n\t\tif U is T {\n\t\t\tG(x)\n\t\t}\n\t}\n}\n", ""},
		{"U is T then T is U", g + "F[T: Plain, U: Plain](x: T) {\n\tif U is T {\n\t\tif T is U {\n\t\t\tG(x)\n\t\t}\n\t}\n}\n", ""},
		{"T is U then U is T send", g + "F[T: Send, U: Send](x: T) {\n\tif T is U {\n\t\tif U is T {\n\t\t\tH(x)\n\t\t}\n\t}\n}\n", ""},
		// T is U there, and U has no Plain bound.
		{"chain keeps U's bounds", g + "F[T, U](x: T) {\n\tif T is U {\n\t\tif U is T {\n\t\t\tG(x)\n\t\t}\n\t}\n}\n", "E0701@10:4"},
		{"chain then int", g + "F[T: Plain, U: Plain](x: T): T {\n\tif T is U {\n\t\tif U is T {\n\t\t\tif U is int {\n\t\t\t\treturn x + 1\n\t\t\t}\n\t\t}\n\t}\n\treturn x\n}\n", ""},
		{"U is ?T then T is U", "F[T: Plain, U: Plain](x: T) {\n\tif U is ?T {\n\t\tif T is U {\n\t\t}\n\t}\n}\n", "E0701@3:8"},
		{"T is ?U then U is T", "F[T: Plain, U: Plain](x: T) {\n\tif T is ?U {\n\t\tif U is T {\n\t\t}\n\t}\n}\n", "E0701@3:8"},
		{"three steps back to T", "F[T: Plain, U: Plain, V: Plain](x: T) {\n\tif T is U {\n\t\tif U is V {\n\t\t\tif V is ?T {\n\t\t\t}\n\t\t}\n\t}\n}\n", "E0701@4:9"},
		{"three steps T is T", g + "F[T: Plain, U: Plain, V: Plain](x: T) {\n\tif T is U {\n\t\tif U is V {\n\t\t\tif V is T {\n\t\t\t\tG(x)\n\t\t\t}\n\t\t}\n\t}\n}\n", ""},
		// A method of a generic owner tests its own parameter.
		{"owner T is ?T", "struct P[T] {\n\tv: T\n}\n\nP[T].F(&self) {\n\tif T is ?T {\n\t}\n}\n", "E0701@6:7"},
		{"owner T is T", "struct P[T: Plain] {\n\tv: T\n}\n\nP[T].F(&self): T {\n\tif T is T {\n\t\treturn self.v\n\t}\n\treturn self.v\n}\n", ""},
	})
}

func TestIfTypeIsConstSubject(t *testing.T) {
	t.Parallel()
	const buf = "struct Buf[const N: int] {\n\tb: [N]u8\n}\n\n" // lines 1-4
	runBodyCases(t, []bodyCase{
		// The branch is not checked: one diagnostic, at the name.
		{"function const", "F[const N: int]() {\n\tif N is int {\n\t\ty: u8 = 300\n\t}\n}\n", "E0201@2:5"},
		{"function const with type", "F[T, const N: int](x: T) {\n\tif N is T {\n\t}\n}\n", "E0201@2:5"},
		{"owner const", buf + "Buf[N].F(&self) {\n\tif N is int {\n\t\ty: u8 = 300\n\t}\n}\n", "E0201@6:5"},
		{"const in else if", "F[T, const N: int](x: T) {\n\tif T is int {\n\t} else if N is int {\n\t}\n}\n", "E0201@3:12"},
		{"fn literal in the branch", "F[const N: int]() {\n\tif N is int {\n\t\tf := fn(): int { return N }\n\t}\n}\n", "E0201@2:5"},
		// Controls: a type parameter beside a const one narrows as before.
		{"type beside const", "F[T: Plain, const N: int](x: T): T {\n\tif T is int {\n\t\treturn x + N\n\t}\n\treturn x\n}\n", ""},
		{"not a parameter", "F() {\n\tif Q is int {\n\t}\n}\n", "E0201@2:5"},
	})
}

func TestNarrowedOwnBounds(t *testing.T) {
	t.Parallel()
	const get = "interface Get[T] {\n\tValue(&self): T\n}\n\n" // lines 1-4
	const put = "interface Put[T] {\n\tSet(&self, v: T): int\n}\n\n"
	const want = "W[V: Get[int]](v: &V): int {\n\treturn v.Value()\n}\n\n" // lines 5-8 after get
	runBodyCases(t, []bodyCase{
		{"method result", get + "F[T, U: Get[T]](x: &U): int {\n\tif T is int {\n\t\treturn x.Value() + 1\n\t}\n\treturn 0\n}\n", ""},
		{"method result outside", get + "F[T, U: Get[T]](x: &U): int {\n\tif T is int {\n\t\treturn 0\n\t}\n\treturn x.Value() + 1\n}\n", "E0703@9:21"},
		{"method result in else", get + "F[T, U: Get[T]](x: &U): int {\n\tif T is int {\n\t\treturn 0\n\t} else {\n\t\treturn x.Value() + 1\n\t}\n}\n", "E0703@9:22"},
		{"method result nested arg", get + "F[T, U: Get[?T]](x: &U): int {\n\tif T is int {\n\t\treturn (x.Value() else { 7 }) + 1\n\t}\n\treturn 0\n}\n", ""},
		{"method parameter", put + "F[T, U: Put[T]](x: &U): int {\n\tif T is int {\n\t\treturn x.Set(5)\n\t}\n\treturn 0\n}\n", ""},
		{"method parameter mismatch", put + "F[T, U: Put[T]](x: &U): int {\n\tif T is bool {\n\t\treturn x.Set(5)\n\t}\n\treturn 0\n}\n", "E0301@7:16"},
		{"method through a chain", get + "F[T, V, U: Get[T]](x: &U): int {\n\tif T is V {\n\t\tif V is int {\n\t\t\treturn x.Value() + 1\n\t\t}\n\t}\n\treturn 0\n}\n", ""},
		{"bound", get + want + "F[T, U: Get[T]](x: &U): int {\n\tif T is int {\n\t\treturn W(x)\n\t}\n\treturn 0\n}\n", ""},
		{"bound outside", get + want + "F[T, U: Get[T]](x: &U): int {\n\tif T is int {\n\t\treturn 0\n\t}\n\treturn W(x)\n}\n", "E0701@13:9"},
		{"bound other type", get + want + "F[T, U: Get[T]](x: &U): int {\n\tif T is i64 {\n\t\treturn W(x)\n\t}\n\treturn 0\n}\n", "E0701@11:10"},
		{"bound through a chain", get + want + "F[T, V, U: Get[T]](x: &U): int {\n\tif T is V {\n\t\tif V is int {\n\t\t\treturn W(x)\n\t\t}\n\t}\n\treturn 0\n}\n", ""},
		{"bound explicit", get + want + "F[T, U: Get[T]](x: &U): int {\n\tif T is int {\n\t\treturn W[U](x)\n\t}\n\treturn 0\n}\n", ""},
		{"bound written narrowed", get + "W[T, V: Get[T]](v: &V): T {\n\treturn v.Value()\n}\n\nF[T, U: Get[T]](x: &U): int {\n\tif T is int {\n\t\treturn W[int, U](x) + 1\n\t}\n\treturn 0\n}\n", ""},
		{"bound under T is T", get + want + "F[T, U: Get[T]](x: &U): int {\n\tif T is T {\n\t\treturn W(x)\n\t}\n\treturn 0\n}\n", "E0701@11:10"},
	})
}

// TestSatisfiesCyclicNarrowing: a narrowing that names its own parameter,
// directly or through another, answers instead of recursing.
func TestSatisfiesCyclicNarrowing(t *testing.T) {
	t.Parallel()
	h := newHand(t)
	iface := types.Bound{Kind: types.BoundInterface, Item: h.c.known.Cell}
	gen := []types.GenericParam{
		{Name: h.in.Intern("T"), Bounds: []types.Bound{iface}},
		{Name: h.in.Intern("U")},
	}
	p0, p1 := h.tab.Param(0), h.tab.Param(1)
	self := h.c.NewEnv(gen).Narrow(0, p0)
	if !h.c.satisfies(self, p0, iface, recorder{}) {
		t.Errorf("T narrowed to T: its own bound is not met")
	}
	if h.c.satisfies(self, p1, iface, recorder{}) {
		t.Errorf("U met T's bound")
	}
	cycle := h.c.NewEnv(gen).Narrow(0, p1).Narrow(1, p0)
	for _, b := range []types.Bound{iface, {Kind: types.BoundPlain}, {Kind: types.BoundSend}, {Kind: types.BoundShare}} {
		if h.c.satisfies(cycle, p0, b, recorder{}) {
			t.Errorf("T and U narrowed to each other met %+v", b)
		}
	}
}
