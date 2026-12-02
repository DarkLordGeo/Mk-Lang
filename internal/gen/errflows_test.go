// Why: a generator that reflects over error sets and flows must splice
// types that read back as the same types: an error-set parameter of a
// generic instance, a per-field `from`, a pathed or multi-target `into` and
// a pathed store are all part of a type's identity.
// What: TestSpliceErrorSetParam, TestSpliceErrorSetParamNotASet,
// TestSpliceFnTypeFlows, TestSpliceFnTypeFlowsGeneric,
// TestSpliceFnTypeFlowsUnspelled, TestFnErrorSame and TestMethodHasFlows.
// How: mkWorld modules. A probe generator mirrors a struct of module lib
// into struct Mirror of module main, and each Mirror field's checked type
// must be the very type (one TypeID) of the hand-written field it mirrors.
// Same-module declarations are not used: the stage-4 view of a module's own
// declarations has no error-set parameters and no fn type flows.

package gen

import (
	"strings"
	"testing"

	"mk/internal/types"
)

// probeGen holds the probe generators: Mirror (struct Mirror with t's
// fields, each typed as spliced), Names (struct Names with t's field
// names, each an int, the types unread), ErrSame (const Same says whether the
// error of t's field f, a fn type, is the type of t's field e) and Flowing
// (enum Flowing with a variant per method of t that has flows).
const probeGen = `export Mirror(g: mut Gen, t: Type) {
    var body := g.Block()
    for f in t.Fields() {
        body.Add(quote {
            $(f.Name()): $(f.Type())
        })
    }
    g.Emit(quote {
        struct Mirror {
            $body
        }
    })
}

export Names(g: mut Gen, t: Type) {
    var body := g.Block()
    for f in t.Fields() {
        body.Add(quote {
            $(f.Name()): int
        })
    }
    g.Emit(quote {
        struct Names {
            $body
        }
    })
}

export ErrSame(g: mut Gen, t: Type) {
    fs := t.Fields()
    match fs[0].Type().FnError() {
        some(e) {
            if e.Same(fs[1].Type()) {
                g.Emit(quote {
                    const Same: bool = true
                })
            } else {
                g.Emit(quote {
                    const Same: bool = false
                })
            }
        }
        none {
            g.Fail("no error")
        }
    }
}

export Flowing(g: mut Gen, t: Type) {
    var body := g.Block()
    for m in t.Methods() {
        if m.HasFlows() {
            body.Add(quote {
                $(m.Name())
            })
        }
    }
    g.Emit(quote {
        enum Flowing {
            Sentinel
            $body
        }
    })
}
`

// mirrorWorld builds module lib from libSrc and module main with the gen
// line `gen probe.<line>`, returning main.
func mirrorWorld(t *testing.T, libSrc, line string) (*mkWorld, *mkMod) {
	t.Helper()
	w := newMkWorld(t)
	w.add("probe", false, map[string]string{"probe.mk": probeGen})
	w.add("lib", false, map[string]string{"lib.mk": libSrc})
	m := w.addLoose("main", false, map[string]string{"main.mk": "import lib\nimport probe\n\ngen probe." + line + "\n"})
	return w, m
}

// structFields are the checked fields of struct mod.name.
func structFields(t *testing.T, w *mkWorld, mod, name string) []types.FieldDecl {
	t.Helper()
	id, ok := w.items.ByKey(types.ItemKey(mod, name))
	if !ok {
		t.Fatalf("no item %s.%s", mod, name)
	}
	d, ok := w.items.Get(id).Decl.(*types.StructDecl)
	if !ok {
		t.Fatalf("%s.%s is not a checked struct", mod, name)
	}
	return d.Fields
}

// wantMirror checks that main generated with no diagnostic and that
// main.Mirror's fields are lib.<want>'s, name for name and type for type.
func wantMirror(t *testing.T, w *mkWorld, m *mkMod, want string) {
	t.Helper()
	if len(m.diags) > 0 {
		text := ""
		if m.gen != nil {
			text = m.gen.Text()
		}
		t.Fatalf("main: want no diagnostics, got:\n%s%s", w.dump(m.diags), text)
	}
	got, exp := structFields(t, w, "main", "Mirror"), structFields(t, w, "lib", want)
	if len(got) != len(exp) {
		t.Fatalf("Mirror has %d fields, lib.%s %d:\n%s", len(got), want, len(exp), m.gen.Text())
	}
	for i := range got {
		if got[i].Name != exp[i].Name || got[i].Type != exp[i].Type {
			t.Errorf("field %s: spliced %s, want lib.%s's %s:\n%s", w.in.Str(got[i].Name),
				w.tab.TypeString(got[i].Type, nil), want, w.tab.TypeString(exp[i].Type, nil), m.gen.Text())
		}
	}
}

// wantFail checks that main's gen line failed with E0901 naming msg and
// kept no output.
func wantFail(t *testing.T, w *mkWorld, m *mkMod, msg string) {
	t.Helper()
	for _, d := range m.diags {
		if d.Code.String() == "E0901" && strings.Contains(d.Message, msg) {
			if m.gen != nil && m.gen.File != nil {
				t.Fatalf("a failed run kept its output:\n%s", m.gen.Text())
			}
			return
		}
	}
	text := ""
	if m.gen != nil {
		text = m.gen.Text()
	}
	t.Fatalf("want E0901 %q, got:\n%s%s", msg, w.dump(m.diags), text)
}

// errParamFields are struct fields over the error set E, with E written
// as given.
func errParamFields(e string) string {
	return strings.NewReplacer("{E}", e).Replace(`    export run: fn(): {E}!void
    export res: {E}!int
    export both: fn(x: int): {E} | Worse!int
    export opt: ?fn(): {E}!int
    export arr: [2]fn(): {E}!void
    export rf: &fn(e: {E}): {E}!int
    export inner: Inner[{E}]
    export rec: (a: fn(): {E}!void, b: int)
    export plain: ?({E})
`)
}

// TestSpliceErrorSetParam: the fields of a generic instance whose type
// argument is an error set splice as the instance's field types, the
// error-set parameter replaced by the argument's members in every error
// union, error set and fn type, nested or not, duplicates merged.
func TestSpliceErrorSetParam(t *testing.T) {
	lib := `export error Bad

export error Worse

export error Third

export struct Inner[E] {
    export f: fn(): E!int
}

export struct Holder[E] {
` + errParamFields("E") + `}

export struct Two[E, F] {
    export f: fn(): E | F!void
    export g: E | F!int
}

export struct WantBad {
` + errParamFields("Bad") + `}

export struct WantUnion {
` + errParamFields("Bad | Third") + `}

export struct WantWorse {
` + errParamFields("Worse") + `}

export struct WantTwo {
    export f: fn(): Bad | Third!void
    export g: Bad | Third!int
}
`
	for _, c := range []struct{ name, arg, want string }{
		{"one error", "lib.Holder[lib.Bad]", "WantBad"},
		{"a set", "lib.Holder[lib.Bad | lib.Third]", "WantUnion"},
		{"merged with a member", "lib.Holder[lib.Worse]", "WantWorse"},
		{"two parameters", "lib.Two[lib.Third, lib.Bad]", "WantTwo"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, m := mirrorWorld(t, lib, "Mirror("+c.arg+")")
			wantMirror(t, w, m, c.want)
		})
	}
}

// TestSpliceErrorSetParamNotASet: an argument that is not an error set,
// for a parameter that stands for one, fails the gen line (stage 4 has not
// checked the arguments).
func TestSpliceErrorSetParamNotASet(t *testing.T) {
	w, m := mirrorWorld(t, `export struct Holder[E] {
    export run: fn(): E!void
}
`, "Mirror(lib.Holder[int])")
	wantFail(t, w, m, "is not an error set")
}

// flowLib is module lib's structs for fn types with flows; S's fields are
// appended.
const flowLib = `export error Bad

export struct Pair {
    export a: &int
    export b: &int
}

export struct Slot {
    export r: &int
}

export struct Sub {
    export st: Slot
}

export struct Holder2 {
    export st: Slot
    export other: Slot
    export sub: Sub
}

export plain view struct Priv {
    st: Slot
}

export plain view struct PPair {
    a: &int
    export b: &int
}
`

// TestSpliceFnTypeFlows: a fn type of another module splices with every
// flow it has (a per-field from through ?T, E!T and a record, several and
// pathed sources, pathed and multi-target into, a pathed store, a record
// step), so the spliced field is the very type of the field it mirrors.
func TestSpliceFnTypeFlows(t *testing.T) {
	for _, c := range []struct{ name, field, spelled string }{
		{"per-field", "fn(x: &int, y: &int): Pair from (a: x, b: y)", "from(a: p1, b: p2)"},
		{"per-field several", "fn(x: &int, y: &int): Pair from (a: x, y, b: y)", "from(a: p1, p2, b: p2)"},
		{"per-field one", "fn(x: &int, y: &int): Pair from (b: y)", "from(b: p2)"},
		{"per-field path", "fn(s: &Slot, y: &int): Pair from (a: s.r, b: y)", "from(a: p1.r, b: p2)"},
		{"per-field optional", "fn(x: &int, y: &int): ?Pair from (a: x, b: y)", "?lib.Pair from(a: p1, b: p2)"},
		{"per-field failing", "fn(x: &int, y: &int): Bad!Pair from (a: x, b: y)", "lib.Bad!lib.Pair from(a: p1, b: p2)"},
		{"per-field record", "fn(x: &int, y: &int): (a: &int, b: &int) from (a: x, b: y)", "from(a: p1, b: p2)"},
		{"flat", "fn(x: &int, y: &int): &int from x, y", "from p1, p2"},
		{"into path", "fn(x: &int into h.st, h: mut Holder2)", "into p2.st"},
		{"into nested path", "fn(x: &int into h.sub.st, h: mut Holder2)", "into p2.sub.st"},
		{"into many", "fn(x: &int into a, b, a: mut Slot, b: mut Slot)", "into p2, p3"},
		{"into many paths", "fn(x: &int into a.st, b, a: mut Holder2, b: mut Slot)", "into p2.st, p3"},
		{"into record", "fn(x: &int into h.r, h: mut (r: &int, s: int))", "into p2.r"},
		{"into plain", "fn(x: &int into s, s: mut Slot)", "into p2"},
		{"store path", "fn(q: &Slot, h: mut Holder2) *q into h.st", "p1 into p2.st"},
		{"store", "fn(q: &Slot, h: mut Slot) *q into h", "p1 into p2"},
		{"all kinds", "fn(q: &Slot, x: &int into h.sub.st, h: mut Holder2, y: &int): Pair from (a: x, b: y) *q into h.st",
			"(fn(p1: &lib.Slot, p2: &int into p3.sub.st, p3: mut lib.Holder2, p4: &int): lib.Pair from(a: p2, b: p4) * p1 into p3.st)"},
		{"private source step", "fn(h: &Priv, y: &int): Pair from (a: h.st.r, b: y)", "from(a: p1.st.r, b: p2)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			lib := flowLib + "\nexport struct S {\n    export f: " + c.field + "\n}\n"
			w, m := mirrorWorld(t, lib, "Mirror(lib.S)")
			wantMirror(t, w, m, "S")
			if !strings.Contains(m.gen.Text(), c.spelled) {
				t.Fatalf("no %q in\n%s", c.spelled, m.gen.Text())
			}
		})
	}
}

// TestSpliceFnTypeFlowsGeneric: a generic instance's fn type flows splice
// with the instance's argument in their paths' steps.
func TestSpliceFnTypeFlowsGeneric(t *testing.T) {
	w, m := mirrorWorld(t, `export struct Cell[T] {
    export r: &T
}

export struct PairT[T] {
    export a: &T
    export b: &T
}

export struct HolderT[T] {
    export st: Cell[T]
}

export struct G[T] {
    export per: fn(s: &Cell[T], y: &T): PairT[T] from (a: s.r, b: y)
    export path: fn(x: &T into h.st.r, h: mut HolderT[T])
    export store: fn(q: &Cell[T], h: mut HolderT[T]) *q into h.st
}

export struct WantG {
    export per: fn(s: &Cell[int], y: &int): PairT[int] from (a: s.r, b: y)
    export path: fn(x: &int into h.st.r, h: mut HolderT[int])
    export store: fn(q: &Cell[int], h: mut HolderT[int]) *q into h.st
}
`, "Mirror(lib.G[int])")
	wantMirror(t, w, m, "WantG")
}

// TestSpliceFnTypeFlowsUnspelled: a flow the line's module cannot write
// (a private field of another module's struct in an into or store path or
// in a per-field clause) fails the gen line instead of splicing another
// type.
func TestSpliceFnTypeFlowsUnspelled(t *testing.T) {
	for _, c := range []struct{ name, field string }{
		{"private into step", "fn(x: &int into h.st, h: mut Priv)"},
		{"private store step", "fn(q: &Slot, h: mut Priv) *q into h.st"},
		{"private result field", "fn(x: &int, y: &int): PPair from (a: x, b: y)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			lib := flowLib + "\nexport struct S {\n    export f: " + c.field + "\n}\n"
			w, m := mirrorWorld(t, lib, "Mirror(lib.S)")
			wantFail(t, w, m, "has no spelling in generated code")
		})
	}
}

// TestFnErrorSame: Type.FnError of a fn type is the error type a field
// of that error has, for one error, a set, and a generic instance's
// error-set parameter.
func TestFnErrorSame(t *testing.T) {
	lib := `export error Bad

export error Worse

export struct One {
    export f: fn(): Bad!void
    export e: Bad
}

export struct Set {
    export f: fn(x: int): Bad | Worse!int
    export e: Bad | Worse
}

export struct Gen[E] {
    export f: fn(): E!void
    export e: E
}
`
	for _, arg := range []string{"lib.One", "lib.Set", "lib.Gen[lib.Bad]", "lib.Gen[lib.Bad | lib.Worse]"} {
		t.Run(arg, func(t *testing.T) {
			w, m := mirrorWorld(t, lib, "ErrSame("+arg+")")
			if len(m.diags) > 0 {
				t.Fatalf("diagnostics:\n%s", w.dump(m.diags))
			}
			if !strings.Contains(m.gen.Text(), "const Same: bool = true") {
				t.Fatalf("FnError is not the field's error type:\n%s", m.gen.Text())
			}
		})
	}
}

// TestMethodHasFlows: Method.HasFlows is true for every method that
// declares a flow (pathed or multi-target into, a per-field from, a pathed
// store, ends, self into a path), for an interface of the line's module or
// another; false for one with none.
func TestMethodHasFlows(t *testing.T) {
	decls := `struct Pair {
    a: &int
    b: &int
}

struct Slot {
    r: &int
}

struct Holder2 {
    st: Slot
}
`
	methods := []string{
		"IntoPath(&self, x: &int into h.st, h: mut Holder2)",
		"IntoMany(&self, x: &int into a, b, a: mut Slot, b: mut Slot)",
		"PerField(&self, x: &int, y: &int): Pair from (a: x, b: y)",
		"StorePath(&self, q: &Slot, h: mut Holder2) *q into h.st",
		"Ends(&self, x: &int) ends x",
		"SelfInto(&self into h.st, h: mut Holder2)",
		"None(&self, x: int): int",
	}
	flowing := []string{"IntoPath", "IntoMany", "PerField", "StorePath", "Ends", "SelfInto"}
	exp := func(s string) string {
		return strings.ReplaceAll(strings.ReplaceAll(s, "struct ", "export struct "), "    ", "    export ")
	}
	iface := "interface Store {\n    " + strings.Join(methods, "\n    ") + "\n}\n"
	check := func(t *testing.T, w *mkWorld, m *mkMod) {
		t.Helper()
		if m.gen == nil || m.gen.File == nil || len(m.gen.Diags) > 0 {
			t.Fatalf("no output:\n%s", w.dump(m.diags))
		}
		text := m.gen.Text()
		for _, name := range flowing {
			if !strings.Contains(text, "    "+name+"\n") {
				t.Errorf("%s has flows, not in\n%s", name, text)
			}
		}
		if strings.Contains(text, "    None\n") {
			t.Errorf("None has no flows:\n%s", text)
		}
	}
	t.Run("same module", func(t *testing.T) {
		w := newMkWorld(t)
		w.add("probe", false, map[string]string{"probe.mk": probeGen})
		m := w.addLoose("main", false, map[string]string{"main.mk": "import probe\n\n" + decls + "\n" + iface + "\ngen probe.Flowing(Store)\n"})
		check(t, w, m)
	})
	t.Run("other module", func(t *testing.T) {
		w := newMkWorld(t)
		w.add("probe", false, map[string]string{"probe.mk": probeGen})
		w.add("lib", false, map[string]string{"lib.mk": exp(decls) + "\nexport " + iface})
		m := w.addLoose("main", false, map[string]string{"main.mk": "import lib\nimport probe\n\ngen probe.Flowing(lib.Store)\n"})
		check(t, w, m)
	})
}
