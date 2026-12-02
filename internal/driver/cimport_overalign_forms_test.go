// Why: a record over-aligned by an attribute after its closing brace
// reaches Mk code in more shapes than a direct field: through a typedef, as
// an unnamed member, as an array element, as a union member, under
// #pragma pack, and with packed beside it; a holder of a member whose
// typedef carries an aligned attribute moves that member too. In every
// shape Mk must place the bytes where C does.
// What: TestCImport_OverAlignedTrailingForms: SizeOf, AlignOf and
// mem.OffsetOf of each holder, and the macros taking sizeof and _Alignof
// of them, equal C's; Mk's objects sit at C's alignment; values written by
// either side through pointers are read by the other, including opaque
// records' accessors; a hand-declared packed struct holding the
// over-aligned record has the 17-byte layout Clang gives that record under
// #pragma pack(1) on the GNU targets; at dev, release and on the native
// backend. TestCImport_OverAlignedTrailingFormsLinux: the same on
// x86_64-linux, run under MK_LINUX=1.
// TestCImport_OverAlignedTrailingFormsCheckTargets: on x86_64-linux,
// aarch64-linux and aarch64-macos the binding checks, and each record's
// size and alignment in its comment, and each opaque member's byte, are
// those Clang computes for the macros.
// How: formsPackage writes the package; its C source, which uses no system
// header, reports the layout table, checks the values Mk wrote and writes
// others; the program prints the mismatch counts. The check-only test reads
// the view's comments and constants.

package driver

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"mk/internal/toolchain"
	"mk/internal/types"
)

const formsHeader = `struct T1 { int a; } __attribute__((aligned(16)));
typedef struct T1 T1T;
struct N1 { char c; struct { int x; } __attribute__((aligned(16))) in; };
struct AR { char c; struct T1 arr[2]; T1T one; };
union UM { char c; struct T1 t; };
struct HU { char c; union { short s; struct T1 t; } u; };
struct B { int a; };
typedef struct B B16 __attribute__((aligned(16)));
struct HB { char c; B16 b; };
typedef int I16 __attribute__((aligned(16)));
struct HI { char c; I16 i; };
#pragma pack(push, 2)
struct PK { char c; int i; } __attribute__((aligned(16)));
#pragma pack(pop)
#pragma pack(push, 1)
struct PK2 { char c; struct T1 t; };
#pragma pack(pop)
struct HPK { char c; struct PK p; };
struct PK4 { char c; int i; } __attribute__((packed, aligned(8)));
#define N1_SIZE sizeof(struct N1)
#define N1_ALIGN _Alignof(struct N1)
#define AR_SIZE sizeof(struct AR)
#define AR_ALIGN _Alignof(struct AR)
#define UM_SIZE sizeof(union UM)
#define UM_ALIGN _Alignof(union UM)
#define HU_SIZE sizeof(struct HU)
#define HU_ALIGN _Alignof(struct HU)
#define HB_SIZE sizeof(struct HB)
#define HB_ALIGN _Alignof(struct HB)
#define HI_SIZE sizeof(struct HI)
#define HI_ALIGN _Alignof(struct HI)
#define PK_SIZE sizeof(struct PK)
#define PK_ALIGN _Alignof(struct PK)
#define PK2_SIZE sizeof(struct PK2)
#define PK2_ALIGN _Alignof(struct PK2)
#define HPK_SIZE sizeof(struct HPK)
#define HPK_ALIGN _Alignof(struct HPK)
#define PK4_SIZE sizeof(struct PK4)
#define PK4_ALIGN _Alignof(struct PK4)
#define HB_B __builtin_offsetof(struct HB, b)
#define HI_I __builtin_offsetof(struct HI, i)
#define PK_I __builtin_offsetof(struct PK, i)
#define PK4_I __builtin_offsetof(struct PK4, i)
long long f_layout(int k);
int f_aligned(const void *p, long long n);
long long f_read(const struct N1 *n, const struct AR *a, const union UM *u, const struct HU *h, const struct HB *b,
    const struct HI *i, const struct PK *pk, const struct PK2 *p2, const struct HPK *hp, const struct PK4 *p4);
void f_write(struct N1 *n, struct AR *a, union UM *u, struct HU *h, struct HB *b,
    struct HI *i, struct PK *pk, struct PK2 *p2, struct HPK *hp, struct PK4 *p4);
`

// formsRecords are the records whose size and alignment macros the header
// defines, by C tag and Mk name.
var formsRecords = []struct{ tag, mk string }{
	{"struct N1", "N1"}, {"struct AR", "Ar"}, {"union UM", "Um"}, {"struct HU", "Hu"}, {"struct HB", "Hb"},
	{"struct HI", "Hi"}, {"struct PK", "Pk"}, {"struct PK2", "Pk2"}, {"struct HPK", "Hpk"}, {"struct PK4", "Pk4"},
}

func formsPackage() map[string]string {
	return map[string]string{
		"pkg.mk": manifest(map[string]string{"name": `"f"`, "bins": `[pkg.Bin(name: "f", root: "app", link_script: "", cpu: "", subsystem: "console")]`,
			"c_sources":      `[pkg.CSource(path: "f.c", flags: [])]`,
			"c_imports":      `[pkg.CImport(name: "f", headers: ["f.h"], defines: [], macros: [], vendor: false)]`,
			"unsafe_modules": `["app"]`}),
		"f.h": formsHeader,
		"f.c": `#include "f.h"
#define OFF __builtin_offsetof
static const long long table[] = {
    sizeof(struct N1), _Alignof(struct N1), OFF(struct N1, in),
    sizeof(struct AR), _Alignof(struct AR), OFF(struct AR, arr), OFF(struct AR, one),
    sizeof(union UM), _Alignof(union UM),
    sizeof(struct HU), _Alignof(struct HU), OFF(struct HU, u),
    sizeof(struct HB), _Alignof(struct HB),
    sizeof(struct HI), _Alignof(struct HI),
    sizeof(struct PK), _Alignof(struct PK),
    sizeof(struct PK2), _Alignof(struct PK2), OFF(struct PK2, t),
    sizeof(struct HPK), _Alignof(struct HPK), OFF(struct HPK, p),
    sizeof(struct PK4), _Alignof(struct PK4),
};
long long f_layout(int k) { return table[k]; }
int f_aligned(const void *p, long long n) { return ((unsigned long long)p % (unsigned long long)n) == 0; }
long long f_read(const struct N1 *n, const struct AR *a, const union UM *u, const struct HU *h, const struct HB *b,
    const struct HI *i, const struct PK *pk, const struct PK2 *p2, const struct HPK *hp, const struct PK4 *p4) {
    long long v[] = { n->c, n->in.x, a->c, a->arr[1].a, a->one.a, u->t.a, h->c, h->u.t.a, b->c, b->b.a,
        i->c, i->i, pk->c, pk->i, p2->c, p2->t.a, hp->c, hp->p.i, p4->c, p4->i };
    long long m = 0;
    for (int k = 0; k < 20; k++) {
        if (v[k] != k + 1) m |= 1LL << k;
    }
    return m;
}
void f_write(struct N1 *n, struct AR *a, union UM *u, struct HU *h, struct HB *b,
    struct HI *i, struct PK *pk, struct PK2 *p2, struct HPK *hp, struct PK4 *p4) {
    n->c = 101; n->in.x = 102; a->c = 103; a->arr[1].a = 104; a->one.a = 105; u->t.a = 106; h->c = 107; h->u.t.a = 108;
    b->c = 109; b->b.a = 110; i->c = 111; i->i = 112; pk->c = 113; pk->i = 114; p2->c = 115; p2->t.a = 116;
    hp->c = 117; hp->p.i = 118; p4->c = 119; p4->i = 120;
}
`,
		"app/main.mk": `import c.f
import std.mem
import std.raw

// Pk2Gnu is PK2 as Clang lays it out under #pragma pack(1) on the GNU
// targets, the shape the binding gives it there.
packed struct Pk2Gnu {
    c: u8
    t: f.T1
}

export Main(sys: &System): WriteError!void {
    var out := sys.Stdout()
    var mk: [26]int = [0; 26]
    mk[0] = SizeOf[f.N1]()
    mk[1] = AlignOf[f.N1]()
    mk[2] = mem.OffsetOf[f.N1]("in_")
    mk[3] = SizeOf[f.Ar]()
    mk[4] = AlignOf[f.Ar]()
    mk[5] = mem.OffsetOf[f.Ar]("arr")
    mk[6] = mem.OffsetOf[f.Ar]("one")
    mk[7] = SizeOf[f.Um]()
    mk[8] = AlignOf[f.Um]()
    mk[9] = SizeOf[f.Hu]()
    mk[10] = AlignOf[f.Hu]()
    mk[11] = mem.OffsetOf[f.Hu]("u")
    mk[12] = SizeOf[f.Hb]()
    mk[13] = AlignOf[f.Hb]()
    mk[14] = SizeOf[f.Hi]()
    mk[15] = AlignOf[f.Hi]()
    mk[16] = SizeOf[f.Pk]()
    mk[17] = AlignOf[f.Pk]()
    mk[18] = SizeOf[f.Pk2]()
    mk[19] = AlignOf[f.Pk2]()
    mk[20] = mem.OffsetOf[f.Pk2]("t")
    mk[21] = SizeOf[f.Hpk]()
    mk[22] = AlignOf[f.Hpk]()
    mk[23] = mem.OffsetOf[f.Hpk]("p")
    mk[24] = SizeOf[f.Pk4]()
    mk[25] = AlignOf[f.Pk4]()
    var mc: [26]int = [0; 26]
    mc[0] = int(f.N1Size)
    mc[1] = int(f.N1Align)
    mc[2] = -1
    mc[3] = int(f.ArSize)
    mc[4] = int(f.ArAlign)
    mc[5] = -1
    mc[6] = -1
    mc[7] = int(f.UmSize)
    mc[8] = int(f.UmAlign)
    mc[9] = int(f.HuSize)
    mc[10] = int(f.HuAlign)
    mc[11] = -1
    mc[12] = int(f.HbSize)
    mc[13] = int(f.HbAlign)
    mc[14] = int(f.HiSize)
    mc[15] = int(f.HiAlign)
    mc[16] = int(f.PkSize)
    mc[17] = int(f.PkAlign)
    mc[18] = int(f.Pk2Size)
    mc[19] = int(f.Pk2Align)
    mc[20] = -1
    mc[21] = int(f.HpkSize)
    mc[22] = int(f.HpkAlign)
    mc[23] = -1
    mc[24] = int(f.Pk4Size)
    mc[25] = int(f.Pk4Align)
    var n := mem.Zeroed[f.N1]()
    var a := mem.Zeroed[f.Ar]()
    var u := mem.Zeroed[f.Um]()
    var h := mem.Zeroed[f.Hu]()
    var b := mem.Zeroed[f.Hb]()
    var i := mem.Zeroed[f.Hi]()
    var pk := mem.Zeroed[f.Pk]()
    var p2 := mem.Zeroed[f.Pk2]()
    var hp := mem.Zeroed[f.Hpk]()
    var p4 := mem.Zeroed[f.Pk4]()
    var g := mem.Zeroed[Pk2Gnu]()
    var bad := 0
    var c := 0
    unsafe "f's functions read and write the records they are given" {
        for k in 0..26 {
            want := int(f.f_layout(Trunc[i32](k)))
            if mk[k] != want || mc[k] >= 0 && mc[k] != want {
                bad = bad + 1
            }
        }
        if int(f.HbB) != 16 || int(f.HiI) != 16 || int(f.PkI) != 2 || int(f.Pk4I) != 1 {
            bad = bad + 1
        }
        c = c + int(f.f_aligned(raw.PtrCast[f.N1In, void](raw.Of(&n.in_)), 16))
        c = c + int(f.f_aligned(raw.PtrCast[f.T1, void](raw.Of(&a.arr[1])), 16))
        c = c + int(f.f_aligned(raw.PtrCast[f.T1, void](raw.Of(&a.one)), 16))
        c = c + int(f.f_aligned(raw.PtrCast[f.Um, void](raw.Of(&u)), 16))
        c = c + int(f.f_aligned(raw.PtrCast[f.HuU, void](raw.Of(&h.u)), 16))
        c = c + int(f.f_aligned(raw.PtrCast[f.Hb, void](raw.Of(&b)), 16))
        c = c + int(f.f_aligned(raw.PtrCast[f.Hi, void](raw.Of(&i)), 16))
        c = c + int(f.f_aligned(raw.PtrCast[f.Pk, void](raw.Of(&pk)), 16))
        c = c + int(f.f_aligned(raw.PtrCast[f.T1, void](raw.Of(&p2.t)), Trunc[i64](AlignOf[f.Pk2]())))
        c = c + int(f.f_aligned(raw.PtrCast[f.Pk, void](raw.Of(&hp.p)), 16))
        c = c + int(f.f_aligned(raw.PtrCast[f.Pk4, void](raw.Of(&p4)), 8))
        n.c = 1
        n.in_.x = 2
        a.c = 3
        a.arr[1].a = 4
        a.one.a = 5
        u.SetT(f.T1(a: 6))
        h.c = 7
        h.u.SetT(f.T1(a: 8))
        b.SetC(9)
        b.SetB(f.B(a: 10))
        i.SetC(11)
        i.SetI(12)
        pk.SetC(13)
        pk.SetI(14)
        p2.c = 15
        p2.t.a = 16
        hp.c = 17
        hp.p.SetI(18)
        p4.SetC(19)
        p4.SetI(20)
        m := f.f_read(raw.Of(&n), raw.Of(&a), raw.Of(&u), raw.Of(&h), raw.Of(&b), raw.Of(&i), raw.Of(&pk), raw.Of(&p2), raw.Of(&hp), raw.Of(&p4))
        f.f_write(raw.OfMut(mut n), raw.OfMut(mut a), raw.OfMut(mut u), raw.OfMut(mut h), raw.OfMut(mut b), raw.OfMut(mut i), raw.OfMut(mut pk),
            raw.OfMut(mut p2), raw.OfMut(mut hp), raw.OfMut(mut p4))
        var got: [20]int = [int(n.c), int(n.in_.x), int(a.c), int(a.arr[1].a), int(a.one.a), int(u.T().a), int(h.c), int(h.u.T().a),
            int(b.C()), int(b.B().a), int(i.C()), int(i.I()), int(pk.C()), int(pk.I()), int(p2.c), int(p2.t.a), int(hp.c), int(hp.p.I()),
            int(p4.C()), int(p4.I())]
        var mb := 0
        for k in 0..20 {
            if got[k] != 101 + k {
                mb = mb + 1
            }
        }
        g.t.a = 21
        gt := raw.ReadUnaligned(raw.PtrCast[u8, i32](raw.Offset(raw.PtrCast[Pk2Gnu, u8](raw.Of(&g)), 1)))
        try Print(mut out, "bad {bad} aligned {c} C mask {m} Mk bad {mb} gnu {gs} {ga} {gof} {gt}\n",
            (bad, c, m, mb, gs: SizeOf[Pk2Gnu](), ga: AlignOf[Pk2Gnu](), gof: mem.OffsetOf[Pk2Gnu]("t"), gt))
    }
}
`,
	}
}

// TestCImport_OverAlignedTrailingForms: every shape a trailing-aligned
// record reaches Mk in has C's layout, at dev, release and native.
func TestCImport_OverAlignedTrailingForms(t *testing.T) {
	testOverAlignedTrailingForms(t, types.X86_64Windows, []BackendMode{BackendLLVM, BackendNative})
}

// TestCImport_OverAlignedTrailingFormsLinux: the same on the GNU layout,
// where PK2 is the 17-byte packed struct.
func TestCImport_OverAlignedTrailingFormsLinux(t *testing.T) {
	testOverAlignedTrailingForms(t, types.X86_64Linux, []BackendMode{BackendLLVM})
}

func testOverAlignedTrailingForms(t *testing.T, target types.Target, backends []BackendMode) {
	tools := needTools(t)
	if prefix, ok := toolchain.Runner(target.LLVMTriple); ok && len(prefix) > 0 && !linuxRun() {
		t.Skip(linuxOff)
	}
	dir := writeTree(t, formsPackage())
	cache := t.TempDir()
	want := "bad 0 aligned 11 C mask 0 Mk bad 0 gnu 17 1 1 21\n"
	type leg struct {
		name    string
		prof    types.Profile
		backend BackendMode
	}
	var legs []leg
	for _, b := range backends {
		if b == BackendNative {
			legs = append(legs, leg{"native", types.Dev, b})
			continue
		}
		legs = append(legs, leg{"dev", types.Dev, b}, leg{"release", types.Release, b})
	}
	for _, c := range legs {
		t.Run(c.name, func(t *testing.T) {
			s, err := NewSession(Config{Root: dir, Target: target, Profile: c.prof, Backend: c.backend, Tools: tools, CacheDir: cache})
			if err != nil {
				t.Fatal(err)
			}
			r, paths, err := s.Build(filepath.Join(t.TempDir(), "f"+exeSuffix(target)))
			if err != nil {
				t.Fatal(err)
			}
			if len(r.Report.Diags) > 0 || len(paths) != 1 {
				view, _ := os.ReadFile(filepath.Join(dir, "gen", target.Name, "c", "f.mk"))
				t.Fatalf("build:\n%s\n%s", r.Report.Text(r.Sources), view)
			}
			out, errOut, code := runExe(t, target, paths[0], "")
			if code != 0 || out != want {
				t.Errorf("exit %d, stdout %q, stderr %q; want %q", code, out, errOut, want)
			}
		})
	}
}

// TestCImport_OverAlignedTrailingFormsCheckTargets: for the targets this
// host builds but does not run, the binding checks and its stated layouts
// are Clang's.
func TestCImport_OverAlignedTrailingFormsCheckTargets(t *testing.T) {
	tools := needTools(t)
	t.Setenv("MK_EVIDENCE", "")
	for _, tg := range []types.Target{types.X86_64Linux, types.Aarch64Linux, types.Aarch64Macos} {
		t.Run(tg.Name, func(t *testing.T) {
			t.Setenv("MK_SYSROOT_"+tg.Name, t.TempDir())
			files := formsPackage()
			files["pkg.mk"] = manifest(map[string]string{"name": `"f"`, "unsafe_modules": `["src"]`,
				"c_imports": `[pkg.CImport(name: "f", headers: ["f.h"], defines: [], macros: [], vendor: false)]`})
			delete(files, "app/main.mk")
			delete(files, "f.c")
			files["src/a.mk"] = "import c.f\nimport std.mem\n\nexport F(a: mut f.Ar, p2: mut f.Pk2, h: mut f.Hu, b: mut f.Hb, pk: mut f.Pk): int {\n" +
				"    a.one.a = a.arr[1].a + p2.t.a\n    h.u.SetS(h.u.S() + 1)\n    pk.SetI(b.B().a)\n" +
				"    return SizeOf[f.N1]() + mem.OffsetOf[f.Pk2](\"t\") + mem.OffsetOf[f.Hpk](\"p\")\n}\n"
			dir := writeTree(t, files)
			cfg := Config{Root: dir, Target: tg, Tools: tools}
			cfg.TestHooks.CImportWhole = true
			s, err := NewSession(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if r := s.Check(); len(r.Report.Diags) > 0 {
				view, _ := os.ReadFile(filepath.Join(dir, "gen", tg.Name, "c", "f.mk"))
				t.Fatalf("check:\n%s\n%s", r.Report.Text(r.Sources), view)
			}
			raw, err := os.ReadFile(filepath.Join(dir, "gen", tg.Name, "c", "f.mk"))
			if err != nil {
				t.Fatal(err)
			}
			view := string(raw)
			konst := func(name string) int64 {
				m := regexp.MustCompile(`(?m)^export const ` + name + `: u64 = (\d+)$`).FindStringSubmatch(view)
				if m == nil {
					t.Errorf("the binding has no constant %s", name)
					return -1
				}
				v, _ := strconv.ParseInt(m[1], 10, 64)
				return v
			}
			for _, rec := range formsRecords {
				m := regexp.MustCompile(`(?m)^// C: ` + regexp.QuoteMeta(rec.tag) + `, (\d+) bytes, align (\d+)`).FindStringSubmatch(view)
				if m == nil {
					t.Errorf("the binding has no record %s", rec.tag)
					continue
				}
				size, _ := strconv.ParseInt(m[1], 10, 64)
				align, _ := strconv.ParseInt(m[2], 10, 64)
				if ws, wa := konst(rec.mk+"Size"), konst(rec.mk+"Align"); size != ws || align != wa {
					t.Errorf("%s: the binding says %d bytes, align %d; Clang's sizeof and _Alignof say %d, %d", rec.tag, size, align, ws, wa)
				}
			}
			for _, mb := range []struct{ rec, member, macro string }{{"Hb", "b", "HbB"}, {"Hi", "i", "HiI"}, {"Pk", "i", "PkI"}, {"Pk4", "i", "Pk4I"}} {
				off := konst(mb.macro)
				if !strings.Contains(view, "// C: member "+mb.member+", at byte "+strconv.FormatInt(off, 10)+"\nexport "+mb.rec+".") {
					t.Errorf("%s.%s is not at byte %d, Clang's offsetof", mb.rec, mb.member, off)
				}
			}
		})
	}
}
