// Why: a package that only test_deps reach is checked in every command but
// must never put code into a program that mk test does not build: neither
// its exported extern functions nor its C import's shim may reach the link
// of mk build, and a dependency's own test dependency reaches no link at all.
// What: tests that such packages' modules are no link roots (linkedMods) and
// that mk build links and runs a package whose test-only dependency has C
// sources, a C import with a static inline function, an unsafe module and
// an exported extern function, while mk test links them and calls the C.
// How: tgHFiles is the test-only package h (h_c is defined only by its C
// source, which mk build leaves out, so linking any of h's code there is an
// undefined symbol); the fixtures place h under the root's test_deps or
// under a dependency's, and the tests build, run and test the package.

package driver

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mk/internal/types"
)

// tgHManifest is h's manifest: an unsafe module src, a C source that
// defines h_c, and, with cimport, the C import hh over c/hh.h.
func tgHManifest(cimport bool) string {
	m := "const Package = pkg.Package(\n    name: \"h\",\n" +
		"    c_sources: [pkg.CSource(path: \"c/h.c\", flags: [])],\n" +
		"    unsafe_modules: [\"src\"],\n"
	if cimport {
		m += "    c_imports: [pkg.CImport(name: \"hh\", headers: [\"c/hh.h\"], defines: [], macros: [], vendor: false)],\n"
	}
	return m + ")\n"
}

// tgHFiles is the test-only package h under dir. export adds an exported
// extern function, a link root wherever h's modules are linked; cimport
// adds the C import hh, whose static inline hh_twice the shim defines
// and which calls h_c.
func tgHFiles(dir string, export, cimport bool) map[string]string {
	src := "extern h_c(): i32\n\nexport H(): i32 {\n    var x: i32 = 0\n    unsafe \"h_c is plain C\" {\n        x = h_c()\n    }\n    return x\n}\n"
	if cimport {
		src = "import c.hh\n\nexport H(): i32 {\n    var x: i32 = 0\n    unsafe \"h_c is plain C\" {\n        x = hh.h_c()\n    }\n    return x\n}\n" +
			"\nexport Twice(): i32 {\n    var x: i32 = 0\n    unsafe \"hh_twice is a static inline C function\" {\n        x = hh.hh_twice()\n    }\n    return x\n}\n"
	}
	if export {
		src += "\nexport extern h_export(): i32 {\n    return H() + 1\n}\n"
	}
	files := map[string]string{
		dir + "/pkg.mk":   tgHManifest(cimport),
		dir + "/c/h.c":    "int h_c(void) { return 7; }\n",
		dir + "/src/h.mk": src,
	}
	if cimport {
		files[dir+"/c/hh.h"] = "int h_c(void);\nstatic inline int hh_twice(void) { return h_c() * 2; }\n"
	}
	return files
}

// tgBins is the app's bins field.
const tgBins = "    bins: [pkg.Bin(name: \"app\", root: \".\", subsystem: \"console\")],\n"

// tgRootTestDep is app with h in its test_deps: its test calls h (and
// hh_twice through Twice, with cimport).
func tgRootTestDep(export, cimport bool) map[string]string {
	test := "    Assert(src.H() == 7)\n"
	if cimport {
		test += "    Assert(src.Twice() == 14)\n"
	}
	files := tgHFiles("h", export, cimport)
	files["app/pkg.mk"] = "const Package = pkg.Package(\n    name: \"app\",\n" + tgBins +
		"    test_deps: [" + pathDep("h", "../h") + "],\n)\n"
	files["app/main.mk"] = "import h.src\n\nexport Main(sys: &System): WriteError!void {\n    var out := sys.Stdout()\n    try Print(mut out, \"ok\\n\", ())\n}\n\n" +
		"test \"h links\" {\n" + test + "}\n"
	return files
}

// tgDepTestDep is app with the dependency p, whose own test_deps hold h:
// h is no package of app's program, mk test included.
func tgDepTestDep(export, cimport bool) map[string]string {
	files := tgHFiles("h", export, cimport)
	files["p/pkg.mk"] = "const Package = pkg.Package(\n    name: \"p\",\n    test_deps: [" + pathDep("h", "../h") + "],\n)\n"
	files["p/src/p.mk"] = "import h.src\n\nexport P(): i32 {\n    return 2\n}\n\ntest \"p\" {\n    Assert(src.H() == 7)\n}\n"
	files["app/pkg.mk"] = "const Package = pkg.Package(\n    name: \"app\",\n" + tgBins +
		"    deps: [" + pathDep("p", "../p") + "],\n)\n"
	files["app/main.mk"] = "import p.src\n\nexport Main(sys: &System): WriteError!void {\n    var out := sys.Stdout()\n    try Print(mut out, \"ok\\n\", ())\n}\n\n" +
		"test \"p links\" {\n    Assert(src.P() == 2)\n}\n"
	return files
}

// tgLinksH reports whether any module of the dependency named h, or of its
// C build, is among s.linkedMods.
func tgLinksH(s *Session) bool {
	var h *depPkg
	for _, p := range s.deps {
		if p.name == "h" {
			h = p
		}
	}
	if h == nil {
		return false
	}
	return slices.ContainsFunc(s.linkedMods(), func(m *modNode) bool {
		return m.tree == h.tree || strings.HasPrefix(m.path, h.cid+".")
	})
}

// A test-only package's modules are link roots only in mk test, and a
// dependency's own test dependency's never.
func TestTestOnlyLink_LinkedMods(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		files   map[string]string
		testing bool
		want    bool
	}{
		{"root test_deps, build", tgRootTestDep(true, false), false, false},
		{"root test_deps, test", tgRootTestDep(true, false), true, true},
		{"dependency's test_deps, build", tgDepTestDep(true, false), false, false},
		{"dependency's test_deps, test", tgDepTestDep(true, false), true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			app := filepath.Join(writeTree(t, tc.files), "app")
			s, err := NewSession(Config{Root: app, StdDir: fakeStd(t), CacheDir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			s.testing = tc.testing
			r := s.runCheck()
			if !slices.ContainsFunc(s.deps, func(p *depPkg) bool { return p.name == "h" }) || s.pkgB == nil {
				t.Fatalf("deps %v\n%s", s.deps, r.Report.Text(r.Sources))
			}
			if got := tgLinksH(s); got != tc.want {
				t.Errorf("h's modules linked %v, want %v", got, tc.want)
			}
		})
	}
}

// mk build of a package whose test-only dependency asks for C sources, a C
// import, an unsafe module and exports an extern function links without
// any of them (h_c, which only h's C source defines, is never needed), on
// each backend and profile; the program runs.
func TestTestOnlyLink_BuildLeavesThemOut(t *testing.T) {
	tools := needTools(t)
	cache := t.TempDir()
	type fixture struct {
		name  string
		files map[string]string
	}
	fixtures := []fixture{
		{"root test_deps, export", tgRootTestDep(true, false)},
		{"root test_deps, C import shim", tgRootTestDep(false, true)},
		{"root test_deps, export and C import", tgRootTestDep(true, true)},
		{"dependency's test_deps, export", tgDepTestDep(true, false)},
		{"dependency's test_deps, C import shim", tgDepTestDep(false, true)},
	}
	modes := []struct {
		name    string
		profile types.Profile
		backend BackendMode
	}{
		{"dev", types.Dev, BackendLLVM},
		{"release", types.Release, BackendLLVM},
		{"native", types.Dev, BackendNative},
	}
	for _, fx := range fixtures {
		for _, md := range modes {
			t.Run(fx.name+"/"+md.name, func(t *testing.T) {
				app := filepath.Join(writeTree(t, fx.files), "app")
				s, err := NewSession(Config{Root: app, Tools: tools, CacheDir: cache, Target: types.X86_64Windows, Profile: md.profile, Backend: md.backend})
				if err != nil {
					t.Fatal(err)
				}
				r, paths, err := s.Build(filepath.Join(t.TempDir(), "app"+exeSuffix(types.X86_64Windows)))
				if err != nil || len(r.Report.Diags) > 0 || len(paths) != 1 {
					t.Fatalf("mk build: %v\n%s", err, r.Report.Text(r.Sources))
				}
				if out, errOut, code := runExe(t, types.X86_64Windows, paths[0], ""); code != 0 || out != "ok\n" {
					t.Errorf("run: exit %d, %q %q", code, out, errOut)
				}
			})
		}
	}
}

// mk test links the root's test-only dependency, its C source, C import
// shim and exported extern function included, and its test calls the C;
// a dependency's own test dependency stays out of mk test's link too.
func TestTestOnlyLink_TestLinksRootTestDeps(t *testing.T) {
	tools := needTools(t)
	cache := t.TempDir()
	for _, fx := range []struct {
		name  string
		files map[string]string
	}{
		{"root test_deps, export and C import", tgRootTestDep(true, true)},
		{"dependency's test_deps, export and C import", tgDepTestDep(true, true)},
	} {
		t.Run(fx.name, func(t *testing.T) {
			app := filepath.Join(writeTree(t, fx.files), "app")
			s, err := NewSession(Config{Root: app, Tools: tools, CacheDir: cache, Target: types.X86_64Windows})
			if err != nil {
				t.Fatal(err)
			}
			r, rep, err := s.Test(TestOptions{})
			if err != nil || rep == nil || rep.Passed != 1 || rep.Failed != 0 {
				t.Fatalf("mk test: %v %+v\n%s", err, rep, r.Report.Text(r.Sources))
			}
		})
	}
}
