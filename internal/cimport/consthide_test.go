// Why: a header may define a constant variable and later an object-like
// macro of the same name, in the same header or in another import's; the
// variable is still a C object with its own value, and its binding must
// hold that value, never the macro's, while the macro keeps its binding.
// What: TestReadDefines_HiddenVariables, TestCImport_ConstHiddenByMacro.
// How: preprocessed text through readDefines; a header of variables that
// object-like macros of their names hide (multi-line, empty and
// self-referential bodies, a record, a variable another reads, a
// variable Clang refuses between them) translated as two imports on three
// targets. Clang's own value for a hidden variable is read through a
// variable declared before the macro that copies it.

package cimport

import (
	"strings"
	"testing"
)

// TestReadDefines_HiddenVariables: a variable that an object-like macro
// of its name hides at the end of the unit is a probe entry marked hidden,
// with the macro's entry when the macro has one; a function-like macro or
// an #undef-ed one hides nothing.
func TestReadDefines_HiddenVariables(t *testing.T) {
	text := strings.Join([]string{
		"typedef int __mk_import_0;",
		"static const int OBJ = 1;",
		"#define OBJ 2",
		"static const int FN = 3;",
		"#define FN(a) (a)",
		"static const int UND = 4;",
		"#define UND 5",
		"#undef UND",
		"static const int EMPTY = 6;",
		"#define EMPTY",
		"static const int RE = 7;",
		"#define RE(x) x",
		"#undef RE",
		"#define RE 8",
		"static const int OTHER = 11;",
		"typedef int __mk_import_1;",
		"#define OTHER 10",
	}, "\n")
	objs, _ := readDefines(text)
	byName := map[string]*macro{}
	vars := map[string]*macro{}
	for _, m := range objs {
		if m.isVar {
			vars[m.name] = m
		} else {
			byName[m.name] = m
		}
	}
	for _, tc := range []struct {
		name   string
		hidden bool
		hider  *macro
	}{
		{"OBJ", true, byName["OBJ"]},
		{"FN", false, nil},
		{"UND", false, nil},
		{"EMPTY", true, nil},
		{"RE", true, byName["RE"]},
		{"OTHER", true, byName["OTHER"]},
	} {
		v := vars[tc.name]
		if v == nil {
			t.Errorf("variable %s has no probe entry", tc.name)
			continue
		}
		if v.hidden != tc.hidden || v.hider != tc.hider {
			t.Errorf("variable %s: hidden %v, hider %p; want %v, %p", tc.name, v.hidden, v.hider, tc.hidden, tc.hider)
		}
	}
	if m := byName["OTHER"]; m == nil || m.imp != 1 {
		t.Errorf("macro OTHER is not import 1's: %+v", m)
	}
}

// hiddenHeader: constant variables that object-like macros of their names
// hide; NC between them, and NCH that a macro hides, are variables Clang
// refuses as constants, so a probe line out of place binds or drops the
// wrong one; SAME_READ and AFTER read SAME's value as C does, before its
// macro.
const hiddenHeader = `#pragma once
struct Two { int a; int b; };
static const int SAME = 6;
static const int SAME_READ = SAME;
int NC = 1;
static const int GOOD = 5;
static const unsigned long long WIDE = 0ULL - 2;
static const struct Two REC = { 3, 4 };
static const int EMPTY = 11;
static const int LOOP = 12;
static const int MULTI = 13;
static const int AFTER = SAME + 1;
int NCH = 16;
static const int TAIL = 17;
#define SAME 7
#define NCH 18
#define WIDE 8
#define REC 9
#define EMPTY
#define LOOP LOOP
#define MULTI \
    (14 + \
     1)
`

// TestCImport_ConstHiddenByMacro: each hidden variable binds its own value,
// the one Clang gives it, beside the macro of its name; in its own import
// the macro keeps the name it binds alone, and the variable takes the next
// one. A macro of another import hides nothing in this one's names.
func TestCImport_ConstHiddenByMacro(t *testing.T) {
	for _, target := range []string{"x86_64-windows", "x86_64-linux", "aarch64-linux"} {
		t.Run(target, func(t *testing.T) {
			res := translate(t, target, map[string]string{
				"a.h": hiddenHeader,
				"b.h": "#include \"a.h\"\n#define GOOD 9\n",
			}, Import{Name: "a", Headers: []string{"a.h"}}, Import{Name: "b", Headers: []string{"b.h"}})
			a, b := res.Modules[0], res.Modules[1]
			wantLines(t, a,
				"// C: const SAME\nexport const SameConst: i32 = 6\n",
				"// C: const SAME_READ\nexport const SameRead: i32 = 6\n",
				"// C: const GOOD\nexport const Good: i32 = 5\n",
				"// C: const WIDE\nexport const WideConst: u64 = 18446744073709551614\n",
				"// C: const REC\nexport const RecConst: Two = Two(a: 3, b: 4)\n",
				"// C: const EMPTY\nexport const Empty: i32 = 11\n",
				"// C: const LOOP\nexport const LoopConst: i32 = 12\n",
				"// C: const MULTI\nexport const MultiConst: i32 = 13\n",
				"// C: const AFTER\nexport const After: i32 = 7\n",
				"// C: const TAIL\nexport const Tail: i32 = 17\n",
				"// C: #define SAME 7\nexport const Same: i32 = 7\n",
				"// C: #define NCH 18\nexport const Nch: i32 = 18\n",
				"// C: #define WIDE 8\nexport const Wide: i32 = 8\n",
				"// C: #define REC 9\nexport const Rec: i32 = 9\n",
				"// C: #define LOOP LOOP\nexport const Loop: i32 = 12\n",
				"export const Multi: i32 = 15\n")
			if strings.Contains(a, "// C: const NC") || strings.Contains(a, "export const Nc:") || strings.Contains(a, "NchConst") {
				t.Errorf("module a binds a variable that is no constant:\n%s", a)
			}
			if strings.Contains(a, "export const Good: i32 = 9") || strings.Contains(a, "GoodConst") {
				t.Errorf("module a binds or yields to import b's macro GOOD:\n%s", a)
			}
			wantLines(t, b, "// C: #define GOOD 9\nexport const Good: i32 = 9\n")
		})
	}
}
