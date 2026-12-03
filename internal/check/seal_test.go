// Why: a generator can keep its output's private representation to itself.
// What: tests for sealed fields, functions and lexical ownership.
// How: check declarations with distinct generator origins and verify the
// use site and the sealing line of each rejection.

package check

import (
	"strings"
	"testing"

	"mk/internal/diag"
	"mk/internal/source"
	"mk/internal/types"
)

const sealDecls = `export struct Slot[T] {
    table: T
    export value: int
}

export struct Outer {
    export slot: Slot[&int]
}

export plain view struct Handle {
    table: &int
}

Slot.Hidden(&self): int {
    return self.value
}

Secret[T](x: T): T {
    return x
}

export Make(x: &int): Slot[&int] from x {
    return Slot(table: x, value: 42)
}

`

func sealCheck(t *testing.T, code, want, accessRun string) (*world, *built) {
	t.Helper()
	w := newWorld(t, true)
	b := w.add("m", opt{stopBefore: true}, sealDecls+code)
	gen := w.sm.Add("m/emit.mk", []byte("gen g.First()\ngen g.Second()\n"))
	at := source.Span{File: gen.ID, Start: 0, End: 13}
	first := types.GenOrigin{Gen: at, GenModule: types.ModuleKey("g"), Sealed: true}
	for _, k := range []string{"Slot", "Slot:Hidden", "Handle", "Secret", "Make"} {
		w.items.Get(b.item(k)).Origin = &first
	}
	if accessRun != "" {
		org := first
		if accessRun == "other" {
			org.Gen = source.Span{File: gen.ID, Start: 14, End: 28}
		}
		w.items.Get(b.item("Access")).Origin = &org
	}
	b.m = w.c.Signatures(&ModuleInput{Module: b.id, Files: b.files, Info: b.info})
	var ds []*diag.Diagnostic
	for _, d := range append(b.diags(), b.bodyDiags(t)...) {
		if d.Code != diag.E0208 {
			ds = append(ds, d)
		}
	}
	if want == "" {
		if len(ds) != 0 {
			t.Fatalf("want clean\n%s", dump(w, ds))
		}
		return w, b
	}
	start := len(sealDecls) + strings.Index(code, want)
	if len(ds) != 1 || ds[0].Code != diag.E0204 || ds[0].At.Start != uint32(start) || ds[0].At.File != b.srcs[0].ID {
		t.Fatalf("want one E0204 at %q (%s)\n%s", want, w.lc(source.Span{File: b.srcs[0].ID, Start: uint32(start), End: uint32(start)}), dump(w, ds))
	}
	f, ok := ds[0].FactValue("gen_line")
	if !ok || f.At != at {
		t.Fatalf("gen_line = %+v, want %v\n%s", f, at, dump(w, ds))
	}
	return w, b
}

func TestSeal_BodyAccess(t *testing.T) {
	for _, tc := range []struct{ name, code, at, accessRun string }{
		{"literal", "Access(x: &int): Slot[&int] from x {\n    return Slot(table: x, value: 0)\n}\n", "Slot(table:", ""},
		{"read", "Access(p: &Outer): int {\n    return *p.slot.table\n}\n", "table", ""},
		{"write", "Access(p: mut Slot[int]) {\n    p.table = 2\n}\n", "table", ""},
		{"reborrow", "Access(p: mut Slot[int]) {\n    _ = mut p.table\n}\n", "table", ""},
		{"destructure", "Access(s: Slot[int]): int {\n    Slot(table, value) := s\n    return table + value\n}\n", "Slot(table", ""},
		{"private fields forbid destructuring even with rest", "Access(s: Slot[int]): int {\n    Slot(value, ..) := s\n    return value\n}\n", "Slot(value", ""},
		{"match", "Access(s: Slot[int]): int {\n    return match s {\n        Slot(table) { table }\n    }\n}\n", "table", ""},
		{"match only public fields", "Access(s: Slot[int]): int {\n    return match s {\n        Slot(value) { value }\n    }\n}\n", "", ""},
		{"call", "Access(s: &Slot[int]): int {\n    return s.Hidden()\n}\n", "Hidden", ""},
		{"method value", "Access(s: &Slot[int]): int {\n    f := Slot[int].Hidden\n    return f(s)\n}\n", "Hidden", ""},
		{"private call", "Access(): int {\n    return Secret(3)\n}\n", "Secret", ""},
		{"generic function value", "Access(): int {\n    f := Secret[int]\n    return f(3)\n}\n", "Secret", ""},
		{"test block", "test \"read\" {\n    x := 1\n    s := Make(&x)\n    Assert(*s.table == 1)\n}\n", "table", ""},
		{"handwritten method", "Slot[T].Handwritten(&self): T {\n    return self.table\n}\n", "table", ""},
		{"other run", "Access(s: &Slot[int]): int {\n    return s.table\n}\n", "table", "other"},
		{"same run literal", "Access(s: &Slot[int]): int {\n    f := fn(p: &Slot[int]): int {\n        return p.table + p.Hidden()\n    }\n    return Secret(f(s))\n}\n", "", "same"},
		{"exported field", "Access(s: &Slot[int]): int {\n    return s.value\n}\n", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) { sealCheck(t, tc.code, tc.at, tc.accessRun) })
	}
}

func TestSeal_FlowPaths(t *testing.T) {
	for _, tc := range []struct{ name, code, run string }{
		{"self", "Handle.Peek(&self): &int from self.table {\n    Panic(\"unused\")\n}\n", ""},
		{"nested", "Access(p: &Outer): &int from p.slot.table {\n    Panic(\"unused\")\n}\n", ""},
		{"result", "Access(p: &int): Slot[&int] from (table: p) {\n    Panic(\"unused\")\n}\n", ""},
		{"into", "Access(p: &int into q.slot.table, q: mut Outer) {}\n", ""},
		{"store", "Access(p: &&int, q: mut Outer) *p into q.slot.table {}\n", ""},
		{"fn type", "Access(f: fn(p: &Outer): &int from p.slot.table) {}\n", ""},
		{"same run fn type", "Access(f: fn(p: &Outer): &int from p.slot.table) {}\n", "same"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := "table"
			if tc.run != "" {
				want = ""
			}
			sealCheck(t, tc.code, want, tc.run)
		})
	}
}

func TestSeal_InterfaceFlowRequester(t *testing.T) {
	const decl = `export interface Access {
    Read(&self, p: &Handle): &int from p.table
}
`
	for _, tc := range []struct{ name, want, run string }{
		{"same run", "", "same"},
		{"handwritten", "table", ""},
		{"different run", "table", "other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, b := sealCheck(t, decl, tc.want, tc.run)
			sig := w.items.Get(b.item("Access")).Decl.(*types.InterfaceDecl).Methods[0]
			if sig.Item != types.NoItem {
				t.Errorf("interface method acquired an item: %v", sig.Item)
			}
			if tc.want == "" {
				src := sig.Flows.Sources
				if len(src) != 1 || src[0].Param != 2 || !src[0].Behind || len(src[0].Path) != 1 || src[0].Path[0].Field != 0 {
					t.Errorf("sources = %+v, want the path through p.table", src)
				}
			}
		})
	}
}

func TestSeal_FieldsProjection(t *testing.T) {
	w, b := sealCheck(t, `Access(s: &Slot[int]) {
    for name, value in fields(&s) {
        _ = name
        _ = value
    }
}
`, "", "")
	body := w.c.Check(b.m, b.item("Access"))
	if len(body.Unrolled) != 1 || body.Unrolled[0].Field != 1 {
		var fields []uint32
		for _, copy := range body.Unrolled {
			fields = append(fields, copy.Field)
		}
		t.Fatalf("want only declaration field 1 in fields loop, got %v", fields)
	}
}
