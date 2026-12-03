// Why: an aligned attribute on a C typedef changes the alignment of every
// object of that typedef (`typedef struct S4 V4T __attribute__((aligned(16)))`,
// `typedef __attribute__((aligned(16))) struct S5 {...} V5T`), and C code
// built with optimisation copies such an object with instructions that
// fault on a lesser alignment. A binding that names the typedef as a plain
// alias of its type gives Mk's objects the type's natural alignment.
// The attribute also lowers a typedef's alignment (`typedef int UI
// __attribute__((aligned(1)))`), so C reads one through a pointer of any
// alignment; a member of a record on the MSVC target keeps its type's.
// What: TestCImport_AlignedTypedefPlacement: Mk objects of V4T, two in an
// array of pairs, sit at C's alignment, and C's -O2 copy of them runs.
// TestCImport_AlignedTypedefForms: the sizes, alignments and offsets of the
// typedefs in each form (on a named and an unnamed record, a typedef of a
// typedef, one whose name is its record's tag, a scalar, an under-aligned
// one) and of records holding them, by value and in arrays, are C's; values
// written by either side through pointers are read by the other; at dev,
// release and on the native backend. TestCImport_AlignedTypedefFormsLinux:
// the same on x86_64-linux, run under MK_LINUX=1.
// TestCImport_AlignedTypedefCheckTargets: on x86_64-windows, x86_64-linux,
// aarch64-linux and aarch64-macos the binding checks, each typedef's and
// record's stated layout is Clang's, a typedef Mk cannot align is skipped
// with its reason, and no function crosses such a typedef by value.
// How: alignedPackage writes the package; its C source, which uses no system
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

const alignedHeader = `struct S4 { int a, b, c, d; };
typedef struct S4 V4T __attribute__((aligned(16)));
typedef __attribute__((aligned(16))) struct S5 { int a, b, c, d; } V5T;
typedef V4T V4T2;
typedef __attribute__((aligned(16))) struct { int a, b, c, d; } V6T;
typedef struct S7 { int a, b, c, d; } S7 __attribute__((aligned(16)));
typedef V4T2 V64T __attribute__((aligned(64)));
typedef int I16 __attribute__((aligned(16)));
typedef int UI __attribute__((aligned(1)));
typedef struct S8 { long long a; int b; } D1T __attribute__((aligned(1)));
struct HV { char c; V4T v; V5T w[2]; };
struct HI { char c; I16 i; V64T x; };
struct HU { char c; UI u; D1T d; };
struct HC { int k; V4T v; };
static const V4T v_const = { 1, 2, 3, 4 };
static const struct HC hc_const = { 7, { 1, 2, 3, 4 } };
#define SZ_V4T sizeof(V4T)
#define AL_V4T _Alignof(V4T)
#define SZ_V5T sizeof(V5T)
#define AL_V5T _Alignof(V5T)
#define SZ_V4T2 sizeof(V4T2)
#define AL_V4T2 _Alignof(V4T2)
#define SZ_V6T sizeof(V6T)
#define AL_V6T _Alignof(V6T)
#define SZ_S7 sizeof(S7)
#define AL_S7 _Alignof(S7)
#define SZ_UI sizeof(UI)
#define AL_UI _Alignof(UI)
#define SZ_D1T sizeof(D1T)
#define AL_D1T _Alignof(D1T)
#define SZ_HV sizeof(struct HV)
#define AL_HV _Alignof(struct HV)
#define SZ_HI sizeof(struct HI)
#define AL_HI _Alignof(struct HI)
#define SZ_HU sizeof(struct HU)
#define AL_HU _Alignof(struct HU)
#define SZ_HC sizeof(struct HC)
#define AL_HC _Alignof(struct HC)
#define OF_HI_I __builtin_offsetof(struct HI, i)
#define OF_HI_X __builtin_offsetof(struct HI, x)
#define OF_HU_U __builtin_offsetof(struct HU, u)
#define OF_HU_D __builtin_offsetof(struct HU, d)
long long t_layout(int k);
int t_aligned(const void *p, long long n);
void v_copy(V4T *dst, const V4T *src);
long long t_read(const V4T2 *v, const V5T *w, const V6T *x, const S7 *s, const struct HV *hv, const struct HI *hi,
    const UI *u, const D1T *d, const struct HC *hc);
void t_write(V4T2 *v, V5T *w, V6T *x, S7 *s, struct HV *hv, struct HI *hi, UI *u, D1T *d, struct HC *hc);
int v_byval(V4T v);
V5T v_ret(void);
int i_byval(I16 i);
int u_byval(UI u);
`

const alignedSource = `#include "a.h"
#define OFF __builtin_offsetof
static const long long table[] = {
    sizeof(V4T), _Alignof(V4T), sizeof(V5T), _Alignof(V5T), sizeof(V4T2), _Alignof(V4T2),
    sizeof(V6T), _Alignof(V6T), sizeof(S7), _Alignof(S7), sizeof(UI), _Alignof(UI), sizeof(D1T), _Alignof(D1T),
    sizeof(struct HV), _Alignof(struct HV), OFF(struct HV, v), OFF(struct HV, w),
    sizeof(struct HI), _Alignof(struct HI), sizeof(struct HU), _Alignof(struct HU),
    sizeof(struct HC), _Alignof(struct HC), OFF(struct HC, v),
};
long long t_layout(int k) { return table[k]; }
int t_aligned(const void *p, long long n) { return ((unsigned long long)p % (unsigned long long)n) == 0; }
void v_copy(V4T *dst, const V4T *src) { *dst = *src; }
long long t_read(const V4T2 *v, const V5T *w, const V6T *x, const S7 *s, const struct HV *hv, const struct HI *hi,
    const UI *u, const D1T *d, const struct HC *hc) {
    long long g[] = { v->a, w->b, x->c, s->d, hv->c, hv->v.a, hv->w[1].d, hi->c, hi->i, hi->x.a, *u, d->a, hc->k, hc->v.b };
    long long m = 0;
    for (int k = 0; k < 14; k++) {
        if (g[k] != k + 1) m |= 1LL << k;
    }
    return m;
}
void t_write(V4T2 *v, V5T *w, V6T *x, S7 *s, struct HV *hv, struct HI *hi, UI *u, D1T *d, struct HC *hc) {
    v->a = 101; w->b = 102; x->c = 103; s->d = 104; hv->c = 105; hv->v.a = 106; hv->w[1].d = 107;
    hi->c = 108; hi->i = 109; hi->x.a = 110; *u = 111; d->a = 112; hc->k = 113; hc->v.b = 114;
}
int v_byval(V4T v) { return v.a; }
V5T v_ret(void) { V5T v = { 1, 2, 3, 4 }; return v; }
int i_byval(I16 i) { return i; }
int u_byval(UI u) { return u; }
`

func alignedPackage(main string) map[string]string {
	return map[string]string{
		"pkg.mk": manifest(map[string]string{"name": `"a"`, "bins": `[pkg.Bin(name: "a", root: "app", link_script: "", cpu: "", subsystem: "console")]`,
			"c_sources":      `[pkg.CSource(path: "a.c", flags: ["-O2"])]`,
			"c_imports":      `[pkg.CImport(name: "a", headers: ["a.h"], defines: [], macros: [], vendor: false)]`,
			"unsafe_modules": `["app"]`}),
		"a.h":         alignedHeader,
		"a.c":         alignedSource,
		"app/main.mk": main,
	}
}

// alignedPlacement checks only what the binding of V4T has always named, so
// it builds whatever that binding is: two V4T objects 24 bytes apart in
// Mk's memory, at least one of which is not 16-aligned unless V4T is
// 16-aligned in Mk, and C's -O2 copy into each.
const alignedPlacement = `import c.a
import std.mem
import std.raw

struct Pair {
    x: u64
    v: a.V4t
}

export Main(sys: &System): WriteError!void {
    var out := sys.Stdout()
    var ps := mem.Zeroed[[2]Pair]()
    src := mem.Zeroed[a.V4t]()
    var c := 0
    unsafe "v_copy writes the V4T it is given" {
        for k in 0..2 {
            c = c + int(a.t_aligned(raw.PtrCast[a.V4t, void](raw.Of(&ps[k].v)), 16))
            a.v_copy(raw.OfMut(mut ps[k].v), raw.Of(&src))
        }
    }
    try Print(mut out, "align {al} aligned {c}\n", (al: AlignOf[a.V4t](), c))
}
`

// alignedForms is the forms program.
const alignedForms = `import c.a
import std.mem
import std.raw

export Main(sys: &System): WriteError!void {
    var out := sys.Stdout()
    var mk: [25]int = [0; 25]
    mk[0] = SizeOf[a.V4t]()
    mk[1] = AlignOf[a.V4t]()
    mk[2] = SizeOf[a.V5t]()
    mk[3] = AlignOf[a.V5t]()
    mk[4] = SizeOf[a.V4t2]()
    mk[5] = AlignOf[a.V4t2]()
    mk[6] = SizeOf[a.V6t]()
    mk[7] = AlignOf[a.V6t]()
    mk[8] = SizeOf[a.S7Type]()
    mk[9] = AlignOf[a.S7Type]()
    mk[10] = SizeOf[a.Ui]()
    mk[11] = AlignOf[a.Ui]()
    mk[12] = SizeOf[a.D1t]()
    mk[13] = AlignOf[a.D1t]()
    mk[14] = SizeOf[a.Hv]()
    mk[15] = AlignOf[a.Hv]()
    mk[16] = mem.OffsetOf[a.Hv]("v")
    mk[17] = mem.OffsetOf[a.Hv]("w")
    mk[18] = SizeOf[a.Hi]()
    mk[19] = AlignOf[a.Hi]()
    mk[20] = SizeOf[a.Hu]()
    mk[21] = AlignOf[a.Hu]()
    mk[22] = SizeOf[a.Hc]()
    mk[23] = AlignOf[a.Hc]()
    mk[24] = mem.OffsetOf[a.Hc]("v")
    var v := mem.Zeroed[a.V4t2]()
    var w := mem.Zeroed[a.V5t]()
    var x := mem.Zeroed[a.V6t]()
    var s := mem.Zeroed[a.S7Type]()
    var hv := mem.Zeroed[a.Hv]()
    var hi := mem.Zeroed[a.Hi]()
    var u := mem.Zeroed[a.Ui]()
    var d := mem.Zeroed[a.D1t]()
    var hc := mem.Zeroed[a.Hc]()
    var hx := mem.Zeroed[a.V4t2]()
    var bad := 0
    var c := 0
    unsafe "a's functions read and write the objects they are given" {
        for k in 0..25 {
            if mk[k] != int(a.t_layout(Trunc[i32](k))) {
                bad = bad + 1
            }
        }
        c = c + int(a.t_aligned(raw.PtrCast[a.V4t2, void](raw.Of(&v)), 16))
        c = c + int(a.t_aligned(raw.PtrCast[a.V5t, void](raw.Of(&w)), 16))
        c = c + int(a.t_aligned(raw.PtrCast[a.V6t, void](raw.Of(&x)), 16))
        c = c + int(a.t_aligned(raw.PtrCast[a.S7Type, void](raw.Of(&s)), 16))
        c = c + int(a.t_aligned(raw.PtrCast[a.V4t, void](raw.Of(&hv.v)), 16))
        c = c + int(a.t_aligned(raw.PtrCast[a.V5t, void](raw.Of(&hv.w[1])), 16))
        c = c + int(a.t_aligned(raw.PtrCast[a.Hi, void](raw.Of(&hi)), 64))
        c = c + int(a.t_aligned(raw.PtrCast[a.V4t, void](raw.Of(&hc.v)), 16))
        v.value.a = 1
        w.value.b = 2
        x.value.c = 3
        s.value.d = 4
        hv.c = 5
        hv.v.value.a = 6
        hv.w[1].value.d = 7
        hi.SetC(8)
        hi.SetI(9)
        hx.value.a = 10
        hi.SetX(hx)
        u.value = 11
        d.value.a = 12
        hc.k = 13
        hc.v.value.b = 14
        m := a.t_read(raw.Of(&v), raw.Of(&w), raw.Of(&x), raw.Of(&s), raw.Of(&hv), raw.Of(&hi), raw.Of(&u), raw.Of(&d), raw.Of(&hc))
        a.t_write(raw.OfMut(mut v), raw.OfMut(mut w), raw.OfMut(mut x), raw.OfMut(mut s), raw.OfMut(mut hv), raw.OfMut(mut hi),
            raw.OfMut(mut u), raw.OfMut(mut d), raw.OfMut(mut hc))
        var got: [14]int = [int(v.value.a), int(w.value.b), int(x.value.c), int(s.value.d), int(hv.c), int(hv.v.value.a),
            int(hv.w[1].value.d), int(hi.C()), int(hi.I()), int(hi.X().value.a), int(u.value), int(d.value.a), int(hc.k),
            int(hc.v.value.b)]
        var mb := 0
        for k in 0..14 {
            if got[k] != 101 + k {
                mb = mb + 1
            }
        }
        try Print(mut out, "bad {bad} aligned {c} C mask {m} Mk bad {mb}\n", (bad, c, m, mb))
    }
}
`

// alignedLeg is one build of a run test.
type alignedLeg struct {
	name    string
	prof    types.Profile
	backend BackendMode
}

// alignedLegs are the builds a run test makes: dev and release per LLVM
// backend, and dev on the native one.
func alignedLegs(backends []BackendMode) []alignedLeg {
	var legs []alignedLeg
	for _, b := range backends {
		if b == BackendNative {
			legs = append(legs, alignedLeg{"native", types.Dev, b})
			continue
		}
		legs = append(legs, alignedLeg{"dev", types.Dev, b}, alignedLeg{"release", types.Release, b})
	}
	return legs
}

// runAligned builds files for target on every leg and wants its output.
func runAligned(t *testing.T, target types.Target, backends []BackendMode, files map[string]string, want string) {
	tools := needTools(t)
	if prefix, ok := toolchain.Runner(target.LLVMTriple); ok && len(prefix) > 0 && !linuxRun() {
		t.Skip(linuxOff)
	}
	dir := writeTree(t, files)
	cache := t.TempDir()
	for _, c := range alignedLegs(backends) {
		t.Run(c.name, func(t *testing.T) {
			s, err := NewSession(Config{Root: dir, Target: target, Profile: c.prof, Backend: c.backend, Tools: tools, CacheDir: cache})
			if err != nil {
				t.Fatal(err)
			}
			r, paths, err := s.Build(filepath.Join(t.TempDir(), "a"+exeSuffix(target)))
			if err != nil {
				t.Fatal(err)
			}
			if len(r.Report.Diags) > 0 || len(paths) != 1 {
				view, _ := os.ReadFile(filepath.Join(dir, "gen", target.Name, "c", "a.mk"))
				t.Fatalf("build:\n%s\n%s", r.Report.Text(r.Sources), view)
			}
			out, errOut, code := runExe(t, target, paths[0], "")
			if code != 0 || out != want {
				t.Errorf("exit %d, stdout %q, stderr %q; want %q", code, out, errOut, want)
			}
		})
	}
}

// TestCImport_AlignedTypedefPlacement: Mk places V4T objects at C's
// alignment, so C's -O2 copy of them runs.
func TestCImport_AlignedTypedefPlacement(t *testing.T) {
	runAligned(t, types.X86_64Windows, []BackendMode{BackendLLVM, BackendNative}, alignedPackage(alignedPlacement), "align 16 aligned 2\n")
}

// TestCImport_AlignedTypedefForms: every form has C's layout, and values
// cross both ways, on the MSVC layout.
func TestCImport_AlignedTypedefForms(t *testing.T) {
	runAligned(t, types.X86_64Windows, []BackendMode{BackendLLVM, BackendNative}, alignedPackage(alignedForms),
		"bad 0 aligned 8 C mask 0 Mk bad 0\n")
}

// TestCImport_AlignedTypedefFormsLinux: the same on the GNU layout, where
// HU's members are 1-aligned too.
func TestCImport_AlignedTypedefFormsLinux(t *testing.T) {
	runAligned(t, types.X86_64Linux, []BackendMode{BackendLLVM}, alignedPackage(alignedForms),
		"bad 0 aligned 8 C mask 0 Mk bad 0\n")
	runAligned(t, types.X86_64Linux, []BackendMode{BackendLLVM}, alignedPackage(alignedPlacement), "align 16 aligned 2\n")
}

// alignedTypedefs are the typedefs whose size and alignment macros the
// header defines, by C name and macro suffix.
var alignedTypedefs = []struct{ c, macro string }{
	{"V4T", "V4t"}, {"V5T", "V5t"}, {"V6T", "V6t"}, {"S7", "S7"}, {"UI", "Ui"}, {"D1T", "D1t"},
}

// TestCImport_AlignedTypedefCheckTargets: on every target, the binding
// checks and states Clang's layouts, and the typedefs no Mk type has, and
// the calls passing aligned typedefs by value, are skipped with reasons.
func TestCImport_AlignedTypedefCheckTargets(t *testing.T) {
	tools := needTools(t)
	t.Setenv("MK_EVIDENCE", "")
	for _, tg := range []types.Target{types.X86_64Windows, types.X86_64Linux, types.Aarch64Linux, types.Aarch64Macos} {
		t.Run(tg.Name, func(t *testing.T) {
			t.Setenv("MK_SYSROOT_"+tg.Name, t.TempDir())
			files := alignedPackage("")
			files["pkg.mk"] = manifest(map[string]string{"name": `"a"`, "unsafe_modules": `["src"]`,
				"c_imports": `[pkg.CImport(name: "a", headers: ["a.h"], defines: [], macros: [], vendor: false)]`})
			delete(files, "app/main.mk")
			delete(files, "a.c")
			files["src/a.mk"] = "import c.a\nimport std.mem\n\nexport F(v: mut a.V4t2, x: mut a.V6t, s: mut a.S7Type, hv: mut a.Hv, hi: mut a.Hi, hc: mut a.Hc): int {\n" +
				"    v.value.a = x.value.b + s.value.c + hv.w[1].value.d + hc.v.value.a\n    hi.SetI(hi.X().value.a)\n" +
				"    return SizeOf[a.Hu]() + mem.OffsetOf[a.Hv](\"w\") + SizeOf[a.Ui]() + SizeOf[a.D1t]()\n}\n"
			dir := writeTree(t, files)
			cfg := Config{Root: dir, Target: tg, Tools: tools}
			cfg.TestHooks.CImportWhole = true
			s, err := NewSession(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if r := s.Check(); len(r.Report.Diags) > 0 {
				view, _ := os.ReadFile(filepath.Join(dir, "gen", tg.Name, "c", "a.mk"))
				t.Fatalf("check:\n%s\n%s", r.Report.Text(r.Sources), view)
			}
			raw, err := os.ReadFile(filepath.Join(dir, "gen", tg.Name, "c", "a.mk"))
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
			for _, td := range alignedTypedefs {
				ws, wa := konst("Sz"+td.macro), konst("Al"+td.macro)
				m := regexp.MustCompile(`(?m)^// C: typedef [^\n]*\b` + td.c + `\n// (\d+) bytes, align (\d+)`).FindStringSubmatch(view)
				if m == nil {
					// A typedef with its type's alignment is a plain alias.
					if !regexp.MustCompile(`(?m)^// C: typedef [^\n]*\b` + td.c + `\nexport type `).MatchString(view) {
						t.Errorf("the binding has no typedef %s", td.c)
					}
					continue
				}
				size, _ := strconv.ParseInt(m[1], 10, 64)
				align, _ := strconv.ParseInt(m[2], 10, 64)
				if size != ws || align != wa {
					t.Errorf("typedef %s: the binding says %d bytes, align %d; Clang says %d, %d", td.c, size, align, ws, wa)
				}
			}
			for _, rec := range []struct{ tag, macro string }{{"struct HV", "Hv"}, {"struct HI", "Hi"}, {"struct HU", "Hu"}, {"struct HC", "Hc"}} {
				m := regexp.MustCompile(`(?m)^// C: ` + regexp.QuoteMeta(rec.tag) + `, (\d+) bytes, align (\d+)`).FindStringSubmatch(view)
				if m == nil {
					t.Errorf("the binding has no record %s", rec.tag)
					continue
				}
				size, _ := strconv.ParseInt(m[1], 10, 64)
				align, _ := strconv.ParseInt(m[2], 10, 64)
				if ws, wa := konst("Sz"+rec.macro), konst("Al"+rec.macro); size != ws || align != wa {
					t.Errorf("%s: the binding says %d bytes, align %d; Clang says %d, %d", rec.tag, size, align, ws, wa)
				}
			}
			members := []struct{ rec, member, macro string }{{"Hi", "i", "OfHiI"}, {"Hi", "x", "OfHiX"}, {"Hu", "u", "OfHuU"}, {"Hu", "d", "OfHuD"}}
			for _, mb := range members {
				off := konst(mb.macro)
				if !strings.Contains(view, "// C: member "+mb.member+", at byte "+strconv.FormatInt(off, 10)+"\nexport "+mb.rec+".") {
					t.Errorf("%s.%s is not at byte %d, Clang's offsetof", mb.rec, mb.member, off)
				}
			}
			want := []string{"export align(16) struct V4t {\n    export value: S4\n}", "export type V4t2 = V4t",
				"export align(16) struct V5t {\n    export value: S5\n}", "export align(16) struct V6t {\n    export value: V6tStruct\n}",
				"export struct S7 {\n", "export align(16) struct S7Type {\n    export value: S7\n}",
				"export struct Hv {\n    export c: u8\n    export v: V4t\n    export w: [2]V5t\n}",
				"export extern v_copy(dst: *V4t, src: *V4t)", "export Hi.I(&self): i32 {", "export Hi.X(&self): V4t2 {",
				"export packed struct Ui {\n    export value: i32\n}", "export packed struct D1t {\n    export value: S8\n}",
				"export Hu.U(&self): i32 {", "export Hu.D(&self): S8 {"}
			for _, w := range want {
				if !strings.Contains(view, w) {
					t.Errorf("the binding lacks %q\n%s", w, view)
				}
			}
			whys := map[string]string{
				"V64T":     "c.a: V64T (typedef) was skipped: over-aligned typedef",
				"I16":      "c.a: I16 (typedef) was skipped: over-aligned typedef",
				"v_byval":  "c.a: v_byval (func) was skipped: over-aligned typedef, by value",
				"v_ret":    "c.a: v_ret (func) was skipped: over-aligned typedef, by value",
				"i_byval":  "c.a: i_byval (func) was skipped: over-aligned typedef",
				"v_const":  "c.a: v_const (var) was skipped",
				"hc_const": "c.a: hc_const (var) was skipped",
				"u_byval":  "c.a: u_byval (func) was skipped: under-aligned typedef, by value",
			}
			for name, w := range whys {
				if got := strings.Join(s.CImportWhy(name), "\n"); !strings.Contains(got, w) {
					t.Errorf("mk cimport --why %s: %q, want %q", name, got, w)
				}
			}
		})
	}
}
