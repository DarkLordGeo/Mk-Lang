// Why: different uses of a declaration share its access rules but can have
// different diagnostics and exceptions.
// What: tests for struct access, member suggestions, flow paths and the
// generator view's inherent functions.
// How: check small modules from their own and importing modules, and pin
// diagnostics, signature paths and reflected methods.

package check

import (
	"slices"
	"strings"
	"testing"

	"mk/internal/diag"
)

const visibilityStructs = `export struct Box[T] {
    export value: T
    hidden: int
}

export struct Outer {
    export box: Box[int]
}

export struct Open[T] {
    export value: T
}
`

func TestVisibility_StructAccess(t *testing.T) {
	t.Parallel()
	const use = `F(p: mut @Outer): int {
    p.box.hidden = 2
    return p.box.hidden
}

G(): int {
    b := @Box(value: 1, hidden: 2)
    @Box(value, ..) := b
    return value
}

H(b: @Box[int]): int {
    return match b {
        @Box(hidden) { hidden }
    }
}
`
	t.Run("declaring module", func(t *testing.T) {
		w := newWorld(t, true)
		checkBody(t, w, "", visibilityStructs+strings.ReplaceAll(use, "@", ""))
	})
	t.Run("importing module", func(t *testing.T) {
		w := newWorld(t, true)
		checkCodes(t, w, "lib", opt{}, "", visibilityStructs)
		b := checkBody(t, w, "E0204@10:5 E0204@16:17 E0204@4:11 E0204@5:18 E0204@9:10",
			"import lib\n\n"+strings.ReplaceAll(use, "@", "lib."))
		for _, d := range b.bodyDiags(t) {
			if d.Code == diag.E0204 && (d.Phase != diag.PhaseTypes || fact(d, "field") != "hidden") {
				t.Errorf("unexpected visibility diagnostic: %+v", d)
			}
		}
	})
	t.Run("exported fields", func(t *testing.T) {
		w := newWorld(t, true)
		checkCodes(t, w, "lib", opt{}, "", visibilityStructs)
		checkBody(t, w, "", `import lib

F(p: mut lib.Outer): int {
    p.box.value = 2
    return p.box.value
}

G(): int {
    b := lib.Open(value: 1)
    lib.Open(value) := b
    return value
}

H(b: lib.Box[int]): int {
    return match b {
        lib.Box(value) { value }
    }
}
`)
	})
}

func TestVisibility_MemberMiss(t *testing.T) {
	t.Parallel()
	w := newWorld(t, true)
	checkCodes(t, w, "lib", opt{}, "", `export struct P {
    export pub: int
    hidden: int
}

P.Hidden(&self): int {
    return self.hidden
}

export interface Inspect {
    Read(&self): int
}

impl Inspect for P {
    Read(&self): int {
        return self.pub
    }
}
`)
	b := checkBody(t, w, "E0203@4:14", `import lib

F(p: &lib.P): int {
    return p.missing
}
`)
	d := firstCode(t, b.bodyDiags(t), diag.E0203)
	members, _ := d.FactValue("members")
	var got []string
	for _, m := range members.List {
		got = append(got, m.Str)
	}
	if want := []string{"Read", "pub"}; !slices.Equal(got, want) {
		t.Fatalf("members = %v, want %v", got, want)
	}
}

func TestVisibility_FlowPaths(t *testing.T) {
	t.Parallel()
	const defs = `export struct Slot[T] {
    export shown: T
    hidden: T
}

export struct Outer {
    export slot: Slot[&i32]
}
`
	for _, tc := range []struct {
		name, decl, want string
	}{
		{"private source", "F(p: &lib.Outer): &i32 from p.slot.hidden {}", ""},
		{"public source", "F(p: &lib.Outer): &i32 from p.slot.shown {}", ""},
		{"private result field", "F(p: &i32): lib.Slot[&i32] from (hidden: p) {}", "E0203@3:34"},
		{"public result field", "F(p: &i32): lib.Slot[&i32] from (shown: p) {}", ""},
		{"private into field", "F(p: &i32 into q.slot.hidden, q: mut lib.Outer) {}", "E0203@3:23"},
		{"public into field", "F(p: &i32 into q.slot.shown, q: mut lib.Outer) {}", ""},
		{"private store field", "F(p: &&i32, q: mut lib.Outer) *p into q.slot.hidden {}", "E0203@3:46"},
		{"public store field", "F(p: &&i32, q: mut lib.Outer) *p into q.slot.shown {}", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t, true)
			checkCodes(t, w, "lib", opt{}, "", defs)
			b := checkCodes(t, w, "m", opt{}, tc.want, "import lib\n\n"+tc.decl+"\n")
			if tc.want != "" {
				d := firstCode(t, b.diags(), diag.E0203)
				members, _ := d.FactValue("members")
				if len(members.List) != 1 || members.List[0].Str != "shown" {
					t.Fatalf("members = %+v, want [shown]", members.List)
				}
			}
			if tc.name == "private source" {
				src := b.sigOf("F").Flows.Sources
				if len(src) != 1 || !src[0].Behind || len(src[0].Path) != 2 ||
					src[0].Path[0].Field != 0 || src[0].Path[1].Field != 1 {
					t.Fatalf("sources = %+v, want the path through slot and hidden", src)
				}
			}
		})
	}
	t.Run("declaring module", func(t *testing.T) {
		w := newWorld(t, true)
		checkCodes(t, w, "lib", opt{}, "", defs+`
From(p: &i32): Slot[&i32] from (hidden: p) {}
Into(p: &i32 into q.slot.hidden, q: mut Outer) {}
Store(p: &&i32, q: mut Outer) *p into q.slot.hidden {}
`)
	})
}

func TestVisibility_GeneratorFuncs(t *testing.T) {
	t.Parallel()
	w := newWorld(t, true)
	lib := checkCodes(t, w, "lib", opt{}, "", visibilityStructs+`
export Box.Zed(&self): int {
    return self.hidden
}

Box.Hidden(&self): int {
    return self.hidden
}

export Box.Alpha(&self): int {
    return self.hidden
}
`)
	b := w.add("m", opt{stopBefore: true}, "import lib\n")
	v := w.c.GenView(&ModuleInput{Module: b.id, Files: b.files, Info: b.info})
	for _, tc := range []struct {
		from *built
		want []string
	}{
		{lib, []string{"Zed", "Hidden", "Alpha"}},
		{b, []string{"Zed", "Alpha"}},
	} {
		ids, ok := v.Funcs(lib.item("Box"), tc.from.id)
		var got []string
		for _, id := range ids {
			got = append(got, w.in.Str(w.items.Get(id).Name))
		}
		if !ok || !slices.Equal(got, tc.want) {
			t.Errorf("Funcs from %s = %v, %v, want %v", tc.from.path, got, ok, tc.want)
		}
	}
}
