// Why: an impl for a builtin type (a slice, an optional, a reference, a
// scalar) has no declaring module of its own, so two std modules could each
// implement one interface for it, neither seeing the other, and which impl
// a bound met would depend on the importer.
// What: TestBuiltinImplHome (E0704 for an impl of another module's
// interface for a builtin type, clean in the interface's own module).
// How: builds std modules in the test world and compares codes.

package check

import (
	"testing"

	"mk/internal/diag"
)

func TestBuiltinImplHome(t *testing.T) {
	t.Parallel()
	const iface = "export interface I {\n\tM(&self): int\n}\n"
	const implFor = "impl a.I for []int {\n\tM(&self): int {\n\t\treturn 1\n\t}\n}\n"
	for _, tc := range []struct {
		name string
		// each module of the build after std.a, in order: path, std, text
		mods []struct {
			path string
			std  bool
			src  string
		}
		want map[string]string // codes per module path
	}{
		{name: "two sibling std modules", mods: []struct {
			path string
			std  bool
			src  string
		}{
			{"std.b", true, "import std.a\n\n" + implFor},
			{"std.c", true, "import std.a\n\n" + implFor},
		}, want: map[string]string{"std.b": "E0704@3:1", "std.c": "E0704@3:1"}},
		{name: "a std module and its importer", mods: []struct {
			path string
			std  bool
			src  string
		}{
			{"std.b", true, "import std.a\n\n" + implFor},
			{"std.c", true, "import std.a\nimport std.b\n\n" + implFor},
		}, want: map[string]string{"std.b": "E0704@3:1", "std.c": "E0704@4:1"}},
		{name: "an optional and a reference", mods: []struct {
			path string
			std  bool
			src  string
		}{
			{"std.b", true, "import std.a\n\nimpl a.I for ?int {\n\tM(&self): int {\n\t\treturn 1\n\t}\n}\n\nimpl[T] a.I for &T {\n\tM(&self): int {\n\t\treturn 1\n\t}\n}\n"},
		}, want: map[string]string{"std.b": "E0704@3:1 E0704@9:1"}},
		{name: "a scalar", mods: []struct {
			path string
			std  bool
			src  string
		}{
			{"std.b", true, "import std.a\n\nimpl a.I for u8 {\n\tM(&self): int {\n\t\treturn 1\n\t}\n}\n"},
		}, want: map[string]string{"std.b": "E0704@3:1"}},
		{name: "a user module", mods: []struct {
			path string
			std  bool
			src  string
		}{
			{"app", false, "import std.a\n\n" + implFor},
		}, want: map[string]string{"app": "E0704@3:1"}},
		{name: "a std type of another module is that module's", mods: []struct {
			path string
			std  bool
			src  string
		}{
			{"std.t", true, "export struct T {\n\tn: int\n}\n"},
			{"std.b", true, "import std.a\nimport std.t\n\nimpl a.I for t.T {\n\tM(&self): int {\n\t\treturn 1\n\t}\n}\n"},
		}, want: map[string]string{"std.t": "", "std.b": "E0704@4:1"}},
		{name: "a user interface for a builtin type", mods: []struct {
			path string
			std  bool
			src  string
		}{
			{"app", false, "interface J {\n\tM(&self): int\n}\n\nimpl J for []int {\n\tM(&self): int {\n\t\treturn 1\n\t}\n}\n\nimpl J for ?str {\n\tM(&self): int {\n\t\treturn 2\n\t}\n}\n"},
		}, want: map[string]string{"app": ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, true)
			a := w.add("std.a", opt{std: true}, iface+"\nimpl I for [4]int {\n\tM(&self): int {\n\t\treturn 0\n\t}\n}\n\nimpl I for int {\n\tM(&self): int {\n\t\treturn 0\n\t}\n}\n")
			a.wantClean(t)
			for _, m := range tc.mods {
				b := w.add(m.path, opt{std: m.std}, m.src)
				var ds []*diag.Diagnostic
				for _, d := range b.diags() {
					if d.Code != diag.E0208 { // an import kept only for order
						ds = append(ds, d)
					}
				}
				if got := codes(w, ds); got != tc.want[m.path] {
					t.Errorf("%s: diagnostics %q, want %q\n%s", m.path, got, tc.want[m.path], dump(w, b.diags()))
				}
			}
		})
	}
}
