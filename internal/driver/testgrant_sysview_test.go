// Why: a package that only test_deps reach is checked in every command, so
// the system views its files name are loaded; but the link entries of those
// views must not resolve a name of a program that does not link the
// package: a view only a test-only package (or a dependency's own test
// dependency) calls may not add an import library or a lazy binding to mk
// build.
// What: tests that mk build of a package whose root declares a plain extern
// of a view function's name leaves it undefined when only a test-only
// package names that view function (eager and lazy entries), that mk test
// of the root's test dependency still binds it, that a name a linked build
// also wants keeps its entry, and that c.posix entries follow the same
// rule.
// How: fake Windows Kits (fakeAutoLinkKits) give generated windows and dxgi
// archives with link entries, served through TestHooks.SysViews;
// testNoSystem32 makes the host's System32 exports supply nothing, as on a
// host that is not Windows, so only the views' entries can bind the names.

package driver

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mk/internal/types"
)

// tsvArchives generates the fake kits' system views and returns a
// TestHooks.SysViews over them for x86_64-windows.
func tsvArchives(t *testing.T) func(target, name string) ([]byte, bool) {
	t.Helper()
	res, err := GenerateSystemViews(SysGenOptions{WindowsSDK: fakeAutoLinkKits(t, nil), Tools: needTools(t)})
	if err != nil {
		t.Fatal(err)
	}
	archives := map[string][]byte{}
	for _, v := range res.Views {
		archives[v.View.Meta.Name] = v.Archive
	}
	return func(target, name string) ([]byte, bool) {
		if target != "x86_64-windows" {
			return nil, false
		}
		b, ok := archives[name]
		return b, ok
	}
}

// tsvCall is one view function the fixtures call: the view, the function,
// the root's plain extern of the same symbol, the arguments of each call,
// and the imports the view call's arguments need.
type tsvCall struct {
	view, fn, rootExtern, viewArgs, rootArgs, argImports string
}

var (
	// tsvEager is user32's DestroyWindow, an eager entry of c.windows.
	tsvEager = tsvCall{"windows", "DestroyWindow", "extern DestroyWindow(h: i64): i32", "raw.Null[void]()", "0", "import std.raw\n"}
	// tsvLazy is dxgi's CreateDXGIFactory2, a lazy entry of c.dxgi.
	tsvLazy = tsvCall{"dxgi", "CreateDXGIFactory2", "extern CreateDXGIFactory2(flags: u32): i32", "0", "0", ""}
)

// tsvH is the package h under dir: its module src calls c's function
// through the view.
func tsvH(dir string, c tsvCall) map[string]string {
	return map[string]string{
		dir + "/pkg.mk": "const Package = pkg.Package(\n    name: \"h\",\n    unsafe_modules: [\"src\"],\n)\n",
		dir + "/src/h.mk": "import c." + c.view + "\n" + c.argImports + "\nexport H(): i32 {\n    var x: i32 = 0\n" +
			"    unsafe \"the call takes no pointer it keeps\" {\n        x = " + c.view + "." + c.fn + "(" + c.viewArgs + ")\n    }\n    return x\n}\n",
	}
}

// tsvRootMain is the root's main module: Main calls the symbol through the
// plain extern; with viaView it also calls it through the view, as a
// linked build that wants the view function. tests are the test blocks.
func tsvRootMain(c tsvCall, imports string, viaView bool, tests string) string {
	body := "        r = " + c.fn + "(" + c.rootArgs + ")\n"
	if viaView {
		imports += "import c." + c.view + "\n" + c.argImports
		body += "        r = r + " + c.view + "." + c.fn + "(" + c.viewArgs + ")\n"
	}
	if imports != "" {
		imports += "\n"
	}
	return imports + c.rootExtern + "\n\nexport Main(sys: &System): WriteError!void {\n    var r: i32 = 0\n" +
		"    unsafe \"the call takes no pointer it keeps\" {\n" + body + "    }\n    try sys.Print(\"{r}\\n\", (r))\n}\n" + tests
}

// tsvRootPkg is the root package app (bin module app, unsafe) with extra
// manifest lines.
func tsvRootPkg(extra string) string {
	return "const Package = pkg.Package(\n    name: \"app\",\n" +
		"    bins: [pkg.Bin(name: \"app\", root: \"app\", subsystem: \"console\")],\n" +
		"    unsafe_modules: [\"app\"],\n" + extra + ")\n"
}

// tsvRootTestDep is app with h in its test_deps; its test calls h.
func tsvRootTestDep(c tsvCall, viaView bool) map[string]string {
	files := tsvH("h", c)
	files["app/pkg.mk"] = tsvRootPkg("    test_deps: [" + pathDep("h", "../h") + "],\n")
	files["app/app/main.mk"] = tsvRootMain(c, "import h.src\n", viaView, "\ntest \"h\" {\n    Assert(src.H() == src.H())\n}\n")
	return files
}

// tsvRootOtherViewUse is tsvRootTestDep(tsvEager, false) whose Main also
// calls another function of c.windows, GetCurrentProcessId: the linked
// builds want the view, but not DestroyWindow.
func tsvRootOtherViewUse() map[string]string {
	files := tsvRootTestDep(tsvEager, false)
	main := files["app/app/main.mk"]
	main = strings.Replace(main, "import h.src\n", "import c.windows\nimport h.src\n", 1)
	main = strings.Replace(main, "    var r: i32 = 0\n", "    var r: i32 = 0\n    var pid: windows.Dword = 0\n", 1)
	main = strings.Replace(main, "        r = DestroyWindow(0)\n", "        r = DestroyWindow(0)\n        pid = windows.GetCurrentProcessId()\n        if pid == 0 {\n            r = r + 1\n        }\n", 1)
	files["app/app/main.mk"] = main
	return files
}

// tsvDepTestDep is app with the dependency p, whose own test_deps hold h.
func tsvDepTestDep(c tsvCall) map[string]string {
	files := tsvH("h", c)
	files["p/pkg.mk"] = "const Package = pkg.Package(\n    name: \"p\",\n    test_deps: [" + pathDep("h", "../h") + "],\n)\n"
	files["p/src/p.mk"] = "import h.src\n\nexport P(): i32 {\n    return 2\n}\n\ntest \"p\" {\n    Assert(src.H() == src.H())\n}\n"
	files["app/pkg.mk"] = tsvRootPkg("    deps: [" + pathDep("p", "../p") + "],\n")
	files["app/app/main.mk"] = tsvRootMain(c, "import p.src\n", false, "\ntest \"p\" {\n    Assert(src.P() == 2)\n}\n")
	return files
}

// tsvSession is a session over files' app for x86_64-windows with the
// generated views.
func tsvSession(t *testing.T, files map[string]string, views func(string, string) ([]byte, bool), backend BackendMode) *Session {
	t.Helper()
	cfg := Config{Root: filepath.Join(writeTree(t, files), "app"), Tools: needTools(t), CacheDir: t.TempDir(),
		Target: types.X86_64Windows, Backend: backend}
	cfg.TestHooks.SysViews = views
	s, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// tsvNoSystem32 makes System32 supply no name for the test's duration.
func tsvNoSystem32(t *testing.T) {
	old := testNoSystem32
	testNoSystem32 = true
	t.Cleanup(func() { testNoSystem32 = old })
}

// mk build of a package whose only use of a view function is a test-only
// package's leaves the root's plain extern of that name undefined: the
// view's entry, eager or lazy, binds nothing in a program that does not
// link the package.
func TestTestOnlySysView_BuildBindsNothing(t *testing.T) {
	tsvNoSystem32(t)
	views := tsvArchives(t)
	for _, tc := range []struct {
		name    string
		files   map[string]string
		fn      string
		backend BackendMode
	}{
		{"root test_deps, eager", tsvRootTestDep(tsvEager, false), tsvEager.fn, BackendLLVM},
		{"root test_deps, eager, native", tsvRootTestDep(tsvEager, false), tsvEager.fn, BackendNative},
		{"root test_deps, eager, the root calls the view too", tsvRootOtherViewUse(), tsvEager.fn, BackendLLVM},
		{"root test_deps, lazy", tsvRootTestDep(tsvLazy, false), tsvLazy.fn, BackendLLVM},
		{"dependency's test_deps, eager", tsvDepTestDep(tsvEager), tsvEager.fn, BackendLLVM},
		{"dependency's test_deps, lazy", tsvDepTestDep(tsvLazy), tsvLazy.fn, BackendLLVM},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := tsvSession(t, tc.files, views, tc.backend)
			exe := filepath.Join(t.TempDir(), "app.exe")
			r, paths, err := s.Build(exe)
			if err != nil {
				t.Fatal(err)
			}
			if s.w.sysviews == nil || s.w.sysviews.mods[tsvView(tc.fn)] == nil {
				t.Fatalf("the view of %s was not loaded for the check:\n%s", tc.fn, r.Report.Text(r.Sources))
			}
			if _, ok := s.w.sysviews.links[tc.fn]; ok {
				t.Errorf("the link entries hold %s, which only a package outside the link calls", tc.fn)
			}
			txt := r.Report.Text(r.Sources)
			if len(r.Report.Diags) == 0 || len(paths) != 0 {
				t.Fatalf("mk build linked %v (imports %v); %s must stay undefined", paths, importedDLLs(t, exe), tc.fn)
			}
			if !strings.Contains(txt, tc.fn) {
				t.Errorf("the failed link does not name %s:\n%s", tc.fn, txt)
			}
		})
	}
}

// tsvView is the view of a fixture function.
func tsvView(fn string) string {
	if fn == tsvLazy.fn {
		return tsvLazy.view
	}
	return tsvEager.view
}

// A view function a linked build calls keeps its entry when a test-only
// package calls it too: mk build binds the root's plain extern of the name
// and the view's call to user32 eagerly.
func TestTestOnlySysView_SharedWantKeepsEntry(t *testing.T) {
	tsvNoSystem32(t)
	views := tsvArchives(t)
	s := tsvSession(t, tsvRootTestDep(tsvEager, true), views, BackendLLVM)
	exe := filepath.Join(t.TempDir(), "app.exe")
	r, paths, err := s.Build(exe)
	if err != nil || len(r.Report.Diags) > 0 || len(paths) != 1 {
		t.Fatalf("mk build: %v\n%s", err, r.Report.Text(r.Sources))
	}
	if dlls := importedDLLs(t, exe); !slices.Contains(dlls, "user32.dll") {
		t.Errorf("PE imports %v, want user32.dll", dlls)
	}
}

// mk test links the root's test-only dependency, so the view function it
// calls binds through the view's entry and its test runs on Windows hosts
// (and cross-links with the user32.dll import on non-Windows hosts).
func TestTestOnlySysView_TestBindsRootTestDep(t *testing.T) {
	tsvNoSystem32(t)
	views := tsvArchives(t)
	s := tsvSession(t, tsvRootTestDep(tsvEager, false), views, BackendLLVM)
	if HostTarget() == types.X86_64Windows {
		r, rep, err := s.Test(TestOptions{})
		if err != nil || rep == nil || rep.Passed != 1 || rep.Failed != 0 {
			t.Fatalf("mk test: %v %+v\n%s", err, rep, r.Report.Text(r.Sources))
		}
	} else {
		s.cfg.Profile = types.TestProfile
		s.testing = true
		s.startTools()
		defer s.joinTools()
		r := s.runCheck()
		defer s.w.maybeGC()
		if len(r.Report.Diags) > 0 {
			t.Fatalf("mk test check:\n%s", r.Report.Text(r.Sources))
		}
		all := s.w.packageTests(s.testModules())
		if len(all) != 1 {
			t.Fatalf("mk test found %d tests, want 1", len(all))
		}
		s.w.testMain(s.runner, all)
		place, keyed := s.runPlacement("mk-test")
		exe, ds := s.native(binTarget{name: "mk-test", mod: s.runner}, place, keyed)
		if len(ds) > 0 {
			s.p.diags = append(s.p.diags, ds...)
			res := s.p.result(s.w, s.cfg.MaxDiags)
			t.Fatalf("mk test link:\n%s", res.Report.Text(res.Sources))
		}
		if dlls := importedDLLs(t, exe); !slices.Contains(dlls, "user32.dll") {
			t.Errorf("test runner PE imports %v, want user32.dll", dlls)
		}
	}
	if lk := s.w.sysviews.links[tsvEager.fn]; !strings.EqualFold(lk.Lib, "user32.dll") {
		t.Errorf("the link entry of %s is %+v, want user32.dll", tsvEager.fn, lk)
	}
}

// c.posix entries follow the same rule: a function only a test-only
// package calls has an entry only when mk test links the package.
func TestTestOnlySysView_PosixEntries(t *testing.T) {
	t.Parallel()
	hooks := fakePosix(t)
	for _, tc := range []struct {
		name      string
		testing   bool
		wantEntry bool
	}{
		{"build", false, false},
		{"test", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			files := map[string]string{
				"h/pkg.mk":   "const Package = pkg.Package(\n    name: \"h\",\n    unsafe_modules: [\"src\"],\n)\n",
				"h/src/h.mk": "import c.posix\n\nexport H(): u32 {\n    var x: u32 = 0\n    unsafe \"getuid has no parameters\" {\n        x = posix.getuid()\n    }\n    return x\n}\n",
				"app/pkg.mk": tsvRootPkg("    test_deps: [" + pathDep("h", "../h") + "],\n"),
				"app/app/main.mk": "import h.src\n\nexport Main(sys: &System): WriteError!void {\n    _ = sys\n}\n\n" +
					"test \"h\" {\n    Assert(src.H() == src.H())\n}\n",
			}
			cfg := Config{Root: filepath.Join(writeTree(t, files), "app"), StdDir: fakeStd(t), CacheDir: t.TempDir(), Target: types.X86_64Linux, TestHooks: hooks}
			s, err := NewSession(cfg)
			if err != nil {
				t.Fatal(err)
			}
			s.testing = tc.testing
			r := s.runCheck()
			if s.w.sysviews == nil || s.w.sysviews.mods["posix"] == nil {
				t.Fatalf("c.posix was not loaded:\n%s", r.Report.Text(r.Sources))
			}
			if _, has := s.w.sysviews.posixLinks["getuid"]; has != tc.wantEntry {
				t.Errorf("getuid's entry present %v under testing %v", has, tc.testing)
			}
		})
	}
}
