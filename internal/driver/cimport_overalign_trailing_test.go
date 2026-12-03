// Why: a C record over-aligned by an attribute after its closing brace
// must have, in Mk, the size, alignment and field offsets C gives it, and
// so must every record holding it, or C and Mk read each other's bytes at
// the wrong places; a function taking or returning one by value must not
// be bound, or the call passes the wrong thing.
// What: TestCImport_OverAlignedTrailingLayout: SizeOf, AlignOf and
// mem.OffsetOf of each such record and of records holding them equal C's
// sizeof, _Alignof and offsetof, as do the macros that take them; Mk's
// objects of them sit at their alignment; values written on one side are
// read on the other; at dev, release and on the native backend.
// How: overAlignTrailingPackage writes a package whose C source reports its
// layout table and reads and writes the records; the program prints the
// number of layout mismatches, the number of aligned objects and the values.

package driver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mk/internal/types"
)

const overAlignTrailingDriverHeader = `#include <stdint.h>
struct T1 { int a; } __attribute__((aligned(16)));
typedef struct { int a; } __attribute__((aligned(16))) T2;
struct T3 { int a, b; } __attribute__((aligned(64)));
struct T4 { char c; struct T1 t; };
union TU { int i; char c; } __attribute__((aligned(32)));
typedef union { int i; float f; } __attribute__((aligned(16))) TU2;
typedef struct { int a; } __attribute__((aligned(16))) *PTA, TA2;
typedef struct T5 { char c; T2 t2; struct T3 t3; } T5;
#define T1_SIZE sizeof(struct T1)
#define T4_SIZE sizeof(struct T4)
#define T3_ALIGN _Alignof(struct T3)
struct T1 t_make(int v);
long long tr_layout(int k);
int tr_aligned(const void *p, long long n);
long long tr_read(const struct T4 *s, const T5 *t, const union TU *u, const TA2 *a, const TU2 *v);
void tr_write(struct T4 *s, T5 *t, union TU *u, PTA a, TU2 *v);
`

func overAlignTrailingPackage() map[string]string {
	return map[string]string{
		"pkg.mk": manifest(map[string]string{"name": `"tr"`, "bins": `[pkg.Bin(name: "tr", root: "app", link_script: "", cpu: "", subsystem: "console")]`,
			"c_sources":      `[pkg.CSource(path: "tr.c", flags: [])]`,
			"c_imports":      `[pkg.CImport(name: "tr", headers: ["tr.h"], defines: [], macros: [], vendor: false)]`,
			"unsafe_modules": `["app"]`}),
		"tr.h": overAlignTrailingDriverHeader,
		"tr.c": `#include <stddef.h>
#include "tr.h"
static const long long table[] = {
    sizeof(struct T1), _Alignof(struct T1),
    sizeof(T2), _Alignof(T2),
    sizeof(struct T3), _Alignof(struct T3), offsetof(struct T3, b),
    sizeof(struct T4), _Alignof(struct T4), offsetof(struct T4, t),
    sizeof(union TU), _Alignof(union TU),
    sizeof(TU2), _Alignof(TU2),
    sizeof(TA2), _Alignof(TA2),
    sizeof(T5), _Alignof(T5), offsetof(T5, t2), offsetof(T5, t3),
    T1_SIZE, T4_SIZE, T3_ALIGN,
};
struct T1 t_make(int v) { struct T1 t = {v}; return t; }
long long tr_layout(int k) { return table[k]; }
int tr_aligned(const void *p, long long n) { return ((uintptr_t)p % (uintptr_t)n) == 0; }
long long tr_read(const struct T4 *s, const T5 *t, const union TU *u, const TA2 *a, const TU2 *v) {
    return s->c + s->t.a * 100LL + t->t2.a * 10000LL + t->t3.b * 1000000LL + u->i * 100000000LL +
        a->a * 10000000000LL + v->i * 1000000000000LL;
}
void tr_write(struct T4 *s, T5 *t, union TU *u, PTA a, TU2 *v) {
    s->c = 3; s->t.a = -5; t->c = 9; t->t2.a = 41; t->t3.a = 43; u->i = 47; a->a = 53; v->f = 1.5f;
}
`,
		"app/main.mk": `import c.tr
import std.mem
import std.raw

var GlobalT: tr.T3 = tr.T3(a: 1, b: 2)

export Main(sys: &System): OutOfMemory|WriteError!void {
    var out := sys.Stdout()
    var mk: [23]int = [0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0]
    mk[0] = SizeOf[tr.T1]()
    mk[1] = AlignOf[tr.T1]()
    mk[2] = SizeOf[tr.T2]()
    mk[3] = AlignOf[tr.T2]()
    mk[4] = SizeOf[tr.T3]()
    mk[5] = AlignOf[tr.T3]()
    mk[6] = mem.OffsetOf[tr.T3]("b")
    mk[7] = SizeOf[tr.T4]()
    mk[8] = AlignOf[tr.T4]()
    mk[9] = mem.OffsetOf[tr.T4]("t")
    mk[10] = SizeOf[tr.Tu]()
    mk[11] = AlignOf[tr.Tu]()
    mk[12] = SizeOf[tr.Tu2]()
    mk[13] = AlignOf[tr.Tu2]()
    mk[14] = SizeOf[tr.Ta2]()
    mk[15] = AlignOf[tr.Ta2]()
    mk[16] = SizeOf[tr.T5]()
    mk[17] = AlignOf[tr.T5]()
    mk[18] = mem.OffsetOf[tr.T5]("t2")
    mk[19] = mem.OffsetOf[tr.T5]("t3")
    mk[20] = int(tr.T1Size)
    mk[21] = int(tr.T4Size)
    mk[22] = int(tr.T3Align)
    var bad := 0
    var c := 0
    var s := mem.Zeroed[tr.T4]()
    var t5 := mem.Zeroed[tr.T5]()
    var u := mem.Zeroed[tr.Tu]()
    var a := mem.Zeroed[tr.Ta2]()
    var v := mem.Zeroed[tr.Tu2]()
    var pad: u8 = 1
    var ts: [3]tr.T1 = [mem.Zeroed[tr.T1](), mem.Zeroed[tr.T1](), mem.Zeroed[tr.T1]()]
    al := sys.heap.Alloc()
    hp := try Box[tr.T3].New(al, mem.Zeroed[tr.T3]())
    unsafe "tr's functions read and write the records they are given" {
        for i in 0..23 {
            if mk[i] != int(tr.tr_layout(Trunc[i32](i))) {
                bad = bad + 1
            }
        }
        c = c + int(tr.tr_aligned(raw.PtrCast[tr.T1, void](raw.Of(&s.t)), 16))
        c = c + int(tr.tr_aligned(raw.PtrCast[tr.T5, void](raw.Of(&t5)), 64))
        c = c + int(tr.tr_aligned(raw.PtrCast[tr.T3, void](raw.Of(&t5.t3)), 64))
        c = c + int(tr.tr_aligned(raw.PtrCast[tr.Tu, void](raw.Of(&u)), 32))
        c = c + int(tr.tr_aligned(raw.PtrCast[tr.T1, void](raw.Of(&ts[1])), 16))
        c = c + int(tr.tr_aligned(raw.PtrCast[tr.T1, void](raw.Of(&ts[2])), 16))
        c = c + int(tr.tr_aligned(raw.PtrCast[tr.T3, void](raw.Of(&GlobalT)), 64))
        c = c + int(tr.tr_aligned(raw.PtrCast[tr.T3, void](raw.Of(hp.Ref())), 64))
        hp.Free(al)
        s.c = 7
        s.t.a = 11
        t5.t2.a = 13
        t5.t3.b = 17
        u.SetI(19)
        a.a = 23
        v.SetI(29)
        r := tr.tr_read(raw.Of(&s), raw.Of(&t5), raw.Of(&u), raw.Of(&a), raw.Of(&v))
        try Print(mut out, "bad {bad} aligned {c} pad {pad}\nC read {r}\n", (bad, c, pad, r))
        tr.tr_write(raw.OfMut(mut s), raw.OfMut(mut t5), raw.OfMut(mut u), raw.OfMut(mut a), raw.OfMut(mut v))
        try Print(mut out, "Mk read {sc} {sa} {tc} {t2} {t3} {ui} {aa} {vf}\n", (sc: s.c, sa: s.t.a, tc: t5.c, t2: t5.t2.a, t3: t5.t3.a,
            ui: u.I(), aa: a.a, vf: v.F()))
    }
}
`,
	}
}

// TestCImport_OverAlignedTrailingLayout: Mk's layout of each record
// over-aligned by a trailing attribute, and of the records holding one, is
// C's; its objects sit at its alignment, and its fields carry values both
// ways.
func TestCImport_OverAlignedTrailingLayout(t *testing.T) {
	tools := needTools(t)
	dir := writeTree(t, overAlignTrailingPackage())
	cache := t.TempDir()
	want := "bad 0 aligned 8 pad 1\nC read 29231917131107\nMk read 3 -5 9 41 43 47 53 1.5\n"
	for _, c := range []struct {
		name    string
		prof    types.Profile
		backend BackendMode
	}{{"dev", types.Dev, BackendLLVM}, {"release", types.Release, BackendLLVM}, {"native", types.Dev, BackendNative}} {
		t.Run(c.name, func(t *testing.T) {
			s, err := NewSession(Config{Root: dir, Profile: c.prof, Backend: c.backend, Tools: tools, CacheDir: cache})
			if err != nil {
				t.Fatal(err)
			}
			r, paths, err := s.Build(filepath.Join(t.TempDir(), "tr"+exeSuffix(HostTarget())))
			if err != nil {
				t.Fatal(err)
			}
			if len(r.Report.Diags) > 0 || len(paths) != 1 {
				view, _ := os.ReadFile(filepath.Join(dir, "gen", HostTarget().Name, "c", "tr.mk"))
				t.Fatalf("build:\n%s\n%s", r.Report.Text(r.Sources), view)
			}
			out, errOut, code := runExe(t, HostTarget(), paths[0], "")
			if code != 0 || out != want {
				t.Errorf("exit %d, stdout %q, stderr %q; want %q", code, out, errOut, want)
			}
		})
	}
}

// TestCImport_OverAlignedTrailingCheckTargets: the binding of the same
// header checks clean for the GNU and AArch64 layouts, which this host
// builds but does not run, and gives C's sizes and offsets there too.
func TestCImport_OverAlignedTrailingCheckTargets(t *testing.T) {
	tools := needTools(t)
	t.Setenv("MK_EVIDENCE", "")
	for _, tg := range []types.Target{types.X86_64Linux, types.Aarch64Linux, types.Aarch64Macos} {
		t.Run(tg.Name, func(t *testing.T) {
			t.Setenv("MK_SYSROOT_"+tg.Name, t.TempDir())
			files := overAlignTrailingPackage()
			files["pkg.mk"] = manifest(map[string]string{"name": `"tr"`, "unsafe_modules": `["src"]`,
				"c_imports": `[pkg.CImport(name: "tr", headers: ["tr.h"], defines: [], macros: [], vendor: false)]`})
			delete(files, "app/main.mk")
			delete(files, "tr.c")
			files["tr.h"] = "typedef unsigned long uintptr_t;\n" + overAlignTrailingDriverHeader[len("#include <stdint.h>\n"):]
			files["src/a.mk"] = "import c.tr\nimport std.mem\n\nexport F(s: mut tr.T4, u: mut tr.Tu): int {\n    s.t.a = s.t.a + u.I()\n" +
				"    return SizeOf[tr.T5]() + mem.OffsetOf[tr.T4](\"t\")\n}\n"
			dir := writeTree(t, files)
			cfg := Config{Root: dir, Target: tg, Tools: tools}
			cfg.TestHooks.CImportWhole = true
			s, err := NewSession(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if r := s.Check(); len(r.Report.Diags) > 0 {
				view, _ := os.ReadFile(filepath.Join(dir, "gen", tg.Name, "c", "tr.mk"))
				t.Fatalf("check:\n%s\n%s", r.Report.Text(r.Sources), view)
			}
			view, err := os.ReadFile(filepath.Join(dir, "gen", tg.Name, "c", "tr.mk"))
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range []string{"// C: struct T1, 16 bytes, align 16\nexport align(16) struct T1 {",
				"// C: struct T4, 32 bytes, align 16\n", "// C: struct T5, 128 bytes, align 64\n",
				"// C: union TU, 32 bytes, align 32", "export align(16) struct Tu2 {", "export align(16) struct Ta2 {",
				"export const T1Size: u64 = 16", "export const T4Size: u64 = 32", "export const T3Align: u64 = 64"} {
				if !strings.Contains(string(view), w) {
					t.Errorf("the binding lacks %q\n%s", w, view)
				}
			}
		})
	}
}
