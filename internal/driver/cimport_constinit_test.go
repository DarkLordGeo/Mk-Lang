// Why: a C constant imported into Mk must equal the value the C compiler
// gives the same constant in the C objects it links with; a binding that
// rounds a float differently or compares unsigned values as signed
// compiles and runs without a word.
// What: constInitChecks, constInitFields, constInitPackage,
// TestCImport_ConstInitDifferential and TestCImport_ConstInitLinuxChecks.
// How: one header of constants, and of a record's fields, that depend on
// C's conversion and comparison rules; C functions compiled by Clang return
// each value, and the Mk program compares each imported one with them, at
// dev and release on the LLVM backend and on the native one.

package driver

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"mk/internal/types"
)

// constInitHeader's constants, each with the C function kind that returns
// it: i (long long), u (unsigned long long), b (_Bool as int), f (float)
// and d (double).
const constInitHeader = `typedef enum Lvl { LVL_LO = -2, LVL_HI = 0x7fffffff } Lvl;
typedef unsigned long long U64;
static const int CMP_UWRAP = (0u - 1) < 1u;
static const int CMP_NEG_U = -1 < 0u;
static const int CMP_NEG_LL = -1LL < 0u;
static const int CMP_GT_ULL = -1 > 0ULL;
static const int CMP_ULL_WRAP = (0ULL - 1) < 1ULL;
static const int CMP_ULL_HI = 0x8000000000000000ULL >= 1ULL;
static const double D_FROM_F = 0.1f;
static const float F_FROM_D = 0.1;
static const float F_ROUND = 16777217;
static const double D_VIA_F = (float)16777217;
static const double D_SUM = 0.1 + 0.2;
static const float F_MUL = 0.1f * 3;
static const double D_DIV = 1.0 / 3.0;
static const float F_U64 = 0xFFFFFFFFFFFFFFFFULL;
static const double D_U64 = 0x8000000000000401ULL;
static const _Bool B_HALF = 0.5;
static const _Bool B_NEGZERO = -0.0;
static const _Bool B_TINY = 1e-300;
static const unsigned char UC_BOOL = (_Bool)256 + 1;
static const int I_TRUNC = (int)-2.9;
static const unsigned U_FRAC = (unsigned)-0.5;
static const unsigned U_SHR = 0x80000000u >> 31;
static const int I_SHR = -8 >> 1;
static const long long LL_SHL = 1LL << 40;
static const U64 U64_SHR = ~0ULL >> 1;
static const Lvl E_NEXT = (Lvl)(LVL_LO + 1);
static const signed char SC_WRAP = (signed char)200;
static const unsigned short US_NEG = (unsigned short)-1;
static const int TERN_ULL = (0ULL - 1 < 1ULL) ? 7 : 9;
static const int CH_FF = '\xff';
static const unsigned long long ULLDIV = (0ULL - 6) / 4ULL;
static const int CHAIN = CMP_ULL_WRAP + 10;
static const double D_CHAIN = F_FROM_D;
static const int F_CMP = 0.1f == 0.1;
struct Pair { double d; _Bool b; unsigned u; };
static const struct Pair PAIR = { 0.1f, 0.25, (0u - 1) > 1u };
struct Mix { float f; double d; _Bool b; unsigned long long u; int c; double r; float g[2]; struct Pair p; };
static const struct Mix MIX = { 0.1, (float)16777217, 1e-300, (0ULL - 1) < 1ULL, -1 > 0ULL, D_FROM_F,
    { 0.1, 16777217 }, { 1.0f / 3.0f, 0.5, 0x80000000u >> 31 } };
long long ci(int k);
unsigned long long cu(int k);
int cb(int k);
float cf(int k);
double cd(int k);
`

// constInitChecks: each C expression, its Mk spelling and its kind.
var constInitChecks = []struct{ c, mk, kind string }{
	{"CMP_UWRAP", "k.CmpUwrap", "i"}, {"CMP_NEG_U", "k.CmpNegU", "i"}, {"CMP_NEG_LL", "k.CmpNegLl", "i"},
	{"CMP_GT_ULL", "k.CmpGtUll", "i"}, {"CMP_ULL_WRAP", "k.CmpUllWrap", "i"}, {"CMP_ULL_HI", "k.CmpUllHi", "i"},
	{"D_FROM_F", "k.DFromF", "d"}, {"F_FROM_D", "k.FFromD", "f"}, {"F_ROUND", "k.FRound", "f"},
	{"D_VIA_F", "k.DViaF", "d"}, {"D_SUM", "k.DSum", "d"}, {"F_MUL", "k.FMul", "f"}, {"D_DIV", "k.DDiv", "d"},
	{"F_U64", "k.FU64", "f"}, {"D_U64", "k.DU64", "d"},
	{"B_HALF", "k.BHalf", "b"}, {"B_NEGZERO", "k.BNegzero", "b"}, {"B_TINY", "k.BTiny", "b"},
	{"UC_BOOL", "k.UcBool", "u"}, {"I_TRUNC", "k.ITrunc", "i"}, {"U_FRAC", "k.UFrac", "u"}, {"U_SHR", "k.UShr", "u"},
	{"I_SHR", "k.IShr", "i"}, {"LL_SHL", "k.LlShl", "i"}, {"U64_SHR", "k.U64Shr", "u"}, {"E_NEXT", "k.ENext", "i"},
	{"SC_WRAP", "k.ScWrap", "i"}, {"US_NEG", "k.UsNeg", "u"}, {"TERN_ULL", "k.TernUll", "i"}, {"CH_FF", "k.ChFf", "i"},
	{"ULLDIV", "k.Ulldiv", "u"}, {"CHAIN", "k.Chain", "i"}, {"D_CHAIN", "k.DChain", "d"}, {"F_CMP", "k.FCmp", "i"},
	{"PAIR.d", "k.PairConst.d", "d"}, {"PAIR.b", "k.PairConst.b", "b"}, {"PAIR.u", "k.PairConst.u", "u"},
	{"MIX.f", "k.MixConst.f", "f"}, {"MIX.d", "k.MixConst.d", "d"}, {"MIX.b", "k.MixConst.b", "b"},
	{"MIX.u", "k.MixConst.u", "u"}, {"MIX.c", "k.MixConst.c", "i"}, {"MIX.r", "k.MixConst.r", "d"},
	{"MIX.g[0]", "k.MixConst.g[0]", "f"}, {"MIX.g[1]", "k.MixConst.g[1]", "f"},
	{"MIX.p.d", "k.MixConst.p.d", "d"}, {"MIX.p.b", "k.MixConst.p.b", "b"}, {"MIX.p.u", "k.MixConst.p.u", "u"},
}

// constInitFields: a C type and an initializer for each field of the
// record constant FIELDS, whose fields the binding evaluates itself.
var constInitFields = []struct{ ctype, init string }{
	{"int", "(0u - 1) < 1u"}, {"int", "-1 < 0u"}, {"int", "-1LL < 0u"}, {"int", "0u >= (unsigned)-1"}, {"int", "-1 > 0ULL"},
	{"int", "(0ULL - 1) < 1ULL"}, {"int", "0x8000000000000000ULL >= 1ULL"}, {"int", "5u <= (unsigned)-3"},
	{"double", "0.1f"}, {"float", "0.1"}, {"float", "16777217"}, {"double", "(float)16777217"}, {"double", "0.1 + 0.2"},
	{"float", "0.1f * 3"}, {"double", "1.0 / 3.0"}, {"float", "1.0f / 3.0f"}, {"double", "0.1f + 0.2f"},
	{"float", "0xFFFFFFFFFFFFFFFFULL"}, {"double", "0x8000000000000401ULL"}, {"double", "-(float)0.1"},
	{"_Bool", "0.5"}, {"_Bool", "2"}, {"_Bool", "-0.0"}, {"_Bool", "1e-300"}, {"unsigned char", "(_Bool)256 + 1"},
	{"int", "(int)-2.9"}, {"unsigned", "(unsigned)-0.5"}, {"unsigned char", "(unsigned char)255.9"},
	{"unsigned", "0x80000000u >> 31"}, {"int", "-8 >> 1"}, {"long long", "1LL << 40"}, {"int", "1 << 31"},
	{"U64", "~0ULL >> 1"}, {"Lvl", "LVL_LO"}, {"Lvl", "(Lvl)(LVL_LO + 1)"}, {"signed char", "(signed char)200"},
	{"unsigned short", "(unsigned short)-1"}, {"int", "(0u - 1 > 0) ? 7 : 9"}, {"int", "(0ULL - 1 < 1ULL) ? 7 : 9"},
	{"int", "'\\xff'"}, {"unsigned", "(0u - 6) / 4u"}, {"unsigned long long", "(0ULL - 6) / 4ULL"}, {"int", "-7 / 2"},
	{"int", "-7 % 2"}, {"int", "0.1f == 0.1"}, {"int", "0.1 + 0.2 == 0.3"}, {"int", "0.1f + 0.2f == 0.3f"},
	{"int", "0.5 && 0.25"}, {"int", "0.0 || 0"}, {"int", "(char)127 + 1"}, {"float", "(float)(unsigned char)200"},
	{"double", "D_FROM_F"}, {"int", "CMP_ULL_WRAP + 10"},
}

// constInitPackage is the package: k.c returns each constant, and each
// field of FIELDS, from a C function of its kind, and Main prints, per
// value, the imported one and whether it equals C's.
func constInitPackage() map[string]string {
	fns := map[string]string{"i": "long long ci", "u": "unsigned long long cu", "b": "int cb", "f": "float cf", "d": "double cd"}
	kinds := map[string]string{"int": "i", "long long": "i", "signed char": "i", "Lvl": "i", "unsigned": "u", "unsigned char": "u",
		"unsigned short": "u", "unsigned long long": "u", "U64": "u", "_Bool": "b", "float": "f", "double": "d"}
	checks := append([]struct{ c, mk, kind string }{}, constInitChecks...)
	var fields, inits strings.Builder
	for i, fc := range constInitFields {
		fmt.Fprintf(&fields, " %s x%d;", fc.ctype, i)
		if i > 0 {
			inits.WriteString(", ")
		}
		inits.WriteString(fc.init)
		checks = append(checks, struct{ c, mk, kind string }{fmt.Sprintf("FIELDS.x%d", i), fmt.Sprintf("k.FieldsConst.x%d", i), kinds[fc.ctype]})
	}
	header := constInitHeader + fmt.Sprintf("struct FieldsRec {%s };\nstatic const struct FieldsRec FIELDS = { %s };\n", fields.String(), inits.String())
	cases := map[string]*strings.Builder{}
	var mk strings.Builder
	mk.WriteString("import c.k\n\nexport Main(sys: &System): WriteError!void {\n    unsafe \"k's functions are plain C\" {\n")
	for n, ch := range checks {
		if cases[ch.kind] == nil {
			cases[ch.kind] = &strings.Builder{}
		}
		fmt.Fprintf(cases[ch.kind], "    case %d: return %s;\n", n, ch.c)
		var eq string
		switch ch.kind {
		case "i":
			eq = fmt.Sprintf("i64(%s) == k.ci(%d)", ch.mk, n)
		case "u":
			eq = fmt.Sprintf("u64(%s) == k.cu(%d)", ch.mk, n)
		case "b":
			eq = fmt.Sprintf("%s == (k.cb(%d) != 0)", ch.mk, n)
		case "f":
			eq = fmt.Sprintf("%s == k.cf(%d)", ch.mk, n)
		case "d":
			eq = fmt.Sprintf("%s == k.cd(%d)", ch.mk, n)
		}
		fmt.Fprintf(&mk, "        try sys.Print(\"%s {v} {same}\\n\", (v: %s, same: %s))\n", ch.c, ch.mk, eq)
	}
	mk.WriteString("    }\n}\n")
	var c strings.Builder
	c.WriteString("#include \"k.h\"\n")
	for _, kind := range []string{"i", "u", "b", "f", "d"} {
		fmt.Fprintf(&c, "%s(int k) {\n    switch (k) {\n", fns[kind])
		if b := cases[kind]; b != nil {
			c.WriteString(b.String())
		}
		c.WriteString("    }\n    return 0;\n}\n")
	}
	return map[string]string{
		"pkg.mk": manifest(map[string]string{"name": `"ci"`, "bins": `[pkg.Bin(name: "ci", root: "app", link_script: "", cpu: "", subsystem: "console")]`,
			"c_sources":      `[pkg.CSource(path: "k.c", flags: [])]`,
			"c_imports":      `[pkg.CImport(name: "k", headers: ["k.h"], defines: [], macros: [], vendor: false)]`,
			"unsafe_modules": `["app"]`}),
		"k.h":         header,
		"k.c":         c.String(),
		"app/main.mk": mk.String(),
	}
}

// TestCImport_ConstInitDifferential: every imported constant equals the
// value of the same C expression in the Clang-compiled C object, at dev
// and release, on the LLVM backend and on the native one.
func TestCImport_ConstInitDifferential(t *testing.T) {
	tools := needTools(t)
	dir := writeTree(t, constInitPackage())
	cache := t.TempDir()
	for _, tc := range []struct {
		name    string
		prof    types.Profile
		backend BackendMode
	}{
		{"dev", types.Dev, BackendLLVM},
		{"release", types.Release, BackendLLVM},
		{"native", types.Dev, BackendNative},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			native := 0
			cfg := Config{Root: dir, Profile: tc.prof, Backend: tc.backend, Tools: tools, CacheDir: cache}
			cfg.TestHooks.OnPack = func(ev PackEvent) {
				mu.Lock()
				if ev.Native {
					native++
				}
				mu.Unlock()
			}
			s, err := NewSession(cfg)
			if err != nil {
				t.Fatal(err)
			}
			r, paths, err := s.Build(filepath.Join(t.TempDir(), "ci"+exeSuffix(HostTarget())))
			if err != nil {
				t.Fatal(err)
			}
			if len(r.Report.Diags) > 0 || len(paths) != 1 {
				view, _ := os.ReadFile(filepath.Join(dir, "gen", HostTarget().Name, "c", "k.mk"))
				t.Fatalf("build:\n%s\n%s", r.Report.Text(r.Sources), view)
			}
			out, errOut, code := runExe(t, HostTarget(), paths[0], "")
			if code != 0 {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
			}
			if tc.backend == BackendNative && native == 0 {
				t.Errorf("no pack was emitted natively")
			}
			lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
			if want := len(constInitChecks) + len(constInitFields); len(lines) != want {
				t.Fatalf("%d lines, want %d:\n%s", len(lines), want, out)
			}
			for _, ln := range lines {
				if f := strings.Fields(ln); len(f) != 3 || f[2] != "true" {
					t.Errorf("imported constant differs from C's: %q", ln)
				}
			}
		})
	}
}

// TestCImport_ConstInitLinuxChecks: the same package binds and checks
// clean for x86_64-linux, whose binding is translated under the GNU
// target's rules.
func TestCImport_ConstInitLinuxChecks(t *testing.T) {
	tools := needTools(t)
	t.Setenv("MK_EVIDENCE", "")
	t.Setenv("MK_SYSROOT_x86_64-linux", t.TempDir())
	dir := writeTree(t, constInitPackage())
	s, err := NewSession(Config{Root: dir, Target: types.X86_64Linux, Tools: tools})
	if err != nil {
		t.Fatal(err)
	}
	if r := s.Check(); len(r.Report.Diags) > 0 {
		view, _ := os.ReadFile(filepath.Join(dir, "gen", "x86_64-linux", "c", "k.mk"))
		t.Fatalf("check:\n%s\n%s", r.Report.Text(r.Sources), view)
	}
}
