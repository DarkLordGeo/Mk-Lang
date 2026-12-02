// Why: a constant variable that a later object-like macro of its name
// hides is still a C object, and the C code a program links with reads its
// value, not the macro's; the binding must hold the same value.
// What: constHidePackage and TestCImport_ConstHiddenByMacroDifferential.
// How: v.h defines the variables; k.h, import k, includes it and defines
// macros of two of their names, and m.h, import m, a macro of the third's.
// k.c includes v.h alone, so Clang compiles each function returning a
// variable with no macro in sight; the Mk program compares each imported
// variable, and each macro, with them.

package driver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// constHidePackage is the package: each line Main prints names a value
// and whether the binding equals C's.
func constHidePackage() map[string]string {
	return map[string]string{
		"pkg.mk": manifest(map[string]string{"name": `"ch"`, "bins": `[pkg.Bin(name: "ch", root: "app", link_script: "", cpu: "", subsystem: "console")]`,
			"c_sources": `[pkg.CSource(path: "k.c", flags: [])]`,
			"c_imports": `[pkg.CImport(name: "k", headers: ["k.h"], defines: [], macros: [], vendor: false), ` +
				`pkg.CImport(name: "m", headers: ["m.h"], defines: [], macros: [], vendor: false)]`,
			"unsafe_modules": `["app"]`}),
		"v.h": "#pragma once\nstatic const int SAME = 6;\nstatic const unsigned long long WIDE = 0ULL - 2;\nstatic const int GOOD = 5;\n" +
			"int read_same(void);\nunsigned long long read_wide(void);\nint read_good(void);\n",
		"k.h": "#include \"v.h\"\n#define SAME 7\n#define WIDE \\\n    8\n",
		"m.h": "#include \"v.h\"\n#define GOOD 9\n",
		"k.c": "#include \"v.h\"\nint read_same(void) { return SAME; }\nunsigned long long read_wide(void) { return WIDE; }\n" +
			"int read_good(void) { return GOOD; }\n",
		"app/main.mk": `import c.k
import c.m

export Main(sys: &System): WriteError!void {
    unsafe "k's functions are plain C" {
        try sys.Print("SAME {v} {same}\n", (v: k.SameConst, same: k.SameConst == k.read_same()))
        try sys.Print("WIDE {v} {same}\n", (v: k.WideConst, same: k.WideConst == k.read_wide()))
        try sys.Print("GOOD {v} {same}\n", (v: k.Good, same: k.Good == k.read_good()))
        try sys.Print("SAME# {v} {same}\n", (v: k.Same, same: k.Same == 7))
        try sys.Print("WIDE# {v} {same}\n", (v: k.Wide, same: k.Wide == 8))
        try sys.Print("GOOD# {v} {same}\n", (v: m.Good, same: m.Good == 9))
    }
}
`,
	}
}

// TestCImport_ConstHiddenByMacroDifferential: each variable a macro hides,
// in its own import or another's, binds the value of the Clang-compiled C
// object, and each macro binds its own.
func TestCImport_ConstHiddenByMacroDifferential(t *testing.T) {
	tools := needTools(t)
	dir := writeTree(t, constHidePackage())
	s, err := NewSession(Config{Root: dir, Tools: tools, CacheDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	r, paths, err := s.Build(filepath.Join(t.TempDir(), "ch"+exeSuffix(HostTarget())))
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
	want := "SAME 6 true\nWIDE 18446744073709551614 true\nGOOD 5 true\nSAME# 7 true\nWIDE# 8 true\nGOOD# 9 true\n"
	if out = strings.ReplaceAll(out, "\r\n", "\n"); out != want {
		t.Errorf("output:\n%s\nwant:\n%s", out, want)
	}
}
