// Why: a C function that takes an optional callback reads NULL as "no
// callback", so Mk code must be able to pass none to a C import's
// function-pointer parameter, and some(F) must still reach C as F.
// What: TestCImport_FnParamNone: an extern, a static inline function
// through the shim and a declared function-like macro, each called with
// none and with some(F), at dev, release and on the native backend.
// How: fnParamPackage writes a package whose C source calls the callback
// only when it is not NULL and returns -1 otherwise; the program prints
// each result.

package driver

import (
	"os"
	"path/filepath"
	"testing"

	"mk/internal/types"
)

func fnParamPackage() map[string]string {
	return map[string]string{
		"pkg.mk": manifest(map[string]string{"name": `"fp"`, "bins": `[pkg.Bin(name: "fp", root: "app", link_script: "", cpu: "", subsystem: "console")]`,
			"c_sources":      `[pkg.CSource(path: "fp.c", flags: [])]`,
			"c_imports":      `[pkg.CImport(name: "fp", headers: ["fp.h"], defines: [], macros: ["int FP_CALL(fp_cb cb, int x)"], vendor: false)]`,
			"unsafe_modules": `["app"]`}),
		"fp.h": `typedef int (*fp_cb)(int);
int fp_apply(int (*cb)(int), int x);
int fp_apply_typedef(fp_cb cb, int x);
int fp_nested(int (*h)(int (*inner)(int), int), int x);
static inline int fp_inline(fp_cb cb, int x) { return cb ? cb(x) + 1000 : -1; }
#define FP_CALL(cb, x) ((cb) ? (cb)(x) + 2000 : -1)
`,
		"fp.c": `#include "fp.h"
static int plus_one(int x) { return x + 1; }
int fp_apply(int (*cb)(int), int x) { return cb ? cb(x) : -1; }
int fp_apply_typedef(fp_cb cb, int x) { return cb ? cb(x) + 100 : -1; }
int fp_nested(int (*h)(int (*inner)(int), int), int x) { return h ? h(x > 0 ? plus_one : 0, x) : -1; }
`,
		"app/main.mk": `import c.fp

Twice(x: i32): i32 {
    return x * 2
}

Outer(inner: ?fn(i32): i32, x: i32): i32 {
    if f := inner {
        unsafe "inner is fp.c's plus_one" {
            return f(x) * 10
        }
    }
    return -7
}

export Main(sys: &System): WriteError!void {
    var r: [10]i32 = [0, 0, 0, 0, 0, 0, 0, 0, 0, 0]
    unsafe "fp's functions call the callback only when it is not NULL" {
        r[0] = fp.fp_apply(none, 5)
        r[1] = fp.fp_apply(some(Twice), 5)
        r[2] = fp.fp_apply_typedef(none, 6)
        r[3] = fp.fp_apply_typedef(some(Twice), 6)
        r[4] = fp.fp_inline(none, 7)
        r[5] = fp.fp_inline(some(Twice), 7)
        r[6] = fp.FP_CALL(none, 8)
        r[7] = fp.FP_CALL(some(Twice), 8)
        r[8] = fp.fp_nested(none, 9)
        r[9] = fp.fp_nested(some(Outer), 9) + fp.fp_nested(some(Outer), -1)
    }
    for x in r {
        try sys.Print("{x} ", (x))
    }
    try sys.Print("\n", ())
}
`,
	}
}

// TestCImport_FnParamNone: none reaches C as NULL and some(F) as F, for
// a plain extern, a typedef'd parameter, a static inline function, a
// declared macro and a callback whose own parameter is a callback.
func TestCImport_FnParamNone(t *testing.T) {
	tools := needTools(t)
	dir := writeTree(t, fnParamPackage())
	cache := t.TempDir()
	want := "-1 10 -1 112 -1 1014 -1 2016 -1 93 \n"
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
			r, paths, err := s.Build(filepath.Join(t.TempDir(), "fp"+exeSuffix(HostTarget())))
			if err != nil {
				t.Fatal(err)
			}
			if len(r.Report.Diags) > 0 || len(paths) != 1 {
				view, _ := os.ReadFile(filepath.Join(dir, "gen", HostTarget().Name, "c", "fp.mk"))
				t.Fatalf("build:\n%s\n%s", r.Report.Text(r.Sources), view)
			}
			out, errOut, code := runExe(t, HostTarget(), paths[0], "")
			if code != 0 || out != want {
				t.Errorf("exit %d, stdout %q, stderr %q; want %q", code, out, errOut, want)
			}
		})
	}
}
