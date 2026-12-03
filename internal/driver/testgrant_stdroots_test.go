// Why: when a package has C sources, the std modules its linked code
// imports become link roots, so the C may call their exported externs; a
// std module that only a test-only dependency imports is no part of the
// program mk build links and must not join them.
// What: TestTestOnlyLink_StdRootsSkipUnlinked.
// How: the root has a C source and imports the test-only package h, which
// alone imports std.csv; linkedMods is read after a check with and without
// the test session.

package driver

import (
	"path/filepath"
	"slices"
	"testing"
)

// TestTestOnlyLink_StdRootsSkipUnlinked: std.csv, imported by h alone, is a
// link root under mk test, which links h, and not under mk build.
func TestTestOnlyLink_StdRootsSkipUnlinked(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"h/pkg.mk":   "const Package = pkg.Package(\n    name: \"h\",\n)\n",
		"h/src/h.mk": "import std.csv\n\nexport H(): i32 {\n    if csv.DefaultOptions.record_fields == 0 {\n        return 0\n    }\n    return 7\n}\n",
		"app/pkg.mk": "const Package = pkg.Package(\n    name: \"app\",\n" + tgBins +
			"    c_sources: [pkg.CSource(path: \"c/a.c\", flags: [])],\n" +
			"    test_deps: [" + pathDep("h", "../h") + "],\n)\n",
		"app/c/a.c":   "int a_c(void) { return 1; }\n",
		"app/main.mk": "import h.src\n\nexport Main(sys: &System): WriteError!void {\n    var out := sys.Stdout()\n    try Print(mut out, \"ok\\n\", ())\n}\n\ntest \"h\" {\n    Assert(src.H() == 7)\n}\n",
	}
	app := filepath.Join(writeTree(t, files), "app")
	for _, testing := range []bool{false, true} {
		s, err := NewSession(Config{Root: app, LazyStd: true, CacheDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		s.testing = testing
		if r := s.runCheck(); len(r.Report.Diags) > 0 || s.pkgB == nil {
			t.Fatalf("testing %v:\n%s", testing, r.Report.Text(r.Sources))
		}
		got := slices.ContainsFunc(s.linkedMods(), func(m *modNode) bool { return m.std && m.path == "std.csv" })
		if got != testing {
			t.Errorf("testing %v: std.csv a link root %v, want %v", testing, got, testing)
		}
	}
}
