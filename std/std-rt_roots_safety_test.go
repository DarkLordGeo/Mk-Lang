// Why: a RootScope slot is a raw 64-bit word, so safe code must neither
// rewrite slots through Visit (a forged reference or fn value, an invalid
// bool) nor root a value whose loans end before the root is read back (a
// dangling reference out of Get).
//
// What: TestRt_RootScopeSafetyRejections, TestRt_RootScopeSafetyAccepts,
// TestRt_RootScopeSafetyCrossModule and TestRt_RootScopeVisitUnsafeRuns.
//
// How: mk check over single-file programs on every target (a rejection must
// name its code, an accept must check clean), mk check over a two-module
// package, and an unsafe_modules package that relocates roots through Visit
// and panics on re-entrant Visit and Push during Visit, built in dev,
// release and the native backend and run.

package std

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// rootsSafetyTargets are the targets every check case runs on.
var rootsSafetyTargets = []string{"x86_64-windows", "x86_64-linux", "aarch64-linux", "aarch64-macos", "x86_64-macos", "x86_64-nutshell", "aarch64-nutshell"}

type rootsSafetyCase struct {
	name string
	src  string
	want []string // any one of these codes; empty means the program checks clean
}

// rootsSafetyCheck writes each case as its own file under one std copy and
// checks it on every target.
func rootsSafetyCheck(t *testing.T, cases []rootsSafetyCase) {
	t.Helper()
	root, stdDir := missStd(t)
	for _, tc := range cases {
		file := tc.name + ".mk"
		if err := os.WriteFile(filepath.Join(root, file), []byte(tc.src), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, tgt := range rootsSafetyTargets {
			t.Run(tc.name+"/"+tgt, func(t *testing.T) {
				out, status := mkCmd(t, root, stdDir, "check", "--target", tgt, file)
				if len(tc.want) == 0 {
					if status != 0 {
						t.Fatalf("mk check %s: status %d, want clean\n%s", file, status, out)
					}
					return
				}
				if status == 0 {
					t.Fatalf("mk check %s: checked clean, want one of %v", file, tc.want)
				}
				for _, w := range tc.want {
					if strings.Contains(out, w) {
						return
					}
				}
				t.Fatalf("mk check %s: status %d, want one of %v\n%s", file, status, tc.want, out)
			})
		}
	}
}

func TestRt_RootScopeSafetyRejections(t *testing.T) {
	rootsSafetyCheck(t, []rootsSafetyCase{
		{
			name: "visit_in_safe_code",
			src: `import std.runtime

Deref(p: &int): int {
    return *p
}

export Main(sys: &System): WriteError!void {
    var rs := runtime.RootScope.New()
    defer rs.Free()
    var r := rs.Push(u64(1))
    defer r.Pop()
    rs.Visit(fn(slot: mut u64) {
        *slot = 16
    })
    try sys.Print("{v}\n", (v: r.Get()))
}
`,
			want: []string{"E1101"},
		},
		{
			name: "visit_in_safe_helper",
			src: `import std.runtime

Forge(rs: &runtime.RootScope) {
    rs.Visit(fn(slot: mut u64) {
        *slot = 16
    })
}

export Main(sys: &System) {
    _ = sys
    var rs := runtime.RootScope.New()
    defer rs.Free()
    Forge(&rs)
}
`,
			want: []string{"E1101"},
		},
		{
			name: "visit_in_safe_generic",
			src: `import std.runtime

Relocate[T: Plain](rs: &runtime.RootScope, v: T) {
    _ = v
    rs.Visit(fn(slot: mut u64) {
        *slot = *slot + 8
    })
}

export Main(sys: &System) {
    _ = sys
    var rs := runtime.RootScope.New()
    defer rs.Free()
    Relocate[u64](&rs, 1)
}
`,
			want: []string{"E1101"},
		},
		{
			name: "visit_named_as_value",
			src: `import std.runtime

Bump(slot: mut u64) {
    *slot = *slot + 1
}

export Main(sys: &System) {
    _ = sys
    var rs := runtime.RootScope.New()
    defer rs.Free()
    f := runtime.RootScope.Visit
    f(&rs, Bump)
}
`,
			want: []string{"E1101", "E0705"},
		},
		{
			name: "push_local_ref_returned",
			src: `import std.runtime

Make(rs: &runtime.RootScope): runtime.Root[&int] from rs {
    x := 41
    return rs.Push[&int](&x)
}

export Main(sys: &System): WriteError!void {
    var rs := runtime.RootScope.New()
    defer rs.Free()
    r := Make(&rs)
    defer r.Pop()
    n := *r.Get()
    try sys.Print("{n}\n", (n: n))
}
`,
			want: []string{"E0603", "E0505", "E0605"},
		},
		{
			name: "push_local_ref_direct",
			src: `import std.runtime

export Main(sys: &System): WriteError!void {
    var rs := runtime.RootScope.New()
    defer rs.Free()
    x := 41
    r := rs.Push[&int](&x)
    defer r.Pop()
    n := *r.Get()
    try sys.Print("{n}\n", (n: n))
}
`,
			want: []string{"E0605", "E0505"},
		},
		{
			name: "push_param_ref_without_into",
			src: `import std.runtime

Keep(rs: &runtime.RootScope, p: &int): runtime.Root[&int] from rs {
    return rs.Push(p)
}

export Main(sys: &System) {
    _ = sys
    var rs := runtime.RootScope.New()
    defer rs.Free()
    x := 1
    r := Keep(&rs, &x)
    r.Pop()
}
`,
			want: []string{"E0602", "E0604", "E0505", "E0605", "E0603"},
		},
		{
			name: "push_param_ref_into_scope",
			src: `import std.runtime

Keep(rs: &runtime.RootScope, p: &int into rs): runtime.Root[&int] from rs {
    return rs.Push(p)
}

export Main(sys: &System) {
    _ = sys
    var rs := runtime.RootScope.New()
    defer rs.Free()
    x := 1
    r := Keep(&rs, &x)
    r.Pop()
}
`,
			want: []string{"E0605", "E0505"},
		},
		{
			name: "set_local_ref_through_param",
			src: `import std.runtime

const G: int = 7

Swap(r: &runtime.Root[&int]) {
    x := 41
    r.Set(&x)
}

export Main(sys: &System): WriteError!void {
    var rs := runtime.RootScope.New()
    defer rs.Free()
    r := rs.Push[&int](&G)
    defer r.Pop()
    Swap(&r)
    n := *r.Get()
    try sys.Print("{n}\n", (n: n))
}
`,
			want: []string{"E0505", "E0605"},
		},
		{
			name: "set_loop_local_ref",
			src: `import std.runtime

const G: int = 7

export Main(sys: &System): WriteError!void {
    var rs := runtime.RootScope.New()
    defer rs.Free()
    r := rs.Push[&int](&G)
    defer r.Pop()
    for i in 0..3 {
        x := i
        r.Set(&x)
    }
    n := *r.Get()
    try sys.Print("{n}\n", (n: n))
}
`,
			want: []string{"E0505", "E0605"},
		},
		{
			name: "push_through_struct_field",
			src: `import std.runtime

struct Ctx {
    rs: &runtime.RootScope
}

Keep(c: &Ctx): runtime.Root[&int] from c {
    x := 3
    return c.rs.Push[&int](&x)
}

export Main(sys: &System) {
    _ = sys
    var rs := runtime.RootScope.New()
    defer rs.Free()
    c := Ctx(rs: &rs)
    r := Keep(&c)
    r.Pop()
}
`,
			want: []string{"E0603", "E0505", "E0605"},
		},
		{
			name: "push_generic_wrapper_without_into",
			src: `import std.runtime

Wrap[T: Plain](rs: &runtime.RootScope, v: T): runtime.Root[T] from rs
    requires SizeOf[T]() > 0 && SizeOf[T]() <= 8 && AlignOf[T]() <= 8
{
    return rs.Push(v)
}

export Main(sys: &System) {
    _ = sys
    var rs := runtime.RootScope.New()
    defer rs.Free()
    x := 2
    r := Wrap[&int](&rs, &x)
    r.Pop()
}
`,
			want: []string{"E0602", "E0604", "E0505", "E0605", "E0603"},
		},
		{
			name: "push_optional_ref",
			src: `import std.runtime

export Main(sys: &System) {
    _ = sys
    var rs := runtime.RootScope.New()
    defer rs.Free()
    x := 5
    o: ?&int = some(&x)
    r := rs.Push(o)
    r.Pop()
}
`,
			want: []string{"E0605", "E0505"},
		},
		{
			name: "set_frame_ref_get_escapes",
			src: `import std.runtime

const G: int = 7

Leak(rs: &runtime.RootScope): &int {
    x := 1
    r := rs.Push[&int](&G)
    r.Set(&x)
    v := r.Get()
    r.Pop()
    return v
}

export Main(sys: &System) {
    _ = sys
    var rs := runtime.RootScope.New()
    defer rs.Free()
    _ = Leak(&rs)
}
`,
			want: []string{"E0603", "E0503", "E0502", "E0505", "E0604"},
		},
		{
			name: "import_std_rt",
			src: `import std.rt

export Main(sys: &System) {
    _ = sys
    _ = rt.DefaultRootSlabSlots
}
`,
			want: []string{"E0202"},
		},
	})
}

func TestRt_RootScopeSafetyAccepts(t *testing.T) {
	rootsSafetyCheck(t, []rootsSafetyCase{
		{
			name: "word_values",
			src: `import std.runtime


export Main(sys: &System): WriteError!void {
    var rs := runtime.RootScope.NewWithSlab(2)
    defer rs.Free()
    var a := rs.Push(u64(1))
    defer a.Pop()
    var b := rs.Push(i32(-2))
    defer b.Pop()
    var c := rs.Push(true)
    defer c.Pop()
    var d := rs.Push(2.5)
    defer d.Pop()
    var f := rs.Push('x')
    defer f.Pop()
    a.Set(a.Get() + 1)
    b.Set(b.Get() - 1)
    c.Set(!c.Get())
    try sys.Print("{a} {b} {c} {d}\n", (a: a.Get(), b: b.Get(), c: c.Get(), d: d.Get()))
}
`,
		},
		{
			name: "static_carriers",
			src: `import std.runtime

const G: int = 7
const H: int = 8

Seven(): int {
    return 7
}

export Main(sys: &System): WriteError!void {
    var rs := runtime.RootScope.New()
    defer rs.Free()
    var r := rs.Push[&int](&G)
    defer r.Pop()
    r.Set(&H)
    var f := rs.Push[fn(): int](Seven)
    defer f.Pop()
    g := f.Get()
    try sys.Print("{a} {b}\n", (a: *r.Get(), b: g()))
}
`,
		},
		{
			name: "word_read_after_pop",
			src: `import std.runtime

Read(rs: &runtime.RootScope): u64 {
    r := rs.Push(u64(9))
    v := r.Get()
    r.Pop()
    return v
}

ReadDeferred(rs: &runtime.RootScope): u64 {
    r := rs.Push(u64(10))
    defer r.Pop()
    return r.Get()
}

SetThrough(r: &runtime.Root[u64], v: u64) {
    r.Set(v)
}

export Main(sys: &System): WriteError!void {
    var rs := runtime.RootScope.New()
    defer rs.Free()
    a := Read(&rs)
    b := ReadDeferred(&rs)
    var r := rs.Push(u64(0))
    defer r.Pop()
    SetThrough(&r, a + b)
    try sys.Print("{v}\n", (v: r.Get()))
}
`,
		},
		{
			name: "generic_wrapper_with_into",
			src: `import std.runtime

const G: int = 3

Wrap[T: Plain](rs: &runtime.RootScope, v: T into rs): runtime.Root[T] from rs
    requires SizeOf[T]() > 0 && SizeOf[T]() <= 8 && AlignOf[T]() <= 8
{
    return rs.Push(v)
}

export Main(sys: &System): WriteError!void {
    var rs := runtime.RootScope.New()
    defer rs.Free()
    var a := Wrap[u64](&rs, 4)
    defer a.Pop()
    var b := Wrap[&int](&rs, &G)
    defer b.Pop()
    try sys.Print("{a} {b}\n", (a: a.Get(), b: *b.Get()))
}
`,
		},
	})
}

// rootsWritePkg writes a package with modules src/<name>/<name>.mk (the
// entry module is "app") and returns its directory.
func rootsWritePkg(t *testing.T, root, unsafeMods string, mods map[string]string) string {
	t.Helper()
	dir := filepath.Join(root, "pkg")
	man := `const Package = pkg.Package(
    name: "rootsafe",
    bins: [pkg.Bin(name: "rootsafe", root: "src/app", subsystem: "console")],
    unsafe_modules: [` + unsafeMods + `],
)
`
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pkg.mk"), []byte(man), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, src := range mods {
		md := filepath.Join(dir, "src", name)
		if err := os.MkdirAll(md, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(md, name+".mk"), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestRt_RootScopeSafetyCrossModule(t *testing.T) {
	lib := `import std.runtime

export const G: int = 11

export struct Small3 {
    export a: u16
    export b: u8
}

export enum Color {
    Red
    Green
}

export struct Ref1 {
    export p: &int
}

/// Keep roots v in rs; v's loans must outlive rs.
export Keep[T: Plain](rs: &runtime.RootScope, v: T into rs): runtime.Root[T] from rs
    requires SizeOf[T]() > 0 && SizeOf[T]() <= 8 && AlignOf[T]() <= 8
{
    return rs.Push(v)
}

/// Relocate moves every root by delta.
export Relocate(rs: &runtime.RootScope, delta: u64) {
    unsafe "every slot of rs holds a u64 handle" {
        rs.Visit(fn(slot: mut u64) {
            *slot = *slot + delta
        })
    }
}
`
	cases := []struct {
		name string
		app  string
		want []string
	}{
		{
			name: "accept",
			app: `import std.runtime
import src.lib

export Main(sys: &System): WriteError!void {
    var rs := runtime.RootScope.New()
    defer rs.Free()
    var a := lib.Keep[u64](&rs, 5)
    defer a.Pop()
    var b := lib.Keep[&int](&rs, &lib.G)
    defer b.Pop()
    lib.Relocate(&rs, 0)
    try sys.Print("{a} {b}\n", (a: a.Get(), b: *b.Get()))
}
`,
		},
		{
			name: "plain_struct_values",
			app: `import std.runtime
import src.lib

export Main(sys: &System): WriteError!void {
    var rs := runtime.RootScope.New()
    defer rs.Free()
    var e := rs.Push(lib.Small3(a: 3, b: 4))
    defer e.Pop()
    var g := rs.Push(lib.Color.Green)
    defer g.Pop()
    var s := rs.Push(lib.Ref1(p: &lib.G))
    defer s.Pop()
    e.Set(lib.Small3(a: e.Get().a + 1, b: 9))
    g.Set(lib.Color.Red)
    try sys.Print("{a} {p}\n", (a: e.Get().a, p: *s.Get().p))
}
`,
		},
		{
			name: "struct_wrapping_local_ref",
			app: `import std.runtime
import src.lib

export Main(sys: &System) {
    _ = sys
    var rs := runtime.RootScope.New()
    defer rs.Free()
    x := 5
    var s := rs.Push(lib.Ref1(p: &x))
    s.Pop()
}
`,
			want: []string{"E0605", "E0505"},
		},
		{
			name: "local_ref_across_module",
			app: `import std.runtime
import src.lib

export Main(sys: &System) {
    _ = sys
    var rs := runtime.RootScope.New()
    defer rs.Free()
    x := 5
    var b := lib.Keep[&int](&rs, &x)
    b.Pop()
}
`,
			want: []string{"E0605", "E0505"},
		},
		{
			name: "visit_outside_unsafe_module",
			app: `import std.runtime

export Main(sys: &System) {
    _ = sys
    var rs := runtime.RootScope.New()
    defer rs.Free()
    rs.Visit(fn(slot: mut u64) {
        *slot = 0
    })
}
`,
			want: []string{"E1101"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, stdDir := missStd(t)
			dir := rootsWritePkg(t, root, `"src/lib"`, map[string]string{"lib": lib, "app": tc.app})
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

func TestRt_RootScopeVisitUnsafeRuns(t *testing.T) {
	app := `import std.raw
import std.runtime

const G: int = 7

struct Obj {
    v: u64
}

Relocate(rs: &runtime.RootScope, delta: u64) {
    unsafe "every slot of rs holds a u64 handle" {
        rs.Visit(fn(slot: mut u64) {
            *slot = *slot + delta
        })
    }
}

Panics(mode: str) {
    var rs := runtime.RootScope.NewWithSlab(2)
    defer rs.Free()
    if mode == "revisit" {
        unsafe "the visitors write no slot" {
            rs.Visit(fn(slot: mut u64) {
                _ = slot
            })
            var r := rs.Push(u64(1))
            defer r.Pop()
            rs.Visit(fn(slot: mut u64) {
                _ = slot
                unsafe "the inner visitor writes no slot" {
                    rs.Visit(fn(inner: mut u64) {
                        _ = inner
                    })
                }
            })
        }
        return
    }
    if mode == "visitpush" {
        var r := rs.Push(u64(1))
        defer r.Pop()
        unsafe "the visitor writes no slot" {
            rs.Visit(fn(slot: mut u64) {
                _ = slot
                var r2 := rs.Push(u64(2))
                r2.Pop()
            })
        }
    }
}

export Main(sys: &System): WriteError!void {
    if sys.args.Len() > 1 {
        Panics(sys.args[1])
        return
    }
    // Handles in rs move; the pointer and the static reference in keep do not.
    var keep := runtime.RootScope.New()
    defer keep.Free()
    var o := Obj(v: 5)
    var p := keep.Push(raw.OfMut(mut o))
    defer p.Pop()
    var g := keep.Push[&int](&G)
    defer g.Pop()
    var rs := runtime.RootScope.NewWithSlab(2)
    defer rs.Free()
    var a := rs.Push(u64(0x1000))
    defer a.Pop()
    var b := rs.Push(u64(0x2000))
    defer b.Pop()
    var c := rs.Push(u64(0x3000))
    defer c.Pop()
    Relocate(&rs, 0)
    Relocate(&rs, 0x10)
    Relocate(&rs, 0x10)
    a.Set(a.Get() + 1)
    var pv: u64 = 0
    unsafe "p roots o, which outlives it" {
        pv = (*p.Get()).v
    }
    try sys.Print("{n} {s} {a:x} {b:x} {c:x} {g} {pv}\n", (n: rs.Len(), s: rs.Slabs(), a: a.Get(), b: b.Get(), c: c.Get(), g: *g.Get(), pv: pv))
}
`
	root, stdDir := missStd(t)
	dir := rootsWritePkg(t, root, `"src/app"`, map[string]string{"app": app})
	builds := []struct {
		name  string
		flags []string
	}{
		{"dev", nil},
		{"release", []string{"--release"}},
		{"native", []string{"--backend=native"}},
	}
	for _, b := range builds {
		t.Run(b.name, func(t *testing.T) {
			exe := filepath.Join(dir, "rootsafe-"+b.name)
			if runtime.GOOS == "windows" {
				exe += ".exe"
			}
			args := append([]string{"build"}, b.flags...)
			args = append(args, "-o", exe, ".")
			if out, status := mkCmd(t, dir, stdDir, args...); status != 0 {
				if strings.Contains(out, "no usable LLVM") {
					t.Skipf("needs the LLVM toolchain: %s", out)
				}
				t.Fatalf("mk build %s: status %d\n%s", b.name, status, out)
			}
			r := runNative(t, exe, "")
			if r.code != 0 || strings.ReplaceAll(r.stdout, "\r\n", "\n") != "3 2 1021 2020 3020 7 5\n" {
				t.Fatalf("run: exit %d, stdout %q, want \"3 2 1021 2020 3020 7 5\"\nstderr:\n%s", r.code, r.stdout, r.stderr)
			}
			for _, p := range []struct{ mode, want string }{
				{"revisit", "runtime.RootScope.Visit: re-entrant Visit"},
				{"visitpush", "runtime.RootScope.Push: cannot push while Visit is active"},
			} {
				r := runNative(t, exe, "", p.mode)
				if r.code != 101 || !strings.Contains(r.stderr, p.want) {
					t.Errorf("%s: exit %d, want 101 with %q\nstderr:\n%s", p.mode, r.code, p.want, r.stderr)
				}
			}
		})
	}
}
