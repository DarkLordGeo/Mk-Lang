// Why: a C function that returns a record over-aligned by an attribute after
// its closing brace returns it through a hidden pointer, as it does any
// record over 8 bytes; a binding that gives such a record its fields' size
// (4 bytes) calls the function as if the result came back in a register, so
// the first argument becomes the address C writes through and the program
// faults.
// What: TestCImport_OverAlignedTrailingByValue: over the header
// `struct T1 { int a; } __attribute__((aligned(16))); struct T4 { char c;
// struct T1 t; }; struct T1 t_make(int v);`, a program calling
// p.t_make(41) is refused at check, with t_make skipped as an over-aligned
// record by value, and never built and run; a program passing T1 and T4
// behind pointers builds, runs, and agrees with C on the records' sizes,
// alignments, offsets and values, at dev, release and on the native
// backend.
// How: byValuePackage writes the package; the first program is built once
// and, when the build succeeds, run so the failure shows what it did; the
// second prints the number of layout mismatches against C's table and the
// values each side read.

package driver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mk/internal/types"
)

// byValueHeader begins with the three lines that reproduce the fault.
const byValueHeader = `struct T1 { int a; } __attribute__((aligned(16)));
struct T4 { char c; struct T1 t; };
struct T1 t_make(int v);
long long p_layout(int k);
int p_aligned(const void *p);
void t_fill(struct T1 *out, int v);
long long t4_read(const struct T4 *s);
void t4_write(struct T4 *s, int v);
`

func byValuePackage(main string) map[string]string {
	return map[string]string{
		"pkg.mk": manifest(map[string]string{"name": `"p"`, "bins": `[pkg.Bin(name: "p", root: "app", link_script: "", cpu: "", subsystem: "console")]`,
			"c_sources":      `[pkg.CSource(path: "p.c", flags: [])]`,
			"c_imports":      `[pkg.CImport(name: "p", headers: ["p.h"], defines: [], macros: [], vendor: false)]`,
			"unsafe_modules": `["app"]`}),
		"p.h": byValueHeader,
		"p.c": `#include <stddef.h>
#include <stdint.h>
#include "p.h"
static const long long table[] = {
    sizeof(struct T1), _Alignof(struct T1), sizeof(struct T4), _Alignof(struct T4), offsetof(struct T4, t),
};
struct T1 t_make(int v) { struct T1 t = {v}; return t; }
long long p_layout(int k) { return table[k]; }
int p_aligned(const void *p) { return ((uintptr_t)p % 16) == 0; }
void t_fill(struct T1 *out, int v) { out->a = v; }
long long t4_read(const struct T4 *s) { return s->c * 1000LL + s->t.a; }
void t4_write(struct T4 *s, int v) { s->c = 5; s->t.a = v; }
`,
		"app/main.mk": main,
	}
}

const byValueCall = `import c.p

export Main(sys: &System): WriteError!void {
    unsafe "t_make is C" {
        t := p.t_make(41)
        try sys.Print("{a}\n", (a: t.a))
    }
}
`

const byValuePointers = `import c.p
import std.mem
import std.raw

export Main(sys: &System): WriteError!void {
    var out := sys.Stdout()
    var mk: [5]int = [0, 0, 0, 0, 0]
    mk[0] = SizeOf[p.T1]()
    mk[1] = AlignOf[p.T1]()
    mk[2] = SizeOf[p.T4]()
    mk[3] = AlignOf[p.T4]()
    mk[4] = mem.OffsetOf[p.T4]("t")
    var bad := 0
    var t := mem.Zeroed[p.T1]()
    var s := mem.Zeroed[p.T4]()
    unsafe "p's functions read and write the records they are given" {
        for i in 0..5 {
            if mk[i] != int(p.p_layout(Trunc[i32](i))) {
                bad = bad + 1
            }
        }
        al := p.p_aligned(raw.PtrCast[p.T1, void](raw.Of(&s.t)))
        p.t_fill(raw.OfMut(mut t), 41)
        s.c = 7
        s.t.a = 11
        r := p.t4_read(raw.Of(&s))
        p.t4_write(raw.OfMut(mut s), 43)
        try Print(mut out, "bad {bad} aligned {al} t {ta} C read {r} Mk read {sc} {sa}\n", (bad, al, ta: t.a, r, sc: s.c, sa: s.t.a))
    }
}
`

// TestCImport_OverAlignedTrailingByValue: the call that faulted is refused
// at check, and the records cross behind pointers with C's layout.
func TestCImport_OverAlignedTrailingByValue(t *testing.T) {
	tools := needTools(t)
	cache := t.TempDir()
	t.Run("call", func(t *testing.T) {
		dir := writeTree(t, byValuePackage(byValueCall))
		s, err := NewSession(Config{Root: dir, Profile: types.Dev, Backend: BackendLLVM, Tools: tools, CacheDir: cache})
		if err != nil {
			t.Fatal(err)
		}
		r, paths, err := s.Build(filepath.Join(t.TempDir(), "p"+exeSuffix(HostTarget())))
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Report.Diags) == 0 && len(paths) == 1 {
			out, errOut, code := runExe(t, HostTarget(), paths[0], "")
			view, _ := os.ReadFile(filepath.Join(dir, "gen", HostTarget().Name, "c", "p.mk"))
			t.Fatalf("t_make crossed the call by value: the program built and ran with exit %d, stdout %q, stderr %q\n%s", code, out, errOut, view)
		}
		text := r.Report.Text(r.Sources)
		if !strings.Contains(text, "t_make") {
			t.Errorf("the build failed, but not on t_make:\n%s", text)
		}
		why := strings.Join(s.CImportWhy("t_make"), "\n")
		if !strings.Contains(why, "c.p: t_make (func) was skipped: over-aligned record, by value") {
			t.Errorf("mk cimport --why t_make: %q", why)
		}
	})
	dir := writeTree(t, byValuePackage(byValuePointers))
	want := "bad 0 aligned 1 t 41 C read 7011 Mk read 5 43\n"
	for _, c := range []struct {
		name    string
		prof    types.Profile
		backend BackendMode
	}{{"dev", types.Dev, BackendLLVM}, {"release", types.Release, BackendLLVM}, {"native", types.Dev, BackendNative}} {
		t.Run("pointers-"+c.name, func(t *testing.T) {
			s, err := NewSession(Config{Root: dir, Profile: c.prof, Backend: c.backend, Tools: tools, CacheDir: cache})
			if err != nil {
				t.Fatal(err)
			}
			r, paths, err := s.Build(filepath.Join(t.TempDir(), "p"+exeSuffix(HostTarget())))
			if err != nil {
				t.Fatal(err)
			}
			if len(r.Report.Diags) > 0 || len(paths) != 1 {
				view, _ := os.ReadFile(filepath.Join(dir, "gen", HostTarget().Name, "c", "p.mk"))
				t.Fatalf("build:\n%s\n%s", r.Report.Text(r.Sources), view)
			}
			out, errOut, code := runExe(t, HostTarget(), paths[0], "")
			if code != 0 || out != want {
				t.Errorf("exit %d, stdout %q, stderr %q; want %q", code, out, errOut, want)
			}
		})
	}
}
