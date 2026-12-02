// Why: mono adapts a call of a `Type.Name` function owned by an interface
// as a `Slice[T]` namespace function, so no other interface's such function
// may ever be called; a user interface has no namespace.
// What: TestUserInterfaceFunctionUnreachable over every call form of a
// function declared on a user interface, in its module and from another.
// How: each case declares `Seq[T].Count` (or `Shape.Twice`) beside an
// implementer and calls it one way; each is rejected where it is written.

package check

import (
	"testing"

	"mk/internal/diag"
)

// seqDecls is a user interface with Slice's method shapes, a function
// declared on it, and an implementer.
const seqDecls = "interface Seq[T] {\n\tItems(&self): []T\n\tItemsMut(mut self): mut []T\n}\n\n" +
	"Seq[T].Count(&self): int {\n\treturn self.Items().Len()\n}\n\n" +
	"struct Bag {\n\txs: [3]int\n}\n\n" +
	"impl Seq[int] for Bag {\n\tItems(&self): []int {\n\t\treturn self.xs[..]\n\t}\n\n\tItemsMut(mut self): mut []int {\n\t\treturn mut self.xs[..]\n\t}\n}\n\n"

// TestUserInterfaceFunctionUnreachable: a function declared on a user
// interface is no method of its implementers, of a slice, or of a type
// parameter bounded by the interface; the interface is no namespace for a
// call or a fn value; and in a non-generic interface's function, a call on
// self has no impl to call. Declared alone, and called only from another
// function on the interface, it checks clean.
func TestUserInterfaceFunctionUnreachable(t *testing.T) {
	t.Parallel()
	runBodyCases(t, []bodyCase{
		{"declared only", seqDecls + "F(b: &Bag): int {\n\treturn b.Items().Len()\n}\n", ""},
		{"called from another function on the interface", seqDecls + "Seq[T].Twice(&self): int {\n\treturn self.Count() * 2\n}\n", ""},
		{"method of an implementer", seqDecls + "F(b: &Bag): int {\n\treturn b.Count()\n}\n", "E0203@25:11"},
		{"method of a mut implementer", seqDecls + "F(b: mut Bag): int {\n\treturn b.Count()\n}\n", "E0203@25:11"},
		{"method of a slice", seqDecls + "F(xs: []int): int {\n\treturn xs.Count()\n}\n", "E0203@25:12"},
		{"method of an array", seqDecls + "F(xs: [3]int): int {\n\treturn xs.Count()\n}\n", "E0203@25:12"},
		{"method under the bound", seqDecls + "F[S: Seq[int]](s: &S): int {\n\treturn s.Count()\n}\n", "E0703@25:11"},
		{"namespace call", seqDecls + "F(b: &Bag): int {\n\treturn Seq[int].Count(b)\n}\n", "E0301@25:9"},
		{"fn value", seqDecls + "F(b: &Bag): int {\n\tf := Seq[int].Count\n\treturn f(b)\n}\n", "E0301@25:7"},
		{"interface as a parameter type", seqDecls + "F(s: &Seq[int]): int {\n\treturn s.Count()\n}\n", "E0301@24:7"},
		{"non-generic interface", "interface Shape {\n\tArea(&self): int\n}\n\nShape.Zero(&self): int {\n\treturn 0\n}\n\n" +
			"Shape.Twice(&self): int {\n\treturn self.Zero() + self.Area()\n}\n", "E0702@10:14 E0702@10:28"},
	})
}

// TestUserInterfaceFunctionUnreachableAcrossModules: the same from an
// importing module: the exported function on an exported interface is no
// method of the exported implementer and no namespace member.
func TestUserInterfaceFunctionUnreachableAcrossModules(t *testing.T) {
	t.Parallel()
	const lib = "export interface Seq[T] {\n\tItems(&self): []T\n}\n\n" +
		"export Seq[T].Count(&self): int {\n\treturn self.Items().Len()\n}\n\n" +
		"export struct Bag {\n\texport xs: [3]int\n}\n\n" +
		"impl Seq[int] for Bag {\n\tItems(&self): []int {\n\t\treturn self.xs[..]\n\t}\n}\n"
	for _, tc := range []bodyCase{
		{"method of an implementer", "import lib\n\nF(b: &lib.Bag): int {\n\treturn b.Count()\n}\n", "E0203@4:11"},
		{"namespace call", "import lib\n\nF(b: &lib.Bag): int {\n\treturn lib.Seq[int].Count(b)\n}\n", "E0301@4:9"},
		{"method under the bound", "import lib\n\nF[S: lib.Seq[int]](s: &S): int {\n\treturn s.Count()\n}\n", "E0703@4:11"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, true)
			w.add("lib", opt{}, lib)
			b := w.add("m", opt{}, tc.src)
			body := w.c.Check(b.m, b.item("F"))
			var ds []*diag.Diagnostic
			for _, d := range append(b.diags(), body.Diags...) {
				if d.Code != diag.E0208 {
					ds = append(ds, d)
				}
			}
			if got := codes(w, ds); got != tc.want {
				t.Fatalf("diagnostics %q, want %q", got, tc.want)
			}
		})
	}
}
