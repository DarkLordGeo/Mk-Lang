// Why: a constant variable binds only with a probe, so the variables the
// preprocessed headers initialize must all be found, and nothing else.
// What: TestReadDefines_InitializedVariables, TestScalarOfLit and
// TestCImport_ConstInitAcrossImports.
// How: preprocessed text through readDefines, Mk literals through
// scalarOfLit, and two imports whose constants refer to each other's
// through translate.

package cimport

import (
	"strings"
	"testing"
)

// TestReadDefines_InitializedVariables: file-scope initialized
// declarators are probe entries after the macros, also after attributes
// and in a declaration's later declarators; function pointers, arrays,
// initializers inside braces or parentheses, comparisons and strings are
// not; a variable a macro defined later hides is one.
func TestReadDefines_InitializedVariables(t *testing.T) {
	text := strings.Join([]string{
		"#define BEFORE 1",
		"typedef int __mk_import_0;",
		"#define M 2",
		"static const int A = 1, B = A == 1;",
		"const int C __attribute__((unused)) = 3;",
		"extern __declspec(selectany) const int D asm(\"d\") = 4;",
		"int (*fp)(int) = 0;",
		"static const int arr[2] = { 1, 2 };",
		"enum E { E1 = 1, E2 = E1 <= 2 };",
		"struct S { int x; } s = { .x = 1 };",
		"static inline int f(int a) { int local = a; return local >= 0; }",
		"static const char *const str = \"a = b; c = d\";",
		"static const int",
		"    SPLIT =",
		"    5;",
		"# 12 \"k.h\"",
		"typedef int __mk_import_1;",
		"static const double LATER = 0.5;",
		"static const int HIDDEN = 7;",
		"#define HIDDEN 8",
		"static const int __mk_m_3 = 1;",
	}, "\n")
	objs, _ := readDefines(text)
	var macros, vars []string
	imps := map[string]int{}
	for _, m := range objs {
		if m.isVar {
			vars = append(vars, m.name)
			imps[m.name] = m.imp
			continue
		}
		if len(vars) > 0 {
			t.Errorf("macro %s after the variables", m.name)
		}
		macros = append(macros, m.name)
	}
	if got, want := strings.Join(macros, " "), "M HIDDEN"; got != want {
		t.Errorf("macros %q, want %q", got, want)
	}
	if got, want := strings.Join(vars, " "), "A B C D s str SPLIT LATER HIDDEN"; got != want {
		t.Errorf("variables %q, want %q", got, want)
	}
	if imps["A"] != 0 || imps["LATER"] != 1 {
		t.Errorf("imports A %d, LATER %d; want 0 and 1", imps["A"], imps["LATER"])
	}
}

// TestScalarOfLit: each literal mkValue writes reads back as its value.
func TestScalarOfLit(t *testing.T) {
	for _, tc := range []struct {
		lit, prim string
		want      constScalar
		ok        bool
	}{
		{"true", "bool", constScalar{u: 1}, true},
		{"false", "bool", constScalar{}, true},
		{"0.10000000149011612", "f32", constScalar{isFloat: true, f: 0.10000000149011612}, true},
		{"-2.5", "f64", constScalar{isFloat: true, f: -2.5}, true},
		{"-9223372036854775807 - 1", "i64", constScalar{u: 1 << 63, signed: true}, true},
		{"18446744073709551615", "u64", constScalar{u: 1<<64 - 1}, true},
		{"-56", "i8", constScalar{u: uint64(1<<64 - 56), signed: true}, true},
		{"x", "i32", constScalar{}, false},
		{"2", "bool", constScalar{}, false},
	} {
		got, ok := scalarOfLit(tc.lit, tc.prim)
		if ok != tc.ok || ok && got != tc.want {
			t.Errorf("scalarOfLit(%q, %q) = %+v, %v; want %+v, %v", tc.lit, tc.prim, got, ok, tc.want, tc.ok)
		}
	}
}

// TestCImport_ConstInitAcrossImports: a constant of the second import
// refers to the first's (a static and an extern definition) and to its
// typedef; each binds Clang's value, and a record field reading one gets
// the value the constant binds.
func TestCImport_ConstInitAcrossImports(t *testing.T) {
	res := translate(t, "x86_64-windows", map[string]string{
		"a.h": "#pragma once\ntypedef unsigned long long Flags;\nstatic const Flags FA = 1ULL << 63;\n" +
			"extern const float FX;\nconst float FX = 0.1;\n",
		"b.h": "#include \"a.h\"\nstatic const Flags FB = FA | ((0ULL - 1) < 1ULL) | 2;\nstatic const double DB = FX;\n" +
			"struct R { double d; Flags f; };\nstatic const struct R RB = { FX, FA > 1ULL };\n",
	}, Import{Name: "a", Headers: []string{"a.h"}}, Import{Name: "b", Headers: []string{"b.h"}})
	wantLines(t, res.Modules[0], "export const Fa: Flags = 9223372036854775808", "export const Fx: f32 = 0.10000000149011612")
	wantLines(t, res.Modules[1], "export const Fb: a.Flags = 9223372036854775810", "export const Db: f64 = 0.10000000149011612",
		"export const Rb: R = R(d: 0.10000000149011612, f: 1)")
}
