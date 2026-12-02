// Why: Push and Set admit only loans that outlive the scope (a scope from
// New takes only static loans), so a value Root.Get reads back stays valid
// after Pop; Get must not tie its result to the Root, or reading a static
// reference or fn value and popping the root no longer compiles, while a
// frame reference must still never come back out of a root.
//
// What: TestRt_RootScopeReadBack, TestRt_RootScopeReadBackCrossModule and
// TestRt_RootScopeReadBackRuns.
//
// How: mk check over single-file programs on every target with the
// rootsSafetyCheck helper (accepts check clean, rejections name a code), mk
// check over a two-module package whose plain struct holds a static
// reference, and one built and run program that reads static values after
// Pop.

package std

import (
	"strings"
	"testing"
)

func TestRt_RootScopeReadBack(t *testing.T) {
	rootsSafetyCheck(t, []rootsSafetyCase{
		{
			name: "static_ref_read_after_pop",
			src: `import std.runtime

const G: int = 7

export Main(sys: &System): WriteError!void {
    var rs := runtime.RootScope.New()
    defer rs.Free()
    r := rs.Push[&int](&G)
    g := r.Get()
    r.Pop()
    try sys.Print("{g}\n", (g: *g))
}
`,
		},
		{
			name: "static_ref_returned_under_defer",
			src: `import std.runtime

const G: int = 7

First(rs: &runtime.RootScope): &int {
    r := rs.Push[&int](&G)
    defer r.Pop()
    return r.Get()
}

export Main(sys: &System): WriteError!void {
    var rs := runtime.RootScope.New()
    defer rs.Free()
    a := First(&rs)
    try sys.Print("{a}\n", (a: *a))
}
`,
		},
		{
			name: "fn_value_returned_under_defer",
			src: `import std.runtime

Seven(): int {
    return 7
}

Fn(rs: &runtime.RootScope): fn(): int {
    r := rs.Push[fn(): int](Seven)
    defer r.Pop()
    return r.Get()
}

export Main(sys: &System): WriteError!void {
    var rs := runtime.RootScope.New()
    defer rs.Free()
    f := Fn(&rs)
    try sys.Print("{v}\n", (v: f()))
}
`,
		},
		{
			name: "fn_value_read_after_pop",
			src: `import std.runtime

Seven(): int {
    return 7
}

export Main(sys: &System): WriteError!void {
    var rs := runtime.RootScope.New()
    defer rs.Free()
    r := rs.Push[fn(): int](Seven)
    f := r.Get()
    r.Pop()
    try sys.Print("{v}\n", (v: f()))
}
`,
		},
		{
			name: "static_ref_set_then_read_after_pop",
			src: `import std.runtime

const G: int = 7
const H: int = 8

export Main(sys: &System): WriteError!void {
    var rs := runtime.RootScope.New()
    defer rs.Free()
    r := rs.Push[&int](&G)
    r.Set(&H)
    h := r.Get()
    r.Pop()
    try sys.Print("{h}\n", (h: *h))
}
`,
		},
		{
			name: "static_ref_kept_across_loop_pops",
			src: `import std.runtime

const G: int = 7

export Main(sys: &System): WriteError!void {
    var rs := runtime.RootScope.New()
    defer rs.Free()
    var last: &int = &G
    for i in 0..3 {
        _ = i
        r := rs.Push[&int](&G)
        last = r.Get()
        r.Pop()
    }
    try sys.Print("{v}\n", (v: *last))
}
`,
		},
		{
			name: "static_ref_through_param_scope",
			src: `import std.runtime

const G: int = 7

Read(rs: &runtime.RootScope, p: &int into rs): &int from rs {
    r := rs.Push[&int](p)
    defer r.Pop()
    return r.Get()
}

export Main(sys: &System): WriteError!void {
    var rs := runtime.RootScope.New()
    defer rs.Free()
    v := Read(&rs, &G)
    try sys.Print("{v}\n", (v: *v))
}
`,
		},
		{
			name: "param_ref_set_get_returned",
			src: `import std.runtime

const G: int = 7

Leak(rs: &runtime.RootScope, p: &int): &int {
    r := rs.Push[&int](&G)
    r.Set(p)
    v := r.Get()
    r.Pop()
    return v
}

export Main(sys: &System) {
    _ = sys
    var rs := runtime.RootScope.New()
    defer rs.Free()
    x := 1
    _ = Leak(&rs, &x)
}
`,
			want: []string{"E0605", "E0505", "E0603"},
		},
		{
			name: "local_scope_set_local_get_returned",
			src: `import std.runtime

const G: int = 7

Leak(): &int {
    x := 1
    var rs := runtime.RootScope.New()
    r := rs.Push[&int](&G)
    r.Set(&x)
    v := r.Get()
    r.Pop()
    rs.Free()
    return v
}

export Main(sys: &System) {
    _ = sys
    _ = Leak()
}
`,
			want: []string{"E0605", "E0505", "E0603"},
		},
		{
			name: "into_param_get_returned",
			src: `import std.runtime

Leak(rs: &runtime.RootScope, p: &int into rs): &int from rs {
    r := rs.Push[&int](p)
    v := r.Get()
    r.Pop()
    return v
}

export Main(sys: &System) {
    _ = sys
    var rs := runtime.RootScope.New()
    defer rs.Free()
    x := 1
    _ = Leak(&rs, &x)
}
`,
			want: []string{"E0605", "E0505"},
		},
		{
			name: "inner_local_set_read_after_its_scope",
			src: `import std.runtime

const G: int = 7

Swap(r: &runtime.Root[&int], p: &int) {
    r.Set(p)
}

export Main(sys: &System): WriteError!void {
    var rs := runtime.RootScope.New()
    defer rs.Free()
    r := rs.Push[&int](&G)
    var g: &int = &G
    if sys.args.Len() > 0 {
        x := 5
        Swap(&r, &x)
        g = r.Get()
    }
    r.Pop()
    try sys.Print("{g}\n", (g: *g))
}
`,
			want: []string{"E0605", "E0505"},
		},
		{
			name: "local_ref_read_after_pop",
			src: `import std.runtime

export Main(sys: &System): WriteError!void {
    var rs := runtime.RootScope.New()
    defer rs.Free()
    x := 3
    r := rs.Push[&int](&x)
    g := r.Get()
    r.Pop()
    try sys.Print("{g}\n", (g: *g))
}
`,
			want: []string{"E0605", "E0505"},
		},
	})
}

func TestRt_RootScopeReadBackCrossModule(t *testing.T) {
	lib := `export const G: int = 11

export struct Ref1 {
    export p: &int
}
`
	cases := []struct {
		name string
		app  string
		want []string
	}{
		{
			name: "struct_static_ref_after_pop",
			app: `import std.runtime
import src.lib

Wrapped(rs: &runtime.RootScope): lib.Ref1 {
    r := rs.Push(lib.Ref1(p: &lib.G))
    defer r.Pop()
    return r.Get()
}

export Main(sys: &System): WriteError!void {
    var rs := runtime.RootScope.New()
    defer rs.Free()
    w := Wrapped(&rs)
    s := rs.Push(lib.Ref1(p: &lib.G))
    v := s.Get()
    s.Pop()
    try sys.Print("{a} {b}\n", (a: *w.p, b: *v.p))
}
`,
		},
		{
			name: "struct_local_ref_after_pop",
			app: `import std.runtime
import src.lib

export Main(sys: &System): WriteError!void {
    var rs := runtime.RootScope.New()
    defer rs.Free()
    x := 5
    s := rs.Push(lib.Ref1(p: &x))
    v := s.Get()
    s.Pop()
    try sys.Print("{b}\n", (b: *v.p))
}
`,
			want: []string{"E0605", "E0505"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, stdDir := missStd(t)
			dir := rootsWritePkg(t, root, "", map[string]string{"lib": lib, "app": tc.app})
			for _, tgt := range rootsSafetyTargets {
				out, status := mkCmd(t, dir, stdDir, "check", "--target", tgt, ".")
				if len(tc.want) == 0 {
					if status != 0 {
						t.Fatalf("%s: mk check: status %d, want clean\n%s", tgt, status, out)
					}
					continue
				}
				ok := false
				for _, w := range tc.want {
					ok = ok || strings.Contains(out, w)
				}
				if status == 0 || !ok {
					t.Fatalf("%s: mk check: status %d, want one of %v\n%s", tgt, status, tc.want, out)
				}
			}
		})
	}
}

func TestRt_RootScopeReadBackRuns(t *testing.T) {
	src := `import std.runtime

const G: int = 7
const H: int = 8

Seven(): int {
    return 7
}

First(rs: &runtime.RootScope): &int {
    r := rs.Push[&int](&G)
    defer r.Pop()
    return r.Get()
}

Fn(rs: &runtime.RootScope): fn(): int {
    r := rs.Push[fn(): int](Seven)
    defer r.Pop()
    return r.Get()
}

export Main(sys: &System): WriteError!void {
    var rs := runtime.RootScope.NewWithSlab(1)
    defer rs.Free()
    a := First(&rs)
    f := Fn(&rs)
    r := rs.Push[&int](&G)
    r.Set(&H)
    h := r.Get()
    r.Pop()
    try sys.Print("{a} {b} {h} {n}\n", (a: *a, b: f(), h: *h, n: rs.Len()))
}
`
	exe := missBuild(t, src)
	r := runNative(t, exe, "")
	if r.code != 0 || strings.ReplaceAll(r.stdout, "\r\n", "\n") != "7 7 8 0\n" {
		t.Fatalf("run: exit %d, stdout %q, want \"7 7 8 0\"\nstderr:\n%s", r.code, r.stdout, r.stderr)
	}
}
