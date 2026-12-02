// Why: a spliced fn type must read back as the very type it was, and a gen
// line's recorded reads must change whenever the text it spliced would:
// the field names a fn type's flows are spelled with, its automatic
// sources, flow paths through slice parameters and per-field entries left
// with no source are all part of that.
// What: TestSpliceFnTypeFlowReads, TestSpliceFnTypeFlowReadHash,
// TestSpliceFnTypeAutomaticSources, TestSpliceFnTypeGenericSources,
// TestSpliceFnTypeFlowsThroughSlices, TestSpliceFnTypeNoSourceField and
// TestSameModuleErrorSetParamField.
// How: mkWorld modules with the probe generators of errflows_test.go (a
// mirrored field must be the hand-written field's TypeID), and one
// hand-built world whose World.Hash changes with a version counter.

package gen

import (
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

// genReads are the reads main's gen line recorded, as "kind key name".
func genReads(t *testing.T, m *mkMod) []string {
	t.Helper()
	if m.gen == nil || len(m.gen.Lines) == 0 {
		t.Fatal("main has no gen line output")
	}
	return reads(m.gen, 0)
}

// TestSpliceFnTypeFlowReads: every struct whose field names a spliced fn
// type spells (an into or store path step, a per-field result field, a
// from path step) is a recorded read of that struct's fields, the
// all-fields view when the field named is private, also when the spelling
// fails the line.
func TestSpliceFnTypeFlowReads(t *testing.T) {
	for _, c := range []struct {
		name, field string
		reads       []string
		fails       bool
	}{
		{"into path", "fn(x: &int into h.st, h: mut Holder2)", []string{"fields lib.Holder2 "}, false},
		{"into nested path", "fn(x: &int into h.sub.st, h: mut Holder2)", []string{"fields lib.Holder2 ", "fields lib.Sub "}, false},
		{"store path", "fn(q: &Slot, h: mut Holder2) *q into h.st", []string{"fields lib.Holder2 "}, false},
		{"per-field result", "fn(x: &int, y: &int): Pair from (a: x, b: y)", []string{"fields lib.Pair "}, false},
		{"per-field optional result", "fn(x: &int, y: &int): ?Pair from (a: x, b: y)", []string{"fields lib.Pair "}, false},
		{"from step", "fn(s: &Slot, y: &int): Pair from (a: s.r, b: y)", []string{"fields lib.Slot ", "fields lib.Pair "}, false},
		{"flat from step", "fn(s: &Slot): &int from s.r", []string{"fields lib.Slot "}, false},
		{"private from step", "fn(h: &Priv, y: &int): Pair from (a: h.st.r, b: y)", []string{"fields lib.Priv all", "fields lib.Slot "}, false},
		{"slice from step", "fn(s: []Slot): &int from s.r", []string{"fields lib.Slot "}, false},
		{"private into step", "fn(x: &int into h.st, h: mut Priv)", []string{"fields lib.Priv all"}, true},
		{"private result field", "fn(x: &int, y: &int): PPair from (a: x, b: y)", []string{"fields lib.PPair all"}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			lib := flowLib + "\nexport struct S {\n    export f: " + c.field + "\n}\n"
			w, m := mirrorWorld(t, lib, "Mirror(lib.S)")
			if c.fails {
				wantFail(t, w, m, "has no spelling in generated code")
			} else {
				wantMirror(t, w, m, "S")
			}
			rs := genReads(t, m)
			for _, want := range c.reads {
				if !hasRead(rs, want) {
					t.Errorf("no read %q in %v", want, rs)
				}
			}
		})
	}
}

// TestSpliceFnTypeFlowReadHash: the read a spelled flow step records holds
// World.Hash of the view it read (exported fields, or all fields for a
// private step), so editing those fields changes what the cache compares.
func TestSpliceFnTypeFlowReadHash(t *testing.T) {
	w := newWorld(t)
	ref := w.tab.Ref(types.Int)
	_, slot := w.structType("app", "Slot", true, "R", ref)
	hid, holder := w.structType("app", "Holder", true, "St", slot, "x", slot)
	pid, priv := w.structType("app", "Priv", true, "y", slot)
	for _, it := range []types.ItemID{w.tab.Get(slot).Item, hid, pid} {
		fs := w.items.Get(it).Decl.(*types.StructDecl).Fields
		for i := range fs {
			fs[i].Exported = w.views[it].Fields[i].Exported
		}
	}
	fn := w.tab.Fn(types.FnType{
		Params: []types.FnParam{
			{Type: ref, IntoTargets: []types.IntoTarget{{Param: 2, Path: []types.FieldStep{{Field: 0, Type: slot}}}}},
			{Type: w.tab.Mut(holder)},
			{Type: w.tab.Ref(priv)},
		},
		Result:  ref,
		Sources: []types.Source{{Param: 3, Behind: true, Path: []types.FieldStep{{Field: 0, Type: slot}, {Field: 0, Type: ref}}}},
	})
	_, s := w.structType("app", "S", true, "F", fn)
	g := w.gen1("Sp", func(x *bb, tr, gr mir.LocalID) mir.BlockID {
		fr, b := x.fieldAt(0, tr, 0)
		ft, b2 := x.api(b, "Field:Type", cp(fr))
		return x.emit(b2, "var a: $0 = x", cp(ft))
	})
	out := w.context(1).Run(w.module("main"), []Line{w.line(0, "lib.Sp", g, typeArg(s))})
	wantCodes(t, out)
	if txt := out.Text(); !strings.Contains(txt, "into p2.St") || !strings.Contains(txt, "from p3.y.R") {
		t.Fatalf("spelling:\n%s", txt)
	}
	want := map[string]types.ItemID{"app.Holder|": hid, "app.Priv|all": pid, "app.Slot|": w.tab.Get(slot).Item}
	got := map[string]bool{}
	for _, r := range out.Lines[0].Reads.Sorted() {
		if r.Kind != types.ReadFields {
			continue
		}
		k := r.Key.String() + "|" + r.Name
		it, ok := want[k]
		if !ok {
			continue
		}
		got[k] = true
		if r.Hash != w.Hash(it, types.ReadFields, r.Name) {
			t.Errorf("%s: recorded hash is not World.Hash's", k)
		}
		w.version[r.Key.String()+"|fields|"+r.Name]++
		if r.Hash == w.Hash(it, types.ReadFields, r.Name) {
			t.Errorf("%s: an edit of the fields leaves the recorded hash current", k)
		}
	}
	for k := range want {
		if !got[k] {
			t.Errorf("no fields read %s in %v", k, reads(out, 0))
		}
	}
}

// TestSpliceFnTypeAutomaticSources: a fn type whose sources the automatic
// rule found splices with no `from` when one is B(p) with no path, which
// no clause writes, and the line's module finds the same sources; a
// parameter struct with private fields (an exported fn type's automatic
// sources never depend on them) splices the same way.
func TestSpliceFnTypeAutomaticSources(t *testing.T) {
	hidden := "export plain view struct Hidden {\n    r: &int\n}\n\nexport struct Outer {\n    export h: Hidden\n}\n"
	for _, c := range []struct{ name, field, spelled string }{
		{"one", "fn(s: &Slot): &int", "f: fn(&lib.Slot): &int\n"},
		{"with a scalar", "fn(s: &Slot, n: int): &int", "f: fn(&lib.Slot, int): &int\n"},
		{"two fields", "fn(p: &Pair): &int", "f: fn(&lib.Pair): &int\n"},
		{"fn parameter", "fn(s: &Slot, f: fn(x: &int): &int): &int", "f: fn(&lib.Slot, (fn(p1: &int): &int from p1)): &int\n"},
		{"private field", "fn(h: &Hidden): &int", "f: (fn(p1: &lib.Hidden): &int from p1)\n"},
		{"nested private field", "fn(o: &Outer): &int", "f: (fn(p1: &lib.Outer): &int from p1)\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			lib := flowLib + "\n" + hidden + "\nexport struct S {\n    export f: " + c.field + "\n}\n"
			w, m := mirrorWorld(t, lib, "Mirror(lib.S)")
			wantMirror(t, w, m, "S")
			if !strings.Contains(m.gen.Text(), c.spelled) {
				t.Fatalf("no %q in\n%s", c.spelled, m.gen.Text())
			}
		})
	}
}

// genericSources is module lib's generic structs whose fn types' sources
// the automatic rule found for a type parameter.
const genericSources = `export struct GA[T] {
    export f: fn(a: &T, b: T): T
}

export struct GH[T] {
    export f: fn(b: T): T
}

export struct WantGH {
    export f: fn(b: Slot): Slot from b
}

export struct Cell[T] {
    export r: &T
}

export struct GC[T] {
    export f: fn(s: &Cell[T]): &T
}
`

// TestSpliceFnTypeGenericSources: a generic instance's fn type keeps the
// sources the automatic rule found for the declaration's type parameter.
// Written ones (H(p)) splice when the argument holds loans; B(p) with no
// path, or a source on an argument that holds none, which a written clause
// drops, fails the gen line instead of splicing another type.
func TestSpliceFnTypeGenericSources(t *testing.T) {
	t.Run("held", func(t *testing.T) {
		w, m := mirrorWorld(t, flowLib+"\n"+genericSources, "Mirror(lib.GH[lib.Slot])")
		wantMirror(t, w, m, "WantGH")
	})
	for _, c := range []struct{ name, arg, msg string }{
		{"behind", "lib.GA[lib.Slot]", "the automatic rule found its sources for the generic declaration"},
		{"behind scalar", "lib.GA[int]", "the automatic rule found its sources for the generic declaration"},
		{"behind through a field", "lib.GC[int]", "the automatic rule found its sources for the generic declaration"},
		{"held scalar", "lib.GH[int]", "holds no loans"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, m := mirrorWorld(t, flowLib+"\n"+genericSources, "Mirror("+c.arg+")")
			wantFail(t, w, m, c.msg)
		})
	}
	// An argument of the line's own module, which stage 4 has not checked:
	// an enum that holds no loans fails as a scalar does; a struct with no
	// field that holds loans may be a view, which stage 4 cannot tell.
	for _, c := range []struct{ name, decl, msg string }{
		{"own enum", "enum Mine {\n    A\n    B\n}\n", "holds no loans"},
		{"own enum with a scalar", "enum Mine {\n    A(n: int)\n    B\n}\n", "holds no loans"},
		{"own struct", "struct Mine {\n    v: int\n}\n", "is not known before the checker runs"},
		{"own view struct", "plain view struct Mine {\n    v: int\n}\n", "is not known before the checker runs"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newMkWorld(t)
			w.add("probe", false, map[string]string{"probe.mk": probeGen})
			w.add("lib", false, map[string]string{"lib.mk": flowLib + "\n" + genericSources})
			m := w.addLoose("main", false, map[string]string{"main.mk": "import lib\nimport probe\n\n" + c.decl + "\ngen probe.Mirror(lib.GH[Mine])\n"})
			wantFail(t, w, m, c.msg)
		})
	}
	t.Run("own struct with a loan", func(t *testing.T) {
		w := newMkWorld(t)
		w.add("probe", false, map[string]string{"probe.mk": probeGen})
		w.add("lib", false, map[string]string{"lib.mk": flowLib + "\n" + genericSources})
		m := w.addLoose("main", false, map[string]string{"main.mk": "import lib\nimport probe\n\nstruct Mine {\n    r: &int\n}\n\nstruct Want {\n    f: fn(b: Mine): Mine from b\n}\n\ngen probe.Mirror(lib.GH[Mine])\n"})
		if len(m.diags) > 0 {
			t.Fatalf("diagnostics:\n%s", w.dump(m.diags))
		}
		got, exp := structFields(t, w, "main", "Mirror"), structFields(t, w, "main", "Want")
		if got[0].Type != exp[0].Type {
			t.Fatalf("spliced %s, want %s:\n%s", w.tab.TypeString(got[0].Type, nil), w.tab.TypeString(exp[0].Type, nil), m.gen.Text())
		}
	})
}

// TestSpliceFnTypeFlowsThroughSlices: a from path through a []T or mut []T
// parameter names its steps in T, flat or per field.
func TestSpliceFnTypeFlowsThroughSlices(t *testing.T) {
	for _, c := range []struct{ name, field, spelled string }{
		{"slice", "fn(s: []Slot): &int from s.r", "from p1.r"},
		{"mut slice", "fn(s: mut []Slot): &int from s.r", "from p1.r"},
		{"per-field slice", "fn(s: []Slot, y: &int): Pair from (a: s.r, b: y)", "from(a: p1.r, b: p2)"},
		{"slice nested", "fn(s: []Sub): &int from s.st.r", "from p1.st.r"},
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

// TestSpliceFnTypeNoSourceField: a per-field entry whose sources the
// checker dropped (a parameter that holds no loans) splices naming such a
// parameter, which the line's module drops the same way.
func TestSpliceFnTypeNoSourceField(t *testing.T) {
	for _, c := range []struct{ name, field, spelled string }{
		{"scalar", "fn(x: &int, n: int): Pair from (a: x, b: n)", "from(a: p1, b: p2)"},
		{"scalar first", "fn(n: int, x: &int): Pair from (a: x, b: n)", "from(a: p2, b: p1)"},
		{"plain struct", "fn(x: &int, q: NoLoans): Pair from (a: x, b: q)", "from(a: p1, b: p2)"},
		{"both", "fn(x: &int, n: int): Pair from (a: n, b: n)", "from(a: p2, b: p2)"},
		{"several dropped", "fn(x: &int, n: int, q: NoLoans): Pair from (a: x, b: n, q)", "from(a: p1, b: p2)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			lib := flowLib + "\nexport struct NoLoans {\n    export v: int\n}\n\nexport struct S {\n    export f: " + c.field + "\n}\n"
			w, m := mirrorWorld(t, lib, "Mirror(lib.S)")
			wantMirror(t, w, m, "S")
			if !strings.Contains(m.gen.Text(), c.spelled) {
				t.Fatalf("no %q in\n%s", c.spelled, m.gen.Text())
			}
		})
	}
}

// TestSameModuleErrorSetParamField: a field of a generic struct of the
// line's own module whose type the stage-4 view cannot give (an error-set
// parameter's) fails Field.Type cleanly; its name alone still reads.
func TestSameModuleErrorSetParamField(t *testing.T) {
	src := "import probe\n\nerror Bad\n\nstruct Holder[E] {\n    run: fn(): E!void\n    res: E!int\n}\n\ngen probe."
	t.Run("type", func(t *testing.T) {
		w := newMkWorld(t)
		w.add("probe", false, map[string]string{"probe.mk": probeGen})
		m := w.addLoose("main", false, map[string]string{"main.mk": src + "Mirror(Holder[Bad])\n"})
		wantFail(t, w, m, "the stage-4 view has no type for it")
	})
	t.Run("names", func(t *testing.T) {
		w := newMkWorld(t)
		w.add("probe", false, map[string]string{"probe.mk": probeGen})
		m := w.addLoose("main", false, map[string]string{"main.mk": src + "Names(Holder[Bad])\n"})
		if len(m.diags) > 0 || m.gen == nil || m.gen.File == nil {
			t.Fatalf("diagnostics:\n%s", w.dump(m.diags))
		}
		if txt := m.gen.Text(); !strings.Contains(txt, "run: int") || !strings.Contains(txt, "res: int") {
			t.Fatalf("names:\n%s", txt)
		}
	})
}
