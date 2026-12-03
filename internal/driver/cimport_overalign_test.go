// Why: a C record aligned over 8 bytes must have, in Mk, the size,
// alignment and field offsets Clang gives it, and every Mk object of it (a
// local, a global, an array element, a nested field, a heap value) must sit
// at that alignment, or C code reading it through a pointer (with aligned
// vector loads, say) reads the wrong bytes or faults.
// What: TestCImport_OverAlignedLayout: SizeOf, AlignOf and mem.OffsetOf of
// each bound record equal C's sizeof, _Alignof and offsetof; C checks the
// address of each Mk object; fields written by Mk are read by C and the
// reverse, through a transparent struct, an opaque one and a union; at dev,
// release and on the native backend.
// How: overAlignPackage writes a package whose C source reports its layout
// table and reads and writes the records; the program prints a line of
// mismatches (empty when none) and the values.

package driver

import (
	"os"
	"path/filepath"
	"testing"

	"mk/internal/types"
)

const overAlignDriverHeader = `#include <stdint.h>
typedef struct V16 { _Alignas(16) float x; float y, z, w; } V16;
typedef struct __attribute__((aligned(32))) A32 { double d[2]; } A32;
typedef struct L64 { _Alignas(64) unsigned char line[64]; } L64;
typedef struct Gap { char c; _Alignas(32) int x; } Gap;
union U32 { int i; _Alignas(32) char c; };
typedef struct Holder { int tag; A32 a; V16 v[2]; } Holder;
#pragma pack(push, 1)
typedef struct PackV { char c; V16 v; } PackV;
#pragma pack(pop)
long long oa_layout(int k);
int oa_aligned(const void *p, long long n);
double oa_read(const Holder *h);
void oa_write(Holder *h, Gap *g, union U32 *u, L64 *l);
long long oa_read_gap(const Gap *g, const union U32 *u, const L64 *l);
`

func overAlignPackage() map[string]string {
	return map[string]string{
		"pkg.mk": manifest(map[string]string{"name": `"oa"`, "bins": `[pkg.Bin(name: "oa", root: "app", link_script: "", cpu: "", subsystem: "console")]`,
			"c_sources":      `[pkg.CSource(path: "oa.c", flags: [])]`,
			"c_imports":      `[pkg.CImport(name: "oa", headers: ["oa.h"], defines: [], macros: [], vendor: false)]`,
			"unsafe_modules": `["app"]`}),
		"oa.h": overAlignDriverHeader,
		"oa.c": `#include <stddef.h>
#include "oa.h"
static const long long table[] = {
    sizeof(V16), _Alignof(V16), offsetof(V16, y), offsetof(V16, w),
    sizeof(A32), _Alignof(A32), offsetof(A32, d),
    sizeof(L64), _Alignof(L64),
    sizeof(Gap), _Alignof(Gap),
    sizeof(union U32), _Alignof(union U32),
    sizeof(Holder), _Alignof(Holder), offsetof(Holder, a), offsetof(Holder, v),
    sizeof(PackV), _Alignof(PackV), offsetof(PackV, v),
};
long long oa_layout(int k) { return table[k]; }
int oa_aligned(const void *p, long long n) { return ((uintptr_t)p % (uintptr_t)n) == 0; }
double oa_read(const Holder *h) {
    return h->tag * 1000.0 + h->a.d[0] + h->a.d[1] * 10 + h->v[0].x * 100 + h->v[1].w * 10000;
}
void oa_write(Holder *h, Gap *g, union U32 *u, L64 *l) {
    h->tag = 7; h->a.d[0] = 0.5; h->a.d[1] = 1.5; h->v[0].y = 2.5f; h->v[1].z = -3.5f;
    g->c = 'g'; g->x = -123456; u->i = 99; l->line[63] = 200;
}
long long oa_read_gap(const Gap *g, const union U32 *u, const L64 *l) {
    return g->c * 100000000LL + g->x * 10LL + u->i * 1000000000000LL + l->line[1];
}
`,
		"app/main.mk": `import c.oa
import std.mem
import std.raw

var GlobalA: oa.A32 = oa.A32(d: [1.0, 2.0])

export Main(sys: &System): OutOfMemory|WriteError!void {
    var out := sys.Stdout()
    var mk: [20]int = [0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0]
    mk[0] = SizeOf[oa.V16]()
    mk[1] = AlignOf[oa.V16]()
    mk[2] = mem.OffsetOf[oa.V16]("y")
    mk[3] = mem.OffsetOf[oa.V16]("w")
    mk[4] = SizeOf[oa.A32]()
    mk[5] = AlignOf[oa.A32]()
    mk[6] = mem.OffsetOf[oa.A32]("d")
    mk[7] = SizeOf[oa.L64]()
    mk[8] = AlignOf[oa.L64]()
    mk[9] = SizeOf[oa.Gap]()
    mk[10] = AlignOf[oa.Gap]()
    mk[11] = SizeOf[oa.U32]()
    mk[12] = AlignOf[oa.U32]()
    mk[13] = SizeOf[oa.Holder]()
    mk[14] = AlignOf[oa.Holder]()
    mk[15] = mem.OffsetOf[oa.Holder]("a")
    mk[16] = mem.OffsetOf[oa.Holder]("v")
    mk[17] = SizeOf[oa.PackV]()
    mk[18] = AlignOf[oa.PackV]()
    mk[19] = mem.OffsetOf[oa.PackV]("v")
    var bad := 0
    var c := 0
    var h := mem.Zeroed[oa.Holder]()
    var g := mem.Zeroed[oa.Gap]()
    var u := mem.Zeroed[oa.U32]()
    var l := mem.Zeroed[oa.L64]()
    var pad: u8 = 1
    var vs: [3]oa.V16 = [mem.Zeroed[oa.V16](), mem.Zeroed[oa.V16](), mem.Zeroed[oa.V16]()]
    var lines: [2]oa.L64 = [mem.Zeroed[oa.L64](), mem.Zeroed[oa.L64]()]
    a := sys.heap.Alloc()
    hp := try Box[oa.L64].New(a, mem.Zeroed[oa.L64]())
    unsafe "oa's functions read and write the records they are given" {
        for i in 0..20 {
            if mk[i] != int(oa.oa_layout(Trunc[i32](i))) {
                bad = bad * 100 + i + 1
            }
        }
        c = c + int(oa.oa_aligned(raw.PtrCast[oa.Holder, void](raw.Of(&h)), 32))
        c = c + int(oa.oa_aligned(raw.PtrCast[oa.A32, void](raw.Of(&h.a)), 32))
        c = c + int(oa.oa_aligned(raw.PtrCast[oa.V16, void](raw.Of(&h.v[1])), 16))
        c = c + int(oa.oa_aligned(raw.PtrCast[oa.Gap, void](raw.Of(&g)), 32))
        c = c + int(oa.oa_aligned(raw.PtrCast[oa.U32, void](raw.Of(&u)), 32))
        c = c + int(oa.oa_aligned(raw.PtrCast[oa.L64, void](raw.Of(&l)), 64))
        c = c + int(oa.oa_aligned(raw.PtrCast[oa.V16, void](raw.Of(&vs[1])), 16))
        c = c + int(oa.oa_aligned(raw.PtrCast[oa.V16, void](raw.Of(&vs[2])), 16))
        c = c + int(oa.oa_aligned(raw.PtrCast[oa.L64, void](raw.Of(&lines[1])), 64))
        c = c + int(oa.oa_aligned(raw.PtrCast[oa.A32, void](raw.Of(&GlobalA)), 32))
        c = c + int(oa.oa_aligned(raw.PtrCast[oa.L64, void](raw.Of(hp.Ref())), 64))
        hp.Free(a)
        h.tag = 3
        h.a.d = [0.25, 4.0]
        h.v[0].x = 0.5
        h.v[1].w = 2.0
        r := oa.oa_read(raw.Of(&h))
        g.SetC(104)
        g.SetX(-42)
        u.SetI(5)
        l.line[1] = 77
        k := oa.oa_read_gap(raw.Of(&g), raw.Of(&u), raw.Of(&l))
        try Print(mut out, "bad {bad} aligned {c} pad {pad}\nC read {r} {k}\n", (bad, c, pad, r, k))
        oa.oa_write(raw.OfMut(mut h), raw.OfMut(mut g), raw.OfMut(mut u), raw.OfMut(mut l))
        try Print(mut out, "Mk read {a} {b} {d} {e} {f} {gc} {gx} {ui} {ll}\n", (a: h.tag, b: h.a.d[0], d: h.a.d[1], e: h.v[0].y, f: h.v[1].z,
            gc: g.C(), gx: g.X(), ui: u.I(), ll: l.line[63]))
    }
}
`,
	}
}

// TestCImport_OverAlignedLayout: Mk's layout of each over-aligned record is
// C's, its objects sit at its alignment, and its fields carry values both
// ways.
func TestCImport_OverAlignedLayout(t *testing.T) {
	tools := needTools(t)
	dir := writeTree(t, overAlignPackage())
	cache := t.TempDir()
	want := "bad 0 aligned 11 pad 1\nC read 23090.25 5010399999657\nMk read 7 0.5 1.5 2.5 -3.5 103 -123456 99 200\n"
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
			r, paths, err := s.Build(filepath.Join(t.TempDir(), "oa"+exeSuffix(HostTarget())))
			if err != nil {
				t.Fatal(err)
			}
			if len(r.Report.Diags) > 0 || len(paths) != 1 {
				view, _ := os.ReadFile(filepath.Join(dir, "gen", HostTarget().Name, "c", "oa.mk"))
				t.Fatalf("build:\n%s\n%s", r.Report.Text(r.Sources), view)
			}
			out, errOut, code := runExe(t, HostTarget(), paths[0], "")
			if code != 0 || out != want {
				t.Errorf("exit %d, stdout %q, stderr %q; want %q", code, out, errOut, want)
			}
		})
	}
}

// TestCImport_OverAlignedCheckTargets: the binding of the same header
// checks clean for the GNU and AArch64 layouts, which this host builds but
// does not run.
func TestCImport_OverAlignedCheckTargets(t *testing.T) {
	tools := needTools(t)
	t.Setenv("MK_EVIDENCE", "")
	for _, tg := range []types.Target{types.X86_64Linux, types.Aarch64Linux, types.Aarch64Macos} {
		t.Run(tg.Name, func(t *testing.T) {
			t.Setenv("MK_SYSROOT_"+tg.Name, t.TempDir())
			files := overAlignPackage()
			files["pkg.mk"] = manifest(map[string]string{"name": `"oa"`, "unsafe_modules": `["src"]`,
				"c_imports": `[pkg.CImport(name: "oa", headers: ["oa.h"], defines: [], macros: [], vendor: false)]`})
			delete(files, "app/main.mk")
			delete(files, "oa.c")
			files["oa.h"] = "typedef unsigned long uintptr_t;\n" + overAlignDriverHeader[len("#include <stdint.h>\n"):]
			files["src/a.mk"] = "import c.oa\nimport std.mem\n\nexport F(h: mut oa.Holder, g: mut oa.Gap, u: mut oa.U32): int {\n    h.tag = h.tag + 1\n" +
				"    g.SetX(g.X() + u.I())\n    return SizeOf[oa.Holder]() + AlignOf[oa.L64]() + mem.OffsetOf[oa.PackV](\"v\")\n}\n"
			dir := writeTree(t, files)
			cfg := Config{Root: dir, Target: tg, Tools: tools}
			cfg.TestHooks.CImportWhole = true
			s, err := NewSession(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if r := s.Check(); len(r.Report.Diags) > 0 {
				view, _ := os.ReadFile(filepath.Join(dir, "gen", tg.Name, "c", "oa.mk"))
				t.Fatalf("check:\n%s\n%s", r.Report.Text(r.Sources), view)
			}
		})
	}
}
