// Why: a generic fields loop hands its body every field of the type the
// loop's Fields[B] bound is met by. A C import's struct with a C function
// pointer field would give a generic body that narrows (`if T is ?fn`) a
// callable fn read from C memory, with no unsafe anywhere; the
// instantiation can come from a call, a fn value, a generic type, a method
// of one, or a call in a narrowed branch.
//
// What: TestE1101_CFnFieldsBound (each route that meets Fields[B] with such
// a struct, a concrete loop in a narrowed branch (E1101), a Print-shaped
// record (refused by its text), and the negatives: no fn, a nested struct,
// this module's own struct), TestE1101_CFnFieldsBoundBindingModule and
// TestE1101_CFnFieldsBoundNote (the diagnostic names the field).
//
// How: the C import module of cfnptr_escape_test.go (cFnSrc); each row
// checks one function against it, with the generic helpers of cFnGenSrc
// after it, and compares the sorted code@line:col list.

package check

import (
	"strings"
	"testing"

	"mk/internal/diag"
	"mk/internal/types"
)

// cFnGenSrc is Keep, which returns its argument when it is a ?fn, Visit,
// a generic fields loop that hands every field to Keep, and Box, a generic
// struct whose method runs Visit over its field.
const cFnGenSrc = `
Keep[T: Plain](x: T): ?fn(i32): i32 {
	if T is ?fn(i32): i32 {
		return x
	}
	return none
}

Visit[A: Fields[Plain] + Plain](x: A): ?fn(i32): i32 {
	for _, v in fields(&x) {
		g := Keep(*v)
		if !g.IsNone() {
			return g
		}
	}
	return none
}

struct Box[A: Fields[Plain] + Plain] {
	a: A
}

Box[A].Get(&self): ?fn(i32): i32 {
	return Visit(self.a)
}
`

func TestE1101_CFnFieldsBound(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, src, want string
	}{
		// Each way to instantiate Visit or Box with a C struct holding a fn.
		{"call", "F(c: cmod.CB): ?fn(i32): i32 {\n\treturn Visit(c)\n}\n", "E0701@5:9"},
		{"call alias field", "F(c: cmod.AB): ?fn(i32): i32 {\n\treturn Visit(c)\n}\n", "E0701@5:9"},
		{"call array field", "F(c: cmod.Arr): ?fn(i32): i32 {\n\treturn Visit(c)\n}\n", "E0701@5:9"},
		{"call explicit", "F(c: cmod.CB): ?fn(i32): i32 {\n\treturn Visit[cmod.CB](c)\n}\n", "E0701@5:9"},
		{"fn value", "F(c: cmod.CB): ?fn(i32): i32 {\n\tf := Visit[cmod.CB]\n\treturn f(c)\n}\n", "E0701@5:7"},
		{"generic struct literal", "F(c: cmod.CB): ?fn(i32): i32 {\n\tb := Box(a: c)\n\treturn b.Get()\n}\n", "E0701@5:7 E0701@6:9"},
		{"generic struct type", "F(b: &Box[cmod.CB]): ?fn(i32): i32 {\n\treturn b.Get()\n}\n", "E0701@4:7 E0701@5:9"},
		{"narrowed call", "F[T: Plain](x: T): ?fn(i32): i32 {\n\tif T is cmod.CB {\n\t\treturn Visit(x)\n\t}\n\treturn none\n}\n", "E0701@6:10"},
		{"narrowed call in fields loop", "Inner[T: Plain](x: T): ?fn(i32): i32 {\n\tif T is cmod.CB {\n\t\treturn Visit(x)\n\t}\n\treturn none\n}\n\nOuter[A: Fields[Plain] + Plain](h: A): ?fn(i32): i32 {\n\tfor _, v in fields(&h) {\n\t\tg := Inner(*v)\n\t\tif !g.IsNone() {\n\t\t\treturn g\n\t\t}\n\t}\n\treturn none\n}\n\nF(h: cmod.Holder): ?fn(i32): i32 {\n\treturn Outer(h)\n}\n", "E0701@6:10"},
		{"narrowed fields-bounded param", "F[T: Fields[Plain] + Plain](x: T) {\n\tif T is cmod.CB {\n\t\t_ = x\n\t}\n}\n", "E0701@5:7"},
		{"narrowed fields loop", "F[T: Plain](x: T) {\n\tif T is cmod.CB {\n\t\tfor _, v in fields(&x) {\n\t\t\t_ = v\n\t\t}\n\t}\n}\n", "E1101@6:23"},
		{"print-shaped record", "Log[A: Fields[Format] + Plain](const f: str, args: A) {\n}\n\nF(c: cmod.CB) {\n\tLog(\"x\", c)\n}\n", "E0706@8:6"},
		{"in unsafe", "F(c: cmod.CB): ?fn(i32): i32 {\n\tunsafe \"test\" {\n\t\treturn Visit(c)\n\t}\n}\n", "E0701@6:10"},
		{"other inner bound", "Each[A: Fields[Send] + Plain](x: A) {\n\tfor _, v in fields(&x) {\n\t\t_ = v\n\t}\n}\n\nF(c: cmod.CB) {\n\tEach(c)\n}\n", "E0701@11:2"},

		// Negatives.
		{"no fn", "F(c: cmod.NoFn): ?fn(i32): i32 {\n\treturn Visit(c)\n}\n", ""},
		{"no fn struct", "F(c: cmod.NoFn): ?fn(i32): i32 {\n\tb := Box(a: c)\n\treturn b.Get()\n}\n", ""},
		{"nested struct", "F(h: cmod.Holder): ?fn(i32): i32 {\n\treturn Visit(h)\n}\n", ""},
		{"own struct", "struct S {\n\texport f: ?fn(i32): i32\n}\n\nF(c: S): ?fn(i32): i32 {\n\treturn Visit(c)\n}\n", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, true)
			cm := w.add("cmod", opt{unsafe: true}, cFnSrc)
			cm.wantClean(t)
			w.cfg.CImport = func(id types.ModuleID) bool { return id == cm.id }
			checkBodyIn(t, w, opt{unsafe: true}, tc.want, "import cmod\n\n\n"+tc.src+cFnGenSrc)
		})
	}
}

// TestE1101_CFnFieldsBoundBindingModule: the binding module's own generic
// fields loops take its structs.
func TestE1101_CFnFieldsBoundBindingModule(t *testing.T) {
	t.Parallel()
	w := newWorld(t, true)
	var id types.ModuleID
	w.cfg.CImport = func(m types.ModuleID) bool { return m == id }
	b := w.add("cmod", opt{unsafe: true}, cFnSrc+cFnGenSrc+"\nUse(c: CB, a: AB, r: Arr): bool {\n\tb := Box(a: c)\n\treturn !Visit(c).IsNone() || !Visit(a).IsNone() || !Visit(r).IsNone() || !b.Get().IsNone()\n}\n")
	id = b.id
	b.wantClean(t)
	if ds := b.bodyDiags(t); len(ds) != 0 {
		t.Fatalf("binding module: %s", dump(w, ds))
	}
}

// TestE1101_CFnFieldsBoundNote: the bound failure says which field holds
// the C function pointer.
func TestE1101_CFnFieldsBoundNote(t *testing.T) {
	t.Parallel()
	w := newWorld(t, true)
	cm := w.add("cmod", opt{unsafe: true}, cFnSrc)
	cm.wantClean(t)
	w.cfg.CImport = func(id types.ModuleID) bool { return id == cm.id }
	b := w.add("m", opt{unsafe: true}, "import cmod\n\n\nF(c: cmod.AB): ?fn(i32): i32 {\n\treturn Visit(c)\n}\n"+cFnGenSrc)
	var found bool
	for _, d := range append(b.diags(), b.bodyDiags(t)...) {
		if d.Code != diag.E0701 {
			continue
		}
		found = true
		got := strings.Join(d.Alternatives, "\n")
		if !strings.Contains(got, "`f`") || !strings.Contains(got, "C function pointer") {
			t.Errorf("E0701 alternatives %q, want the field `f` named as a C function pointer", got)
		}
	}
	if !found {
		t.Fatal("no E0701")
	}
}
