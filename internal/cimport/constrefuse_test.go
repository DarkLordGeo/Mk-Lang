// Why: a record constant's fields are evaluated by the binding itself, and
// a field whose initializer passes through a type the evaluation does not
// model (__int128, _BitInt, a pointer) must not bind a value C does not
// give it; a constant variable must still bind when only a function-like
// macro shares its name, and never with an object-like macro's value.
// What: TestCImport_ConstInitUnmodeledTypes,
// TestReadDefines_FunctionLikeMacroKeepsVariable,
// TestCImport_ConstInitBesideFunctionLikeMacro and
// TestCImport_ConstInitNeverMacroValue.
// How: each initializer is both a scalar constant and the one field of a
// record constant, translated for two targets; a binding of either must
// hold the value Clang compiles it to (read from Clang's IR for these
// lines). The macro cases go through readDefines and translate.

package cimport

import (
	"fmt"
	"strings"
	"testing"
)

// unmodeledCases: an initializer of type LL (long long) whose value passes
// through a type the record evaluation does not model, and the Mk literal
// of the value Clang gives it.
var unmodeledCases = []struct{ init, want string }{
	{"(LL)((__int128)0xFFFFFFFFFFFFFFFFULL * 2 / 2)", "-1"},
	{"(LL)((unsigned _BitInt(3))7 + (unsigned _BitInt(3))1)", "0"},
	{"(LL)(((unsigned __int128)1 << 63) * 4 >> 2)", "-9223372036854775807 - 1"},
	{"(LL)((int*)0 + 5)", "20"},
	{"(LL)((int*)16 - (int*)0)", "4"},
	{"(LL)(-(unsigned _BitInt(3))1)", "7"},
	{"(LL)(unsigned _BitInt(3))9", "1"},
	{"(unsigned _BitInt(3))8 ? 1 : 2", "2"},
	{"(int*)8 > (int*)4", "1"},
	{"(__int128)-1 < (unsigned long long)1", "1"},
}

// TestCImport_ConstInitUnmodeledTypes: neither a scalar constant nor a
// record field binds a value other than Clang's when its initializer
// computes in __int128, _BitInt or pointer arithmetic; a record constant
// whose fields compute in modeled types still binds.
func TestCImport_ConstInitUnmodeledTypes(t *testing.T) {
	var h strings.Builder
	h.WriteString("typedef long long LL;\nstruct RP { LL a; };\n")
	for i, c := range unmodeledCases {
		fmt.Fprintf(&h, "static const LL S%d = %s;\nstatic const struct RP R%d = { %s };\n", i, c.init, i, c.init)
	}
	h.WriteString("static const struct RP ROK = { (LL)(0ULL - 1) + (LL)(char)65 };\n")
	for _, target := range []string{"x86_64-windows", "x86_64-linux"} {
		t.Run(target, func(t *testing.T) {
			res := translate(t, target, map[string]string{"q.h": h.String()}, Import{Name: "q", Headers: []string{"q.h"}})
			text := res.Modules[0]
			wantLines(t, text, "export const Rok: Rp = Rp(a: 64)")
			for i, c := range unmodeledCases {
				for _, form := range []struct{ prefix, want string }{
					{fmt.Sprintf("export const S%d: Ll = ", i), c.want},
					{fmt.Sprintf("export const R%d: Rp = ", i), "Rp(a: " + c.want + ")"},
				} {
					at := strings.Index(text, "\n"+form.prefix)
					if at < 0 {
						continue
					}
					line := text[at+1:]
					line = line[:strings.IndexByte(line, '\n')]
					if line != form.prefix+form.want {
						t.Errorf("%s binds %q, want Clang's value %s or no binding", c.init, line, form.want)
					}
				}
			}
			if t.Failed() {
				t.Logf("binding:\n%s", text)
			}
		})
	}
}

// TestReadDefines_FunctionLikeMacroKeepsVariable: a function-like macro
// of a variable's name does not hide the variable from its probe line,
// which names it without a parenthesis after it, and neither does an
// object-like macro #undef-ed again; a variable an object-like macro live
// at the end of the unit hides is still a probe entry.
func TestReadDefines_FunctionLikeMacroKeepsVariable(t *testing.T) {
	text := strings.Join([]string{
		"typedef int __mk_import_0;",
		"static const int FNM = 5;",
		"#define FNM(a) (a)",
		"#define FN2(a) (a)",
		"static const int FN2 = 6;",
		"#define FN3 1",
		"#undef FN3",
		"#define FN3(x) x",
		"static const int FN3 = 7;",
		"static const int UND = 8;",
		"#define UND 9",
		"#undef UND",
		"static const int OBJ = 10;",
		"#define OBJ 11",
		"static const int OBJ2 = 12;",
		"#define OBJ2(x) x",
		"#undef OBJ2",
		"#define OBJ2 13",
	}, "\n")
	objs, funcs := readDefines(text)
	var vars []string
	for _, m := range objs {
		if m.isVar {
			vars = append(vars, m.name)
		}
	}
	if got, want := strings.Join(vars, " "), "FNM FN2 FN3 UND OBJ OBJ2"; got != want {
		t.Errorf("variables %q, want %q", got, want)
	}
	for _, name := range []string{"FNM", "FN2", "FN3"} {
		if _, ok := funcs[name]; !ok {
			t.Errorf("%s is no function-like macro", name)
		}
	}
}

// TestCImport_ConstInitBesideFunctionLikeMacro: a constant variable that
// shares its name with a function-like macro, defined before or after it,
// binds Clang's value on each target.
func TestCImport_ConstInitBesideFunctionLikeMacro(t *testing.T) {
	const h = `static const int FNM = 5;
#define FNM(a) (a)
#define FN2(a) ((a) + 100)
static const unsigned FN2 = 0u - 6;
struct Two { int a; int b; };
static const struct Two FNR = { 1, 2 };
#define FNR(x) x
`
	for _, target := range []string{"x86_64-windows", "x86_64-linux", "aarch64-linux"} {
		t.Run(target, func(t *testing.T) {
			res := translate(t, target, map[string]string{"f.h": h}, Import{Name: "f", Headers: []string{"f.h"}})
			wantLines(t, res.Modules[0], "export const Fnm: i32 = 5", "export const Fn2: u32 = 4294967290",
				"export const Fnr: Two = Two(a: 1, b: 2)")
		})
	}
}

// TestCImport_ConstInitNeverMacroValue: a constant variable that an
// object-like macro of its name, in its own header or another import's,
// hides at the end of the unit never binds the macro's value; the macro
// binds in its own import.
func TestCImport_ConstInitNeverMacroValue(t *testing.T) {
	res := translate(t, "x86_64-windows", map[string]string{
		"a.h": "#pragma once\nstatic const int OKV = 5;\nstatic const int SAME = 6;\n#define SAME 7\n",
		"b.h": "#include \"a.h\"\n#define OKV 9\n",
	}, Import{Name: "a", Headers: []string{"a.h"}}, Import{Name: "b", Headers: []string{"b.h"}})
	want := map[string]string{"OKV": " = 5", "SAME": " = 6"}
	lines := strings.Split(res.Modules[0], "\n")
	for i, line := range lines {
		name, ok := strings.CutPrefix(line, "// C: const ")
		if !ok || want[name] == "" {
			continue
		}
		if i+1 >= len(lines) || !strings.HasSuffix(lines[i+1], want[name]) {
			t.Errorf("variable %s binds %q, want its own value%s", name, lines[min(i+1, len(lines)-1)], want[name])
		}
	}
	if strings.Contains(res.Modules[0], "export const Okv: i32 = 9") {
		t.Errorf("module a binds another import's macro OKV:\n%s", res.Modules[0])
	}
	wantLines(t, res.Modules[0], "// C: #define SAME 7\nexport const Same: i32 = 7")
	wantLines(t, res.Modules[1], "export const Okv: i32 = 9")
}
