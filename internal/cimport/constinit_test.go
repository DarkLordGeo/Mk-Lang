// Why: a C constant's binding must hold the value C gives it: an unsigned
// comparison, a float rounded to float, a _Bool from a non-zero float and
// a record field are each easy to get subtly wrong, and a wrong constant
// compiles and runs without a word.
// What: constInitHeader, TestCImport_ConstInitMatchesClang,
// TestCImport_ConstInitUndefinedSkipped, constFieldCases,
// TestCImport_ConstInitRecordFields and TestCImport_ConstInitNotConstant.
// How: the header's constants are translated for each target and their
// binding lines compared with the values Clang compiles them to (read
// from its IR for these very lines); the driver's run test compares the
// same constants with a Clang-compiled C function's at run time.

package cimport

import (
	"fmt"
	"strings"
	"testing"
)

// constInitHeader holds scalar and record constants whose values depend
// on C's conversion and comparison rules.
const constInitHeader = `typedef enum Lvl { LVL_LO = -2, LVL_HI = 0x7fffffff } Lvl;
typedef unsigned long long U64;
static const int CMP_UWRAP = (0u - 1) < 1u;
static const int CMP_NEG_U = -1 < 0u;
static const int CMP_NEG_LL = -1LL < 0u;
static const int CMP_GE_U = 0u >= (unsigned)-1;
static const int CMP_GT_ULL = -1 > 0ULL;
static const int CMP_ULL_WRAP = (0ULL - 1) < 1ULL;
static const int CMP_ULL_HI = 0x8000000000000000ULL >= 1ULL;
static const int CMP_LE_U = 5u <= (unsigned)-3;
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
static const _Bool B_TWO = 2;
static const _Bool B_NEGZERO = -0.0;
static const _Bool B_TINY = 1e-300;
static const unsigned char UC_BOOL = (_Bool)256 + 1;
static const int I_TRUNC = (int)-2.9;
static const unsigned U_FRAC = (unsigned)-0.5;
static const unsigned U_SHR = 0x80000000u >> 31;
static const int I_SHR = -8 >> 1;
static const long long LL_SHL = 1LL << 40;
static const U64 U64_SHR = ~0ULL >> 1;
static const Lvl E_LO = LVL_LO;
static const Lvl E_NEXT = (Lvl)(LVL_LO + 1);
static const signed char SC_WRAP = (signed char)200;
static const unsigned short US_NEG = (unsigned short)-1;
static const int TERN_U = (0u - 1 > 0) ? 7 : 9;
static const int TERN_ULL = (0ULL - 1 < 1ULL) ? 7 : 9;
static const int CH_FF = '\xff';
static const unsigned UDIV = (0u - 6) / 4u;
static const unsigned long long ULLDIV = (0ULL - 6) / 4ULL;
static const int SDIV = -7 / 2;
static const int SMOD = -7 % 2;
static const int CHAIN = CMP_ULL_WRAP + 10;
static const double D_CHAIN = F_FROM_D;
static const int F_CMP = 0.1f == 0.1;
static const int D_AND = 0.5 && 0.25;
struct Pair { double d; _Bool b; unsigned u; };
static const struct Pair PAIR = { 0.1f, 0.25, (0u - 1) > 1u };
struct Mix { float f; double d; _Bool b; unsigned long long u; int c; double r; float g[2]; struct Pair p; };
static const struct Mix MIX = { 0.1, (float)16777217, 1e-300, (0ULL - 1) < 1ULL, -1 > 0ULL, D_FROM_F,
    { 0.1, 16777217 }, { 1.0f / 3.0f, 0.5, 0x80000000u >> 31 } };
`

// TestCImport_ConstInitMatchesClang: every constant binds with the value
// Clang compiles it to, on each target; '\xff' is -1 where plain char is
// signed and 255 on aarch64-linux, where it is unsigned.
func TestCImport_ConstInitMatchesClang(t *testing.T) {
	for _, target := range []string{"x86_64-windows", "x86_64-linux", "aarch64-linux", "aarch64-macos"} {
		t.Run(target, func(t *testing.T) {
			res := translate(t, target, map[string]string{"k.h": constInitHeader}, Import{Name: "k", Headers: []string{"k.h"}})
			text := res.Modules[0]
			dumpIf(t, target+"-constinit.mk", text)
			chFF := "-1"
			if target == "aarch64-linux" {
				chFF = "255"
			}
			for _, want := range []string{
				"export const CmpUwrap: i32 = 0",
				"export const CmpNegU: i32 = 0",
				"export const CmpNegLl: i32 = 1",
				"export const CmpGeU: i32 = 0",
				"export const CmpGtUll: i32 = 1",
				"export const CmpUllWrap: i32 = 0",
				"export const CmpUllHi: i32 = 1",
				"export const CmpLeU: i32 = 1",
				"export const DFromF: f64 = 0.10000000149011612",
				"export const FFromD: f32 = 0.10000000149011612",
				"export const FRound: f32 = 16777216.0",
				"export const DViaF: f64 = 16777216.0",
				"export const DSum: f64 = 0.30000000000000004",
				"export const FMul: f32 = 0.30000001192092896",
				"export const DDiv: f64 = 0.3333333333333333",
				"export const FU64: f32 = 18446744073709552000.0",
				"export const DU64: f64 = 9223372036854778000.0",
				"export const BHalf: bool = true",
				"export const BTwo: bool = true",
				"export const BNegzero: bool = false",
				"export const BTiny: bool = true",
				"export const UcBool: u8 = 2",
				"export const ITrunc: i32 = -2",
				"export const UFrac: u32 = 0",
				"export const UShr: u32 = 1",
				"export const IShr: i32 = -4",
				"export const LlShl: i64 = 1099511627776",
				"export const U64Shr: U64 = 9223372036854775807",
				"export const ELo: Lvl = -2",
				"export const ENext: Lvl = -1",
				"export const ScWrap: i8 = -56",
				"export const UsNeg: u16 = 65535",
				"export const TernU: i32 = 7",
				"export const TernUll: i32 = 9",
				"export const ChFf: i32 = " + chFF,
				"export const Udiv: u32 = 1073741822",
				"export const Ulldiv: u64 = 4611686018427387902",
				"export const Sdiv: i32 = -3",
				"export const Smod: i32 = -1",
				"export const Chain: i32 = 10",
				"export const DChain: f64 = 0.10000000149011612",
				"export const FCmp: i32 = 0",
				"export const DAnd: i32 = 1",
				"export const PairConst: Pair = Pair(d: 0.10000000149011612, b: true, u: 1)",
				"export const MixConst: Mix = Mix(f: 0.10000000149011612, d: 16777216.0, b: true, u: 0, c: 1, r: 0.10000000149011612, " +
					"g: [0.10000000149011612, 16777216.0], p: Pair(d: 0.3333333432674408, b: true, u: 1))",
			} {
				if !strings.Contains(text, "\n"+want+"\n") {
					t.Errorf("binding lacks %q", want)
				}
			}
			if t.Failed() {
				t.Logf("binding:\n%s", text)
			}
		})
	}
}

// TestCImport_ConstInitUndefinedSkipped: a constant whose initializer has
// undefined behaviour in C (a shift by the type's width or more, a float
// out of the range of the integer or float it converts to) binds no value,
// although Clang folds each to one, and so does a record holding one; so
// does a plain char widened from a value with its top bit set, whose value
// depends on plain char's signedness.
func TestCImport_ConstInitUndefinedSkipped(t *testing.T) {
	const h = `static const int SHL_WIDE = 1 << 32;
static const unsigned SHL_WIDE_U = 1u << 40;
static const long long SHL_WIDE_LL = 1LL << 64;
static const int SHR_NEG = 1 >> -1;
static const signed char SC_SAT = (signed char)300.7;
static const unsigned U_NEG = (unsigned)-1.5;
static const long long LL_HUGE = (long long)1e30;
static const unsigned char UC_SAT = (unsigned char)256.0;
static const float F_OVER = 1e300;
static const int CHR_NEG = (char)-1;
struct Two { int a; int b; };
static const struct Two TWO_SHL = { 1, 1 << 32 };
static const struct Two TWO_SAT = { (int)3e9, 2 };
static const int KEEP = 1 << 31;
static const unsigned char UC_KEEP = (unsigned char)255.9;
static const int CHR_POS = (char)127;
`
	for _, target := range []string{"x86_64-windows", "x86_64-linux"} {
		t.Run(target, func(t *testing.T) {
			res := translate(t, target, map[string]string{"u.h": h}, Import{Name: "u", Headers: []string{"u.h"}})
			text := res.Modules[0]
			for _, name := range []string{"ShlWide", "ShlWideU", "ShlWideLl", "ShrNeg", "ScSat", "UNeg", "LlHuge", "UcSat", "FOver", "ChrNeg",
				"TwoShl", "TwoSat"} {
				if strings.Contains(text, "export const "+name+":") {
					t.Errorf("%s is bound, want it skipped:\n%s", name, text)
				}
			}
			wantLines(t, text, "export const Keep: i32 = -2147483648", "export const UcKeep: u8 = 255", "export const ChrPos: i32 = 127")
		})
	}
}

// constFieldCases: a C type, an initializer and the Mk literal of the value
// C gives it, for the record of TestCImport_ConstInitRecordFields.
var constFieldCases = []struct{ ctype, init, want string }{
	{"int", "(0u - 1) < 1u", "0"}, {"int", "-1 < 0u", "0"}, {"int", "-1LL < 0u", "1"},
	{"int", "0u >= (unsigned)-1", "0"}, {"int", "-1 > 0ULL", "1"}, {"int", "(0ULL - 1) < 1ULL", "0"},
	{"int", "0x8000000000000000ULL >= 1ULL", "1"}, {"int", "5u <= (unsigned)-3", "1"},
	{"double", "0.1f", "0.10000000149011612"}, {"float", "0.1", "0.10000000149011612"},
	{"float", "16777217", "16777216.0"}, {"double", "(float)16777217", "16777216.0"},
	{"double", "0.1 + 0.2", "0.30000000000000004"}, {"float", "0.1f * 3", "0.30000001192092896"},
	{"double", "1.0 / 3.0", "0.3333333333333333"}, {"float", "1.0f / 3.0f", "0.3333333432674408"},
	{"double", "0.1f + 0.2f", "0.30000001192092896"}, {"float", "0xFFFFFFFFFFFFFFFFULL", "18446744073709552000.0"},
	{"double", "0x8000000000000401ULL", "9223372036854778000.0"}, {"double", "-(float)0.1", "-0.10000000149011612"},
	{"_Bool", "0.5", "true"}, {"_Bool", "2", "true"}, {"_Bool", "-0.0", "false"}, {"_Bool", "1e-300", "true"},
	{"unsigned char", "(_Bool)256 + 1", "2"}, {"int", "(int)-2.9", "-2"}, {"unsigned", "(unsigned)-0.5", "0"},
	{"unsigned char", "(unsigned char)255.9", "255"}, {"unsigned", "0x80000000u >> 31", "1"}, {"int", "-8 >> 1", "-4"},
	{"long long", "1LL << 40", "1099511627776"}, {"int", "1 << 31", "-2147483648"}, {"U64", "~0ULL >> 1", "9223372036854775807"},
	{"Lvl", "LVL_LO", "-2"}, {"Lvl", "(Lvl)(LVL_LO + 1)", "-1"}, {"signed char", "(signed char)200", "-56"},
	{"unsigned short", "(unsigned short)-1", "65535"}, {"int", "(0u - 1 > 0) ? 7 : 9", "7"},
	{"int", "(0ULL - 1 < 1ULL) ? 7 : 9", "9"}, {"unsigned", "(0u - 6) / 4u", "1073741822"},
	{"unsigned long long", "(0ULL - 6) / 4ULL", "4611686018427387902"}, {"int", "-7 / 2", "-3"}, {"int", "-7 % 2", "-1"},
	{"int", "0.1f == 0.1", "0"}, {"int", "0.1 + 0.2 == 0.3", "0"}, {"int", "0.1f + 0.2f == 0.3f", "1"},
	{"int", "0.5 && 0.25", "1"}, {"int", "0.0 || 0", "0"}, {"int", "(char)127 + 1", "128"},
	{"float", "(float)(unsigned char)200", "200.0"}, {"long long", "(long long)(void*)-1", "-1"},
	{"unsigned", "(unsigned)(unsigned long long)(char*)0xFFFFFFFF1", "4294967281"}, {"_Bool", "(_Bool)(int*)4", "true"},
	{"_Bool", "(_Bool)(int*)0", "false"},
}

// TestCImport_ConstInitRecordFields: a record constant's fields, which the
// binding evaluates itself, get the value C gives each initializer, and a
// scalar constant with the same initializer binds the same value from
// Clang's probe.
func TestCImport_ConstInitRecordFields(t *testing.T) {
	var h, fields, inits, want strings.Builder
	h.WriteString("typedef enum Lvl { LVL_LO = -2, LVL_HI = 0x7fffffff } Lvl;\ntypedef unsigned long long U64;\n")
	for i, c := range constFieldCases {
		fmt.Fprintf(&fields, " %s x%d;", c.ctype, i)
		if i > 0 {
			inits.WriteString(", ")
			want.WriteString(", ")
		}
		inits.WriteString(c.init)
		fmt.Fprintf(&want, "x%d: %s", i, c.want)
		fmt.Fprintf(&h, "static const %s S%d = %s;\n", c.ctype, i, c.init)
	}
	fmt.Fprintf(&h, "struct AllFields {%s };\nstatic const struct AllFields ALL = { %s };\n", fields.String(), inits.String())
	for _, target := range []string{"x86_64-windows", "aarch64-linux"} {
		t.Run(target, func(t *testing.T) {
			res := translate(t, target, map[string]string{"r.h": h.String()}, Import{Name: "r", Headers: []string{"r.h"}})
			text := res.Modules[0]
			wantLines(t, text, "export const All: AllFields = AllFields("+want.String()+")")
			for i, c := range constFieldCases {
				at := strings.Index(text, fmt.Sprintf("\nexport const S%d: ", i))
				if end := strings.IndexByte(text[at+1:], '\n'); at < 0 || !strings.HasSuffix(text[at+1:at+1+end], " = "+c.want) {
					t.Errorf("scalar S%d = %s does not bind Clang's value as %s", i, c.init, c.want)
				}
			}
		})
	}
}

// TestCImport_ConstInitNotConstant: a constant Clang does not fold (a
// const volatile, a weak definition another object may replace), scalar
// or record, binds no value on each target, and the import of the header
// still binds its plain constants and a selectany record.
func TestCImport_ConstInitNotConstant(t *testing.T) {
	const h = `int G = 5;
struct Two { int a; int b; };
__attribute__((weak)) const struct Two WREC = { 1, 2 };
static const volatile struct Two VREC = { 3, 4 };
typedef volatile struct Two VTwo;
static const VTwo VTREC = { 5, 6 };
#pragma weak WPREC
const struct Two WPREC = { 7, 8 };
static const struct Two PREC = { 9, 10 };
#ifdef _WIN32
__declspec(selectany) const struct Two SREC = { 11, 12 };
#endif
static const int PLAIN = 3;
static const volatile int CV = 4;
__attribute__((weak)) const int W = 5;
struct F { int n; int a[]; };
static const struct F FL = { 1, { 2, 3 } };
static const char STR[] = "abc";
union U { int i; float f; };
static const union U UU = { 5 };
static const int *const PPTR = &PLAIN;
static const int AFTER = PLAIN + 1;
`
	for _, target := range []string{"x86_64-windows", "x86_64-linux", "aarch64-linux"} {
		t.Run(target, func(t *testing.T) {
			res := translate(t, target, map[string]string{"n.h": h}, Import{Name: "n", Headers: []string{"n.h"}})
			text := res.Modules[0]
			wantLines(t, text, "export const Prec: Two = Two(a: 9, b: 10)", "export const PlainConst: i32 = 3", "export const After: i32 = 4")
			if target == "x86_64-windows" {
				wantLines(t, text, "export const Srec: Two = Two(a: 11, b: 12)")
			}
			for _, name := range []string{"G", "Cv", "W", "Fl", "Str", "Uu", "Pptr", "Wrec", "Vrec", "Vtrec", "Wprec"} {
				if strings.Contains(text, "export const "+name+":") {
					t.Errorf("%s is bound as a const:\n%s", name, text)
				}
			}
		})
	}
}
