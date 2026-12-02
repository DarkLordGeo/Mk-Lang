// Why: a C function pointer read out of a C import's struct is E1101
// outside unsafe, and that must hold however the field is reached: a field
// read, a match or if pattern, a destructure, or a fields loop. Each
// position that binds the field's value is a way to obtain a callable fn
// from C memory, so each one needs the same obligation.
//
// What: TestE1101_CFnPointerPositions, one table row per position, with the
// negatives (unsafe, the binding module itself, `_`, fields left out, a
// struct of this module, a C struct without function pointers).
//
// How: a C-import module declares structs holding ?fn, an alias of ?fn, an
// array of ?fn and a nested struct; each row checks one function against it
// and compares the sorted code@line:col list.

package check

import (
	"testing"

	"mk/internal/types"
)

// cFnSrc is the C import's binding: CB holds a ?fn, AB the same through an
// alias, Arr an array of them, Holder a CB, NoFn nothing callable. Its own
// functions read every field safely: the binding module is exempt.
const cFnSrc = `export type CbFn = ?fn(i32): i32

export struct CB {
    export f: ?fn(i32): i32
    export n: i32
}

export struct AB {
    export f: CbFn
    export n: i32
}

export struct Arr {
    export fs: [2]?fn(i32): i32
}

export struct Holder {
    export inner: CB
    export k: i32
}

export struct NoFn {
    export a: i32
    export b: i32
}

export Own(c: CB): i32 {
    CB(f, n) := c
    match c {
        CB(f: g, n: _) {
            _ = g
        }
    }
    for name, v in fields(&c) {
        _ = name
        _ = v
    }
    _ = f
    return n
}
`

func TestE1101_CFnPointerPositions(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, src, want string
	}{
		// Field reads.
		{"field read", "F(c: cmod.CB) {\n\tg := c.f\n\t_ = g\n}\n", "E1101@5:7"},
		{"field read through alias", "F(c: cmod.AB) {\n\tg := c.f\n\t_ = g\n}\n", "E1101@5:7"},
		{"field read of array", "F(c: cmod.Arr) {\n\tg := c.fs[0]\n\t_ = g\n}\n", "E1101@5:7"},
		{"field store", "F(c: cmod.CB) {\n\tvar d := c\n\td.f = none\n\t_ = d\n}\n", ""},

		// Match patterns.
		{"match binds", "F(c: cmod.CB) {\n\tmatch c {\n\t\tcmod.CB(f: g, n: _) {\n\t\t\t_ = g\n\t\t}\n\t}\n}\n", "E1101@6:11"},
		{"match shorthand", "F(c: cmod.CB) {\n\tmatch c {\n\t\tcmod.CB(f, n) {\n\t\t\t_ = f\n\t\t\t_ = n\n\t\t}\n\t}\n}\n", "E1101@6:11"},
		{"match by reference", "F(c: &cmod.CB) {\n\tmatch c {\n\t\tcmod.CB(f: g, n: _) {\n\t\t\t_ = g\n\t\t}\n\t}\n}\n", "E1101@6:11"},
		{"match some subpattern", "F(c: cmod.CB): i32 {\n\tmatch c {\n\t\tcmod.CB(f: some(g), n: _) {\n\t\t\treturn g(1)\n\t\t}\n\t\t_ {\n\t\t\treturn 0\n\t\t}\n\t}\n}\n", "E1101@6:11"},
		{"match alias field", "F(c: cmod.AB) {\n\tmatch c {\n\t\tcmod.AB(f: g, n: _) {\n\t\t\t_ = g\n\t\t}\n\t}\n}\n", "E1101@6:11"},
		{"match array field", "F(c: cmod.Arr) {\n\tmatch c {\n\t\tcmod.Arr(fs: g) {\n\t\t\t_ = g\n\t\t}\n\t}\n}\n", "E1101@6:12"},
		{"match nested", "F(h: cmod.Holder) {\n\tmatch h {\n\t\tcmod.Holder(inner: cmod.CB(f: g, n: _), k: _) {\n\t\t\t_ = g\n\t\t}\n\t}\n}\n", "E1101@6:30"},
		{"match wildcard", "F(c: cmod.CB): i32 {\n\tmatch c {\n\t\tcmod.CB(f: _, n: m) {\n\t\t\treturn m\n\t\t}\n\t}\n}\n", ""},
		{"match in unsafe", "F(c: cmod.CB) {\n\tunsafe \"test\" {\n\t\tmatch c {\n\t\t\tcmod.CB(f: g, n: _) {\n\t\t\t\t_ = g\n\t\t\t}\n\t\t}\n\t}\n}\n", ""},
		{"match no fn", "F(c: cmod.NoFn): i32 {\n\tmatch c {\n\t\tcmod.NoFn(a, b) {\n\t\t\treturn a + b\n\t\t}\n\t}\n}\n", ""},
		{"match own struct", "struct S {\n\tf: ?fn(i32): i32\n}\n\nF(c: S) {\n\tmatch c {\n\t\tS(f: g) {\n\t\t\t_ = g\n\t\t}\n\t}\n}\n", ""},
		{"match after if unwrap", "F(c: ?cmod.CB) {\n\tif d := c {\n\t\tmatch d {\n\t\t\tcmod.CB(f: g, n: m) {\n\t\t\t\t_ = g\n\t\t\t\t_ = m\n\t\t\t}\n\t\t}\n\t}\n}\n", "E1101@7:12"},
		{"match some of struct", "F(c: ?cmod.CB) {\n\tmatch c {\n\t\tsome(cmod.CB(f: g, n: _)) {\n\t\t\t_ = g\n\t\t}\n\t\tnone {\n\t\t}\n\t}\n}\n", "E1101@6:16"},

		// Destructures.
		{"destructure", "F(c: cmod.CB) {\n\tcmod.CB(f, n) := c\n\t_ = f\n\t_ = n\n}\n", "E1101@5:10"},
		{"destructure renamed", "F(c: cmod.CB) {\n\tcmod.CB(f: g, ..) := c\n\t_ = g\n}\n", "E1101@5:10"},
		{"destructure var", "F(c: cmod.CB) {\n\tvar cmod.CB(f, ..) := c\n\t_ = f\n}\n", "E1101@5:14"},
		{"destructure alias field", "F(c: cmod.AB) {\n\tcmod.AB(f, ..) := c\n\t_ = f\n}\n", "E1101@5:10"},
		{"destructure array field", "F(c: cmod.Arr) {\n\tcmod.Arr(fs) := c\n\t_ = fs\n}\n", "E1101@5:11"},
		{"destructure nested", "F(h: cmod.Holder) {\n\tcmod.Holder(inner: cmod.CB(f: g, n: _), ..) := h\n\t_ = g\n}\n", "E1101@5:29"},
		{"destructure nested shorthand", "F(h: cmod.Holder) {\n\tcmod.Holder(inner, ..) := h\n\t_ = inner\n}\n", ""},
		{"destructure skips fn", "F(c: cmod.CB): i32 {\n\tcmod.CB(n, ..) := c\n\treturn n\n}\n", ""},
		{"destructure wildcard", "F(c: cmod.CB): i32 {\n\tcmod.CB(f: _, n) := c\n\treturn n\n}\n", ""},
		{"destructure in unsafe", "F(c: cmod.CB) {\n\tunsafe \"test\" {\n\t\tcmod.CB(f, ..) := c\n\t\t_ = f\n\t}\n}\n", ""},
		{"destructure own struct", "struct S {\n\tf: ?fn(i32): i32\n}\n\nF(c: S) {\n\tS(f) := c\n\t_ = f\n}\n", ""},

		// Fields loops.
		{"fields loop", "F(c: cmod.CB) {\n\tfor name, v in fields(&c) {\n\t\t_ = name\n\t\t_ = v\n\t}\n}\n", "E1101@5:25"},
		{"fields loop mut", "F(c: cmod.CB) {\n\tvar d := c\n\tfor name, v in fields(mut d) {\n\t\t_ = name\n\t\t_ = v\n\t}\n}\n", "E1101@6:28"},
		{"fields loop lockstep", "F(c: cmod.CB, d: cmod.CB) {\n\tfor name, v, w in fields(&c, &d) {\n\t\t_ = name\n\t\t_ = v\n\t\t_ = w\n\t}\n}\n", "E1101@5:28"},
		{"fields loop alias", "F(c: cmod.AB) {\n\tfor name, v in fields(&c) {\n\t\t_ = name\n\t\t_ = v\n\t}\n}\n", "E1101@5:25"},
		{"fields loop array", "F(c: cmod.Arr) {\n\tfor name, v in fields(&c) {\n\t\t_ = name\n\t\t_ = v\n\t}\n}\n", "E1101@5:25"},
		{"fields loop by reference", "F(c: &cmod.CB) {\n\tfor name, v in fields(&c) {\n\t\t_ = name\n\t\t_ = v\n\t}\n}\n", "E1101@5:25"},
		{"fields loop nested reads", "F(h: cmod.Holder) {\n\tfor name, v in fields(&h) {\n\t\t_ = name\n\t\t_ = v\n\t}\n}\n", ""},
		{"fields loop no fn", "F(c: cmod.NoFn) {\n\tfor name, v in fields(&c) {\n\t\t_ = name\n\t\t_ = v\n\t}\n}\n", ""},
		{"fields loop in unsafe", "F(c: cmod.CB) {\n\tunsafe \"test\" {\n\t\tfor name, v in fields(&c) {\n\t\t\t_ = name\n\t\t\t_ = v\n\t\t}\n\t}\n}\n", ""},
		{"fields loop own struct", "struct S {\n\tf: ?fn(i32): i32\n}\n\nF(c: S) {\n\tfor name, v in fields(&c) {\n\t\t_ = name\n\t\t_ = v\n\t}\n}\n", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, true)
			cm := w.add("cmod", opt{unsafe: true}, cFnSrc)
			cm.wantClean(t)
			w.cfg.CImport = func(id types.ModuleID) bool { return id == cm.id }
			checkBodyIn(t, w, opt{unsafe: true}, tc.want, "import cmod\n\n\n"+tc.src)
		})
	}
}

// TestE1101_CFnPointerBindingModule: the binding module reads its own
// structs' function pointers by every position without unsafe.
func TestE1101_CFnPointerBindingModule(t *testing.T) {
	t.Parallel()
	w := newWorld(t, true)
	var id types.ModuleID
	w.cfg.CImport = func(m types.ModuleID) bool { return m == id }
	b := w.add("cmod", opt{unsafe: true}, cFnSrc)
	id = b.id
	b.wantClean(t)
	if ds := b.bodyDiags(t); len(ds) != 0 {
		t.Fatalf("binding module: %s", dump(w, ds))
	}
}
