// Why: the binding's layouts are only as right as the run that reads them
// from Clang, and that run must reach every record the unit declares, or a
// record that bound with its fields becomes one only a pointer reaches.
// What: TestRecordLayouts_Trailing: records over-aligned by an attribute
// after the brace (a struct, a union, typedefs of unnamed ones, one named
// only through a pointer typedef, one inside another reached only through a
// pointer member, one only a variable has) get C's size, alignment and
// offsets, a macro named like a tag, typedef, member or variable does not
// rewrite the trailer, and a typedef-named record's layout is filed under
// its own key. TestRecordLayouts_SameAsAtTheBrace: over headers with no
// attribute after a brace, every complete record has a layout, and it is
// the one Clang gives at the closing brace; with MK_CIMPORT_WINDOWS_SDK
// set, the same over windows.h and the Direct3D 12, DXGI and shader
// compiler headers, where only records an attribute after the brace
// over-aligns may differ.
// How: reads the unit's AST with clang, runs recordLayouts and, for the
// comparison, `-fdump-record-layouts-complete` over the same unit.

package cimport

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// layoutUnit writes files into a temporary directory, reads the unit of
// the imports' headers for target and returns it with what a layout run
// needs.
func layoutUnit(t *testing.T, r Request, files map[string]string) (u *unit, base []string, tu, work string) {
	t.Helper()
	tl, rd := clangFor(t)
	dir := t.TempDir()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r.Include = append(r.Include, dir)
	r.WorkDir = filepath.Join(dir, ".work")
	if err := os.MkdirAll(r.WorkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tu = unitText(r.Imports)
	if err := os.WriteFile(filepath.Join(r.WorkDir, "tu.c"), []byte(tu), 0o644); err != nil {
		t.Fatal(err)
	}
	base = baseArgs(r, rd)
	args := append(append([]string{}, base...), "-fsyntax-only", "-Xclang", "-ast-dump=json", "tu.c")
	serr, err := tl.StreamClang(context.Background(), args, r.WorkDir, func(rd io.Reader) error {
		var e error
		u, e = readUnit(rd)
		return e
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, serr)
	}
	return u, base, tu, r.WorkDir
}

const trailingLayoutHeader = `struct T1 { int a; } __attribute__((aligned(16)));
typedef struct { int a; } __attribute__((aligned(16))) T2;
union TU { int i; char c; } __attribute__((aligned(32)));
typedef union { int i; float f; } __attribute__((aligned(16))) TU2;
typedef struct { int a; } __attribute__((aligned(16))) *PTA, TA2;
typedef struct { short s; } __attribute__((aligned(32))) *POnly;
struct T4 { char c; struct T1 t; union { char k; struct T1 u; }; };
struct P { char c; struct { int q; } __attribute__((aligned(64))) *pp; struct { int r; } __attribute__((aligned(32))) arr[2]; };
extern struct { int v; } __attribute__((aligned(32))) only_var;
#define T1 nothing
#define a nothing
#define pp nothing
#define arr nothing
#define only_var nothing
#define T2 nothing
`

// TestRecordLayouts_Trailing: every record of the header has C's layout,
// read after the unit.
func TestRecordLayouts_Trailing(t *testing.T) {
	for _, target := range []string{"x86_64-windows", "x86_64-linux"} {
		t.Run(target, func(t *testing.T) {
			tl, _ := clangFor(t)
			u, base, tu, work := layoutUnit(t, Request{Target: target, Triple: ParseTriple(target), Imports: []Import{{Name: "l", Headers: []string{"l.h"}}}},
				map[string]string{"l.h": trailingLayoutHeader})
			lay, err := recordLayouts(context.Background(), tl, base, work, tu, u)
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range u.decls {
				if d.kind == dRecord && d.complete && lay[d.dumpKey] == nil {
					t.Errorf("record %q (%s) has no layout\n%s", d.name, d.dumpKey, layoutTrailer(u))
				}
			}
			check := func(key string, size, align int64, offs ...int64) {
				t.Helper()
				l := lay[key]
				if l == nil {
					t.Errorf("%s: no layout", key)
					return
				}
				if l.size != size || l.align != align {
					t.Errorf("%s: sizeof %d align %d, want %d %d", key, l.size, l.align, size, align)
				}
				for i, o := range offs {
					if i >= len(l.fields) || l.fields[i].bit != o*8 {
						t.Errorf("%s: member %d not at byte %d: %+v", key, i, o, l.fields)
					}
				}
			}
			check("struct T1", 16, 16, 0)
			check("union TU", 32, 32, 0, 0)
			check("struct T4", 48, 16, 0, 16, 32)
			check("struct P", 96, 32, 0, 8, 32)
			byTypedef := func(name string) string {
				for _, d := range u.decls {
					if d.kind == dTypedef && d.name == name {
						if r := u.byID[d.owned]; r != nil {
							return r.dumpKey
						}
						if a := anonOf(d.under); a != "" {
							return "anon:" + normPath(a)
						}
						_, ct := reach("", d.under)
						if ct != nil && ct.kind == tRecord {
							kw := "struct "
							if ct.union {
								kw = "union "
							}
							if r := u.tags[kw+ct.name]; r != nil {
								return r.dumpKey
							}
						}
					}
				}
				t.Fatalf("no record for typedef %s", name)
				return ""
			}
			check(byTypedef("T2"), 16, 16, 0)
			check(byTypedef("TU2"), 16, 16, 0, 0)
			check(byTypedef("TA2"), 16, 16, 0)
			check(byTypedef("PTA"), 16, 16, 0)
			check(byTypedef("POnly"), 32, 32, 0)
			var pp, arr, onlyVar, member string
			for _, d := range u.decls {
				switch {
				case d.kind == dRecord && d.name == "P":
					pp, arr = d.fields[1].anon.dumpKey, d.fields[2].anon.dumpKey
				case d.kind == dRecord && d.name == "T4":
					member = d.fields[2].anon.dumpKey
				case d.kind == dVar && d.name == "only_var":
					onlyVar = "anon:" + normPath(anonOf(d.vt))
				}
			}
			check(pp, 64, 64, 0)
			check(arr, 32, 32, 0)
			check(member, 16, 16, 0, 0)
			check(onlyVar, 32, 32, 0)
		})
	}
}

// atTheBrace is Clang's layouts taken at each record's closing brace.
func atTheBrace(t *testing.T, base []string, work string) map[string]*recLayout {
	t.Helper()
	tl, _ := clangFor(t)
	args := append(append([]string{}, base...), "-fsyntax-only", "-Xclang", "-fdump-record-layouts-complete", "tu.c")
	dump, stderr, err := tl.RunClang(context.Background(), args, work)
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	return parseLayouts(string(dump))
}

// sameLayouts checks that every complete record of u has a layout in got
// and, unless differ names it, the one in old.
func sameLayouts(t *testing.T, u *unit, got, old map[string]*recLayout, differ map[string]bool) {
	t.Helper()
	n, bad := 0, 0
	for _, d := range u.decls {
		if d.kind != dRecord || !d.complete || d.dumpKey == "" {
			continue
		}
		n++
		g, o := got[d.dumpKey], old[d.dumpKey]
		switch {
		case g == nil && o != nil:
			bad++
			if bad <= 20 {
				t.Errorf("record %q (%s) has no layout; at the brace it has one", d.name, d.dumpKey)
			}
		case g == nil || o == nil || differ[d.name]:
		case g.size != o.size || g.align != o.align || len(g.fields) != len(o.fields):
			bad++
			if bad <= 20 {
				t.Errorf("record %q (%s): sizeof %d align %d, at the brace %d %d", d.name, d.dumpKey, g.size, g.align, o.size, o.align)
			}
		default:
			for i := range g.fields {
				if g.fields[i] != o.fields[i] {
					bad++
					if bad <= 20 {
						t.Errorf("record %q (%s): member %d %+v, at the brace %+v", d.name, d.dumpKey, i, g.fields[i], o.fields[i])
					}
					break
				}
			}
		}
	}
	if bad > 0 {
		t.Errorf("%d of %d records differ", bad, n)
	}
	t.Logf("%d complete records compared", n)
}

// TestRecordLayouts_SameAsAtTheBrace: with no attribute after a brace,
// the layouts read after the unit are those read at each brace.
func TestRecordLayouts_SameAsAtTheBrace(t *testing.T) {
	tl, _ := clangFor(t)
	nested := `struct N { int k; struct { char c; double d; } in; union { int i; float f; }; struct { short s; } *p, arr[3]; };
typedef struct { struct { int z; } *deep; } ND, *PND;
extern struct { long long w; } nv;
struct Flex16 { int n; _Alignas(16) char data[]; };
`
	for _, target := range []string{"x86_64-windows", "x86_64-linux"} {
		t.Run(target, func(t *testing.T) {
			u, base, tu, work := layoutUnit(t, Request{Target: target, Triple: ParseTriple(target), Imports: []Import{{Name: "s", Headers: []string{"s.h", "oa.h", "n.h"}}}},
				map[string]string{"s.h": sampleHeader, "oa.h": overAlignHeader, "n.h": nested})
			got, err := recordLayouts(context.Background(), tl, base, work, tu, u)
			if err != nil {
				t.Fatal(err)
			}
			sameLayouts(t, u, got, atTheBrace(t, base, work), nil)
		})
	}
	t.Run("windows-sdk", func(t *testing.T) {
		if os.Getenv("MK_CIMPORT_WINDOWS_SDK") == "" {
			t.Skip("MK_CIMPORT_WINDOWS_SDK is not set")
		}
		dirs := sdkInclude(t)
		sys, err := SystemFor("x86_64-windows", dirs, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		u, base, tu, work := layoutUnit(t, Request{Target: "x86_64-windows", Triple: sys.Triple, Sysroot: sys.Dirs,
			Imports: []Import{{Name: "dx", Headers: []string{"windows.h", "d3d12.h", "dxgi1_6.h", "d3dcompiler.h"}}}}, nil)
		got, err := recordLayouts(context.Background(), tl, base, work, tu, u)
		if err != nil {
			t.Fatal(err)
		}
		sameLayouts(t, u, got, atTheBrace(t, base, work), nil)
		if !strings.Contains(layoutTrailer(u), "sizeof") {
			t.Error("the trailer takes no size")
		}
	})
}
