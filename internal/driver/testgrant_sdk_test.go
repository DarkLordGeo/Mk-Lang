// Why: a package that only test_deps reach is checked in every command, its
// C imports translated, but its manifest may not steer a link that does not
// include it: an sdk: true C import of a test-only package (or of a
// dependency's own test dependency) must add no SDK import library to mk
// build, while a linked dependency's sdk: true C import still does.
// What: tests that mk build of a package whose own (not sdk: true) C
// import's shim calls a function only the SDK's import libraries export
// fails to link that name when no linked package declares an sdk: true C
// import, whether or not a test-only package declares one, on each backend
// and profile; and that the same name resolves to the SDK's DLL when a
// linked dependency declares it.
// How: fake Windows Kits (fakeAutoLinkKits) with mkfake.lib exporting
// MkFakeMul from mkfake.dll serve as the host SDK (TestHooks.HostSDK); the
// root's C import ext has a static inline function calling MkFakeMul, and
// the package h has the sdk: true C import hh.

package driver

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mk/internal/toolchain"
	"mk/internal/types"
)

// tsdkRoot is the root package app: its C import ext (no sdk) wraps
// MkFakeMul in a static inline function Main calls; extra are more manifest
// lines.
func tsdkRoot(files map[string]string, imports, tests, extra string) {
	files["app/pkg.mk"] = tsvRootPkg(extra +
		"    c_imports: [pkg.CImport(name: \"ext\", headers: [\"ext.h\"], defines: [], macros: [], vendor: false)],\n")
	files["app/ext.h"] = "int MkFakeMul(int a, int b);\nstatic inline int MkShimCall(int v) { return MkFakeMul(v, 3); }\n"
	files["app/app/main.mk"] = imports + "import c.ext\n\nexport Main(sys: &System): WriteError!void {\n    var y: i32 = 0\n" +
		"    unsafe \"MkShimCall takes an int\" {\n        y = ext.MkShimCall(5)\n    }\n    try sys.Print(\"{y}\\n\", (y))\n}\n" + tests
}

// tsdkH is the package h with the sdk: true C import hh.
func tsdkH(files map[string]string) {
	files["h/pkg.mk"] = "const Package = pkg.Package(\n    name: \"h\",\n    unsafe_modules: [\"src\"],\n" +
		"    c_imports: [pkg.CImport(name: \"hh\", headers: [\"hh.h\"], defines: [], macros: [], vendor: false, include_dirs: [], sdk: true)],\n)\n"
	files["h/hh.h"] = "#include <windows.h>\n"
	files["h/src/h.mk"] = "import c.hh\n\nexport H(): u32 {\n    var x: u32 = 0\n" +
		"    unsafe \"GetCurrentProcessId takes nothing\" {\n        x = hh.GetCurrentProcessId()\n    }\n    return x\n}\n"
}

// tsdkFixtures are the trees of the tests: app alone, app with h in its
// test_deps, app with the dependency p whose test_deps hold h, and app with
// h in its deps.
func tsdkFixtures() (alone, rootTestDep, depTestDep, linkedDep map[string]string) {
	hTest := "\ntest \"h\" {\n    Assert(src.H() == src.H())\n}\n"
	alone = map[string]string{}
	tsdkRoot(alone, "", "", "")
	rootTestDep = map[string]string{}
	tsdkH(rootTestDep)
	tsdkRoot(rootTestDep, "import h.src\n", hTest, "    test_deps: ["+pathDep("h", "../h")+"],\n")
	depTestDep = map[string]string{}
	tsdkH(depTestDep)
	depTestDep["p/pkg.mk"] = "const Package = pkg.Package(\n    name: \"p\",\n    test_deps: [" + pathDep("h", "../h") + "],\n)\n"
	depTestDep["p/src/p.mk"] = "import h.src\n\nexport P(): i32 {\n    return 2\n}\n\ntest \"p\" {\n    Assert(src.H() == src.H())\n}\n"
	tsdkRoot(depTestDep, "import p.src\n", "\ntest \"p\" {\n    Assert(src.P() == 2)\n}\n", "    deps: ["+pathDep("p", "../p")+"],\n")
	linkedDep = map[string]string{}
	tsdkH(linkedDep)
	tsdkRoot(linkedDep, "import h.src\n", hTest, "    deps: ["+pathDep("h", "../h")+"],\n")
	return alone, rootTestDep, depTestDep, linkedDep
}

// tsdkModes are the backends and profiles each fixture builds with.
var tsdkModes = []struct {
	name    string
	profile types.Profile
	backend BackendMode
}{
	{"dev", types.Dev, BackendLLVM},
	{"release", types.Release, BackendLLVM},
	{"native", types.Dev, BackendNative},
}

// tsdkBuild runs mk build of files' app for x86_64-windows with the fake
// kits as the host SDK, and returns the build's report text, the paths it
// wrote and the executable's path.
func tsdkBuild(t *testing.T, tools *toolchain.Tools, sdkDirs []string, files map[string]string, profile types.Profile, backend BackendMode) (string, int, []string, string) {
	t.Helper()
	cfg := Config{Root: filepath.Join(writeTree(t, files), "app"), Tools: tools, CacheDir: t.TempDir(),
		Target: types.X86_64Windows, Profile: profile, Backend: backend}
	cfg.TestHooks.HostSDK = func(target string) ([]string, string) {
		if target != "x86_64-windows" {
			return nil, ""
		}
		return sdkDirs, "fake SDK"
	}
	s, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(t.TempDir(), "app.exe")
	r, paths, err := s.Build(exe)
	if err != nil {
		t.Fatal(err)
	}
	return r.Report.Text(r.Sources), len(r.Report.Diags), paths, exe
}

// tsdkKits is the fake kits' include directories as the host SDK's.
func tsdkKits(t *testing.T) []string {
	t.Helper()
	sdk := fakeAutoLinkKits(t, map[string][]shortImportSpec{
		"mkfake.lib": {{memberName: "m1", sym: "MkFakeMul", dll: "mkfake.dll", nameType: 1}},
	})
	return windowsSDKDirs(filepath.Join(sdk, "Include", "10.0.1.0"))
}

// mk build resolves no name of the program against the SDK of a C import
// that only a test-only package declares.
func TestTestOnlySDK_BuildAddsNoImportLib(t *testing.T) {
	tools := needTools(t)
	clearSysroots(t)
	sdkDirs := tsdkKits(t)
	alone, rootTestDep, depTestDep, _ := tsdkFixtures()
	for _, tc := range []struct {
		name  string
		files map[string]string
	}{
		{"no test-only package", alone},
		{"root test_deps", rootTestDep},
		{"dependency's test_deps", depTestDep},
	} {
		for _, md := range tsdkModes {
			t.Run(tc.name+", "+md.name, func(t *testing.T) {
				txt, ndiags, paths, exe := tsdkBuild(t, tools, sdkDirs, tc.files, md.profile, md.backend)
				if ndiags == 0 || len(paths) != 0 {
					t.Fatalf("mk build linked (mkfake.dll import %v); MkFakeMul must stay undefined",
						slices.Contains(imports(t, exe), "mkfake.dll:MkFakeMul"))
				}
				if !strings.Contains(txt, "MkFakeMul") {
					t.Errorf("the failed link does not name MkFakeMul:\n%s", txt)
				}
			})
		}
	}
}

// mk build of a package whose linked dependency declares an sdk: true C
// import resolves the program's remaining names against that SDK's import
// libraries.
func TestTestOnlySDK_LinkedDependencyAddsImportLib(t *testing.T) {
	tools := needTools(t)
	clearSysroots(t)
	sdkDirs := tsdkKits(t)
	_, _, _, linkedDep := tsdkFixtures()
	for _, md := range tsdkModes {
		t.Run(md.name, func(t *testing.T) {
			txt, ndiags, paths, exe := tsdkBuild(t, tools, sdkDirs, linkedDep, md.profile, md.backend)
			if ndiags != 0 || len(paths) != 1 {
				t.Fatalf("mk build of a linked sdk: true dependency failed:\n%s", txt)
			}
			if imps := imports(t, exe); !slices.Contains(imps, "mkfake.dll:MkFakeMul") {
				t.Errorf("PE imports %v, want mkfake.dll:MkFakeMul", imps)
			}
		})
	}
}
