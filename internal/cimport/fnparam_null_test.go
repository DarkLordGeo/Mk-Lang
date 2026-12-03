// Why: C APIs take NULL for many function-pointer parameters (an optional
// callback, a destructor that may be absent), so a binding must let Mk pass
// none there, as it already does for a function pointer in a field or a
// result.
// What: TestCImport_FnParamOptional, the parameter forms of a function
// pointer in an extern's signature (a direct pointer, a typedef from another
// import, a function-typed parameter, a pointer taking a pointer, one before
// `...`, a static inline function's and a declared macro's) all spelled ?fn,
// and TestCImport_FnParamOptionalLinux, the same on the GNU layout.
// How: translates the headers through clang and checks the extern lines,
// and that no extern parameter is a plain fn type.

package cimport

import (
	"regexp"
	"strings"
	"testing"
)

const fnParamTypes = "typedef int (*t_cb)(int);\n"

const fnParamHeader = `#include "t.h"
typedef void (*p_log)(const char *msg);
int p_direct(int (*cb)(int), int x);
int p_typedef(t_cb cb, int x);
int p_fnparam(int f(int), int x);
int p_nested(int (*h)(int (*inner)(int)), int x);
int p_vararg(p_log log, const char *fmt, ...);
void p_unspellable(void (*v)(int, ...), int x);
static inline int p_inline(t_cb cb, int x) { return cb ? cb(x) : -1; }
#define P_MACRO(cb, x) ((cb) ? (cb)(x) : -2)
`

// plainFnParam matches an extern parameter of a plain (non-optional) fn
// type: "name: fn(".
var plainFnParam = regexp.MustCompile(`[(,] ?[a-z_0-9]+: fn\(`)

func checkFnParamOptional(t *testing.T, target string) {
	t.Helper()
	res := translate(t, target, map[string]string{"t.h": fnParamTypes, "p.h": fnParamHeader},
		Import{Name: "t", Headers: []string{"t.h"}},
		Import{Name: "p", Headers: []string{"p.h"}, Macros: []string{"int P_MACRO(t_cb cb, int x)"}})
	text := res.Modules[1]
	wantLines(t, text,
		"export extern p_direct(cb: ?fn(i32): i32, x: i32): i32",
		"export extern p_typedef(cb: t.TCb, x: i32): i32",
		"export extern p_fnparam(f: ?fn(i32): i32, x: i32): i32",
		"export extern p_nested(h: ?fn(?fn(i32): i32): i32, x: i32): i32",
		"export extern p_vararg(log: PLog, fmt: *u8, ...): i32",
		"export extern p_unspellable(v: *void, x: i32)",
		"export extern p_inline(cb: t.TCb, x: i32): i32",
		"export extern P_MACRO(cb: t.TCb, x: i32): i32")
	wantLines(t, res.Modules[0], "export type TCb = ?fn(i32): i32")
	wantLines(t, text, "export type PLog = ?fn(*u8)")
	for _, ln := range strings.Split(text, "\n") {
		if strings.HasPrefix(ln, "export extern ") && plainFnParam.MatchString(ln) {
			t.Errorf("an extern parameter is a plain fn type: %s", ln)
		}
	}
}

// TestCImport_FnParamOptional: every function-pointer parameter of an
// extern is ?fn, so none passes NULL, on the Windows layout.
func TestCImport_FnParamOptional(t *testing.T) {
	checkFnParamOptional(t, "x86_64-windows")
}

// TestCImport_FnParamOptionalLinux: the same on the GNU layout, which
// binds the same Mk text for these declarations.
func TestCImport_FnParamOptionalLinux(t *testing.T) {
	checkFnParamOptional(t, "x86_64-linux")
}
