// Why: a C import binds a header's constants by evaluating them itself; a
// constant whose value, width or signedness differs from what Clang computes
// for the same target is a silent miscompile of every program that uses it.
//
// What: TestCImportDiff_Constants, TestCImportDiff_Planted and the pure
// TestCImportDiff_Compare.
//
// How: one package imports a header of integer, float, character, enum and
// static const constants (casts, shifts, sizeof, negative values, unsigned
// wraparound) and compiles a C source, by the toolchain's Clang, with one
// getter per constant that returns the constant's bytes and one that
// returns its size, signedness and floatness. The Mk program prints each
// bound constant beside the two getters' results, built with LLVM and with
// the native backend; every constant must be bound, and its Mk type and
// value must be the C ones.

package corpus

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"mk/internal/driver"
)

// cimportDiffHeader is the header the constants come from. Every #define,
// enumerator and static const in it is compared.
const cimportDiffHeader = `#define KA 42
#define KNEG -7
#define KMIN32 (-2147483647 - 1)
#define KMAX32 2147483647
#define KU32MAX 0xFFFFFFFFu
#define KWRAP (0u - 1u)
#define KNEGU -1u
#define KWRAP8 ((unsigned char)300)
#define KSCHAR ((signed char)200)
#define KU16 ((unsigned short)-1)
#define KUCHP1 ((unsigned char)-1 + 1)
#define KULLM1 ((unsigned long long)-1)
#define KSHU (1u << 31)
#define KSH30 (1 << 30)
#define KSH64 (1ULL << 63)
#define KSHR (-1 >> 1)
#define KSHRLL ((long long)-1 >> 63)
#define KLLMIN (-9223372036854775807LL - 1)
#define KULL 18446744073709551615ULL
#define KHEX 0x80000000
#define KDEC 2147483648
#define KNEGDEC -2147483648
#define KADDU (0x7FFFFFFF + 1u)
#define KLONG 0x7fffffffL
#define KDIV ((3 * 5 - 20) / 2)
#define KMOD (-7 % 3)
#define KTERN (1 ? -2 : 3u)
#define KCMP (3 > 2)
#define KNOT (~0u)
#define KXOR (0x5A5A ^ -1)
#define KFCAST ((int)-3.7)
#define KUCAST ((unsigned)3.7f)
#define KSZ sizeof(long long)
#define KSZS sizeof(struct k_s)
#define KSZA (sizeof(int[5]) - 21)
#define KCH 'A'
#define KCHFF '\xff'
#define KCHNL '\n'
#define KCHNUL '\0'
#define KMC 'ab'
#define KWCH L'\xffff'
#define KF1 1.5
#define KF2 1.5f
#define KF3 (1.0 / 3.0)
#define KF4 (-0.0)
#define KF5 (-0.0f)
#define KF6 ((float)0.1)
#define KF7 1e300
#define KF8 0x1p-1074
#define KF9 (-1.0f / 3)
#define KF10 ((double)16777217)
#define KF11 ((float)16777217)
struct k_s { char c; double d; };
enum k_e { KE_A = -1, KE_B, KE_C = 0x7fffffff };
enum k_c { KC_A = 'z', KC_B = sizeof(int) * 3, KC_C = -(1 << 4), KC_D = (unsigned char)-2 };
enum k_u { KU_A = 0x7FFFFFFF, KU_B = -0x7FFFFFFF - 1 };
static const int KS1 = -5;
static const unsigned long long KS2 = 0 - 1ull;
static const double KS3 = 2.5;
static const unsigned char KS4 = 255;
static const short KS5 = -32768;
static const float KS6 = -1.25f;
static const long long KS7 = (long long)1 << 40;
static const unsigned short KS8 = 70000;
static const signed char KS9 = -128;
static const double KS10 = 1e300;
`

// cimportDiffUnbound are the header's constants the C import leaves
// unbound, by the reason it gives. Each must still be skipped so; every
// other constant must be bound.
var cimportDiffUnbound = map[string]string{
	// A float macro's value is written in positional notation, and one
	// longer than 64 characters is skipped.
	"KF7": "macro value",
	"KF8": "macro value",
	// A static const double of the same value is skipped as a variable.
	"KS10": "variable that is not extern",
}

// cimportDiffName is a C name as the header declares it: the name
// of a #define, of an enumerator, or of a static const.
var (
	cimportDiffDefine = regexp.MustCompile(`(?m)^#define (\w+) `)
	cimportDiffEnum   = regexp.MustCompile(`(?m)^enum \w+ \{([^}]*)\};`)
	cimportDiffStatic = regexp.MustCompile(`(?m)^static const [\w ]+ (\w+) = `)
)

// cimportDiffNames are the header's constants, in its order: the
// #defines, then each enum's enumerators, then the static consts.
func cimportDiffNames(header string) []string {
	var names []string
	for _, m := range cimportDiffDefine.FindAllStringSubmatch(header, -1) {
		names = append(names, m[1])
	}
	for _, m := range cimportDiffEnum.FindAllStringSubmatch(header, -1) {
		for _, e := range strings.Split(m[1], ",") {
			if f := strings.Fields(strings.ReplaceAll(e, "=", " = ")); len(f) > 0 {
				names = append(names, f[0])
			}
		}
	}
	for _, m := range cimportDiffStatic.FindAllStringSubmatch(header, -1) {
		names = append(names, m[1])
	}
	return names
}

// cimportDiffMkName is the Mk name a C constant binds as: PascalCase of
// its underscore-separated words.
func cimportDiffMkName(c string) string {
	var b strings.Builder
	for _, w := range strings.Split(c, "_") {
		if w != "" {
			b.WriteString(strings.ToUpper(w[:1]) + strings.ToLower(w[1:]))
		}
	}
	return b.String()
}

// cimportDiffSource is the C source of the getters: k_v<i> returns
// constant i's bytes, zero-extended, and k_m<i> its size times 4, plus 2 for
// a floating type, plus 1 for a type whose -1 is negative. plant maps a C
// name to the expression the getters use in its place.
func cimportDiffSource(names []string, plant map[string]string) (getters, header string) {
	var g, h strings.Builder
	g.WriteString("#include \"k.h\"\n#include \"kget.h\"\n")
	g.WriteString("#define KT(e) __typeof__((void)0, (e))\n")
	g.WriteString("#define KBITS(e) { KT(e) x = (e); unsigned long long u = 0; __builtin_memcpy(&u, &x, sizeof x); return u; }\n")
	g.WriteString("#define KMETA(e) { return (int)(sizeof(KT(e)) * 4 + ((KT(e))0.5 != 0) * 2 + ((KT(e))-1 < 0)); }\n")
	for i, n := range names {
		e := n
		if p, ok := plant[n]; ok {
			e = p
		}
		fmt.Fprintf(&g, "unsigned long long k_v%d(void) KBITS(%s)\nint k_m%d(void) KMETA(%s)\n", i, e, i, e)
		fmt.Fprintf(&h, "unsigned long long k_v%d(void);\nint k_m%d(void);\n", i, i)
	}
	return g.String(), h.String()
}

// cimportDiffManifest imports lib/k.h and the getters' lib/kget.h as c.k
// and compiles lib/kget.c into the bin.
const cimportDiffManifest = `const Package = pkg.Package(
    name: "cimportdiff",
    bins: [pkg.Bin(name: "cimportdiff", root: "app", link_script: "", cpu: "", subsystem: "console")],
    deps: [],
    c_sources: [pkg.CSource(path: "lib/kget.c", flags: [])],
    c_imports: [pkg.CImport(name: "k", headers: ["lib/k.h", "lib/kget.h"], defines: [], macros: [], vendor: false)],
    asm_sources: [],
    targets: [],
    unsafe_modules: ["app"],
    links: [],
)
`

// cimportDiffType is a bound constant's Mk type: its width in bytes, and
// whether it is signed and floating.
type cimportDiffType struct {
	Name          string
	Size          int
	Signed, Float bool
}

var cimportDiffPrims = map[string]cimportDiffType{
	"i8": {"i8", 1, true, false}, "i16": {"i16", 2, true, false}, "i32": {"i32", 4, true, false}, "i64": {"i64", 8, true, false},
	"u8": {"u8", 1, false, false}, "u16": {"u16", 2, false, false}, "u32": {"u32", 4, false, false}, "u64": {"u64", 8, false, false},
	"int": {"int", 8, true, false}, "uint": {"uint", 8, false, false}, "f32": {"f32", 4, true, true}, "f64": {"f64", 8, true, true},
}

var (
	cimportDiffConst = regexp.MustCompile(`(?m)^export const (\w+): (\w+) = `)
	cimportDiffAlias = regexp.MustCompile(`(?m)^export type (\w+) = (\w+)$`)
)

// cimportDiffBound reads a binding view's constants: each one's Mk type,
// through the view's type aliases.
func cimportDiffBound(view string) (map[string]cimportDiffType, error) {
	alias := map[string]string{}
	for _, m := range cimportDiffAlias.FindAllStringSubmatch(view, -1) {
		alias[m[1]] = m[2]
	}
	out := map[string]cimportDiffType{}
	for _, m := range cimportDiffConst.FindAllStringSubmatch(view, -1) {
		t := m[2]
		for i := 0; i < 8 && alias[t] != ""; i++ {
			t = alias[t]
		}
		p, ok := cimportDiffPrims[t]
		if !ok {
			return nil, fmt.Errorf("const %s has type %s (%s), not an integer or a float", m[1], m[2], t)
		}
		if t != m[2] {
			p.Name = m[2] + " = " + t
		}
		out[m[1]] = p
	}
	return out, nil
}

// cimportDiffMain prints, for each bound constant i, "i mk bits meta": the
// constant's value (a float's Bits()) and the two getters' results.
func cimportDiffMain(names []string, bound map[string]cimportDiffType) string {
	var b strings.Builder
	b.WriteString("import c.k\n\nexport Main(sys: &System): WriteError!void {\n    unsafe \"the getters are plain C\" {\n")
	for i, n := range names {
		p, ok := bound[cimportDiffMkName(n)]
		if !ok {
			continue
		}
		mk := "k." + cimportDiffMkName(n)
		if p.Float {
			mk += ".Bits()"
		}
		fmt.Fprintf(&b, "        try sys.Print(\"%d {a} {b} {c}\\n\", (a: %s, b: k.k_v%d(), c: k.k_m%d()))\n", i, mk, i, i)
	}
	b.WriteString("    }\n}\n")
	return b.String()
}

// cimportDiffCompare judges the program's output: for each constant, the
// Mk type against the C type's size, signedness and floatness, and the
// value Mk printed against the C bytes read as that C type. It returns
// one problem per bound constant that differs, and one per line missing.
func cimportDiffCompare(names []string, bound map[string]cimportDiffType, out string) []string {
	got := map[int][3]string{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Fields(line)
		if len(f) != 4 {
			continue
		}
		i, err := strconv.Atoi(f[0])
		if err == nil {
			got[i] = [3]string{f[1], f[2], f[3]}
		}
	}
	var problems []string
	for i, n := range names {
		mk, ok := bound[cimportDiffMkName(n)]
		if !ok {
			continue
		}
		g, ok := got[i]
		if !ok {
			problems = append(problems, fmt.Sprintf("%s: no output line", n))
			continue
		}
		bits, err1 := strconv.ParseUint(g[1], 10, 64)
		meta, err2 := strconv.Atoi(g[2])
		if err1 != nil || err2 != nil {
			problems = append(problems, fmt.Sprintf("%s: unreadable line %q", n, g))
			continue
		}
		c := cimportDiffType{Size: meta / 4, Float: meta&2 != 0, Signed: meta&1 != 0}
		cval := cimportDiffValue(bits, c)
		if mk.Size != c.Size || mk.Float != c.Float || (!c.Float && mk.Signed != c.Signed) {
			problems = append(problems, fmt.Sprintf("%s: mk binds %s, clang's type is %s (value %s)", n, mk.Name, c.describe(), cval))
			continue
		}
		if g[0] != cval {
			problems = append(problems, fmt.Sprintf("%s: mk %s = %s, clang %s = %s", n, mk.Name, g[0], c.describe(), cval))
		}
	}
	return problems
}

// cimportDiffValue is bits, the C value's bytes zero-extended, as Mk
// prints a value of C type c: a float as its Bits(), an integer in
// decimal.
func cimportDiffValue(bits uint64, c cimportDiffType) string {
	if c.Size < 8 {
		bits &= 1<<(8*c.Size) - 1
	}
	if c.Float || !c.Signed {
		return strconv.FormatUint(bits, 10)
	}
	shift := uint(64 - 8*c.Size)
	return strconv.FormatInt(int64(bits<<shift)>>shift, 10)
}

func (c cimportDiffType) describe() string {
	switch {
	case c.Float:
		return fmt.Sprintf("a %d-byte float", c.Size)
	case c.Signed:
		return fmt.Sprintf("a %d-byte signed integer", c.Size)
	}
	return fmt.Sprintf("a %d-byte unsigned integer", c.Size)
}

// cimportDiffRun writes the package with plant, checks it, requires every
// constant of the header bound, then builds and runs it on the LLVM dev
// side and the native side; it returns each side's problems.
func cimportDiffRun(t *testing.T, plant map[string]string) map[OracleSide][]string {
	t.Helper()
	tools := needLLVM(t)
	names := cimportDiffNames(cimportDiffHeader)
	dir := t.TempDir()
	getters, gh := cimportDiffSource(names, plant)
	files := map[string]string{"pkg.mk": cimportDiffManifest, "lib/k.h": cimportDiffHeader, "lib/kget.h": gh, "lib/kget.c": getters,
		"app/main.mk": "export Main(sys: &System): WriteError!void {\n    try sys.Print(\"\\n\", ())\n}\n"}
	write := func() {
		for p, s := range files {
			f := filepath.Join(dir, filepath.FromSlash(p))
			if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f, []byte(s), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	write()
	cfg := driver.Config{Tools: tools, CacheDir: OracleCacheDir(), CacheBudget: OracleCacheBudget}
	c := cfg
	c.Root = dir
	s, err := driver.NewSession(c)
	if err != nil {
		t.Fatal(err)
	}
	if r := s.Check(); len(r.Report.Diags) > 0 {
		t.Fatalf("check of the C import:\n%s", r.Report.Text(r.Sources))
	}
	ci := s.CImports()
	if len(ci) != 1 {
		t.Fatalf("%d C imports, want 1", len(ci))
	}
	view, err := os.ReadFile(ci[0].View)
	if err != nil {
		t.Fatal(err)
	}
	bound, err := cimportDiffBound(string(view))
	if err != nil {
		t.Fatal(err)
	}
	skipped := map[string]string{}
	for _, d := range ci[0].SkippedDecls {
		skipped[d.Name] = d.Reason
	}
	for _, n := range names {
		_, ok := bound[cimportDiffMkName(n)]
		why, listed := cimportDiffUnbound[n]
		switch {
		case listed && ok:
			t.Errorf("%s is bound now, which cimportDiffUnbound says it is not: remove the entry", n)
		case listed && skipped[n] != why:
			t.Errorf("%s is skipped for %q, which cimportDiffUnbound says is %q", n, skipped[n], why)
		case !listed && !ok:
			t.Errorf("%s is not bound as const %s (skipped: %q)", n, cimportDiffMkName(n), skipped[n])
		}
	}
	if t.Failed() {
		t.FailNow()
	}
	files["app/main.mk"] = cimportDiffMain(names, bound)
	write()
	out := map[OracleSide][]string{}
	for _, side := range []OracleSide{SideDev, SideNative} {
		r := OracleSideRunner(filepath.Dir(dir), cfg, filepath.Join(t.TempDir(), "exe"), side)
		res, err := r.Run(ProgramCase{Program: filepath.Base(dir), Timeout: DefaultCaseTimeout}, driver.HostTarget().Name, side.Profile())
		if err != nil {
			t.Fatalf("%v: %v", side, err)
		}
		if res.Exit != 0 || res.TimedOut {
			t.Fatalf("%v: exit %d (timed out %v), stderr %s", side, res.Exit, res.TimedOut, res.Stderr)
		}
		out[side] = cimportDiffCompare(names, bound, string(res.Stdout))
	}
	return out
}

// TestCImportDiff_Constants: every constant of cimportDiffHeader binds with
// the type and the value Clang gives it, on the LLVM dev side and on the
// native side.
func TestCImportDiff_Constants(t *testing.T) {
	t.Parallel()
	for side, problems := range cimportDiffRun(t, nil) {
		for _, p := range problems {
			t.Errorf("%v: %s", side, p)
		}
	}
	n := len(cimportDiffNames(cimportDiffHeader))
	t.Logf("%d constants of %d compared with clang on %s, %d unbound as cimportDiffUnbound lists", n-len(cimportDiffUnbound), n, driver.HostTarget().Name, len(cimportDiffUnbound))
}

// TestCImportDiff_Planted: a getter that computes another value, or a
// value of another type, than the header's constant is found, on both
// sides, as exactly that constant.
func TestCImportDiff_Planted(t *testing.T) {
	t.Parallel()
	plant := map[string]string{"KWRAP8": "((unsigned char)301)", "KSCHAR": "((short)200)", "KF6": "((float)0.2)"}
	want := []string{"KWRAP8: mk u8 = 44, clang a 1-byte unsigned integer = 45",
		"KSCHAR: mk binds i8, clang's type is a 2-byte signed integer (value 200)",
		"KF6: mk f32 = 1036831949, clang a 4-byte float = 1045220557"}
	for side, problems := range cimportDiffRun(t, plant) {
		if strings.Join(problems, "\n") != strings.Join(want, "\n") {
			t.Errorf("%v: problems\n%s\nwant\n%s", side, strings.Join(problems, "\n"), strings.Join(want, "\n"))
		}
	}
}

// TestCImportDiff_Compare: the judgement over made-up output, without a
// toolchain.
func TestCImportDiff_Compare(t *testing.T) {
	t.Parallel()
	names := []string{"A", "B_C", "F", "U"}
	bound := map[string]cimportDiffType{"A": {"i8", 1, true, false}, "BC": {"KE = i32", 4, true, false},
		"F": {"f64", 8, true, true}, "U": {"u32", 4, false, false}}
	out := "0 -1 255 5\n1 -16 4294967280 17\n2 4609434218613702656 4609434218613702656 35\n3 4294967295 4294967295 16\n"
	if p := cimportDiffCompare(names, bound, out); len(p) != 0 {
		t.Errorf("agreeing output: %q", p)
	}
	for _, c := range []struct{ out, want string }{
		{"0 -1 255 4\n1 -16 4294967280 17\n2 4609434218613702656 4609434218613702656 35\n3 4294967295 4294967295 16\n",
			"A: mk binds i8, clang's type is a 1-byte unsigned integer (value 255)"},
		{"0 -1 255 5\n1 -16 4294967280 17\n2 4609434218613702656 4609434218613702657 35\n3 4294967295 4294967295 16\n",
			"F: mk f64 = 4609434218613702656, clang a 8-byte float = 4609434218613702657"},
		{"0 -1 255 5\n1 -16 4294967280 17\n2 4609434218613702656 4609434218613702656 35\n3 -1 4294967295 16\n",
			"U: mk u32 = -1, clang a 4-byte unsigned integer = 4294967295"},
		{"0 -1 255 5\n2 4609434218613702656 4609434218613702656 35\n3 4294967295 4294967295 16\n",
			"B_C: no output line"},
		{"0 -1 255 5\n1 -16 4294967280 33\n2 4609434218613702656 4609434218613702656 35\n3 4294967295 4294967295 16\n",
			"B_C: mk binds KE = i32, clang's type is a 8-byte signed integer (value 4294967280)"},
	} {
		if p := cimportDiffCompare(names, bound, c.out); len(p) != 1 || p[0] != c.want {
			t.Errorf("output %q: problems %q, want [%q]", c.out, p, c.want)
		}
	}
	if got := cimportDiffNames("#define X_Y 1\nenum e { E_A = -1, E_B, E_C = 3 };\nstatic const unsigned long long S = 2;\n"); strings.Join(got, " ") != "X_Y E_A E_B E_C S" {
		t.Errorf("names %q", got)
	}
}
