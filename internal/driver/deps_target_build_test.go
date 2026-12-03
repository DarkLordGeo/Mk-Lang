// Why: a pkg.Dep with an os or an arch must join the build of the targets
// it covers and no other: its modules, C imports, C sources and links take
// no part in a build for another target, and a package that only a test
// dependency reaches on that target is linked as one.
//
// What: TestDepTarget_BuildPerTarget (one fixture built for x86_64-windows,
// x86_64-linux and aarch64-linux against one cache, in both orders),
// TestDepTarget_TestOnlyOffTarget (a package reached by a restricted Dep
// and by a test Dep under another name), TestDepTarget_TreeShowsEveryDep
// (mk tree and mk why on each target) and TestDepTarget_FastBuildSeesDeps
// (a build whose every Dep is left out still reads their manifests).
// How: each restricted package's C source and header stop with #error on
// any other target, and its off-target pkg.Link names a file that is no
// archive, so a build that takes it in fails; the checks then compare the
// session's dependencies, C imports, links and link roots per target.

package driver

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mk/internal/types"
)

// tdRestricted is the package name under dir whose C must only be built
// where guard (a C preprocessor condition) holds: its header and C source
// stop with #error elsewhere. good is its link on its own target, bad a
// link on another whose file is no archive; value is what its C returns.
func tdRestricted(name, guard, good, bad, value string) map[string]string {
	stop := "#if !(" + guard + ")\n#error " + name + " is built on another target\n#endif\n"
	return map[string]string{
		name + "/pkg.mk": "const Package = pkg.Package(\n    name: \"" + name + "\",\n" +
			"    c_sources: [pkg.CSource(path: \"c/" + name + ".c\", flags: [])],\n" +
			"    c_imports: [pkg.CImport(name: \"" + name + "h\", headers: [\"c/" + name + ".h\"], defines: [], macros: [], vendor: false)],\n" +
			"    links: [" + good + ", " + bad + "],\n" +
			"    unsafe_modules: [\"" + name + "src\"],\n)\n",
		name + "/c/" + name + ".h": stop + "int " + name + "_c(void);\n",
		name + "/c/" + name + ".c": stop + "int " + name + "_c(void) { return " + value + "; }\n",
		name + "/" + name + "src/" + name + ".mk": "import c." + name + "h\n\nexport Get(): i32 {\n    var x: i32 = 0\n" +
			"    unsafe \"" + name + "_c is plain C\" {\n        x = " + name + "h." + name + "_c()\n    }\n    return x\n}\n" +
			"\nexport extern " + name + "_export(): i32 {\n    return Get() + 1\n}\n",
		name + "/lib/bad.bin": "this is no archive\n",
	}
}

// tdFiles is app with three deps: u (windows only), n (aarch64 only) and v
// (every target). Its module plat is selected per target and calls u on
// Windows, n on aarch64-linux and neither on x86_64-linux.
func tdFiles() map[string]string {
	files := map[string]string{}
	for k, v := range tdRestricted("u", "defined(_WIN32)",
		`pkg.Link(name: "user32.dll", kind: "dynamic", path: "lib/user32.def", target: "x86_64-windows")`,
		`pkg.Link(name: "ubad", kind: "static", path: "lib/bad.a", target: "x86_64-linux")`, "5") {
		files[k] = v
	}
	for k, v := range tdRestricted("n", "defined(__aarch64__)",
		`pkg.Link(name: "nz", kind: "static", path: "lib/nz.a", target: "aarch64-linux")`,
		`pkg.Link(name: "nbad", kind: "static", path: "lib/bad.lib", target: "x86_64-windows")`, "9") {
		files[k] = v
	}
	files["u/lib/bad.a"] = files["u/lib/bad.bin"]
	files["u/lib/user32.def"] = "MessageBeep\n"
	files["n/lib/bad.lib"] = files["n/lib/bad.bin"]
	files["n/lib/nz.a"] = "!<arch>\n"
	files["v/pkg.mk"] = "const Package = pkg.Package(\n    name: \"v\",\n)\n"
	files["v/v.mk"] = "export V(): i32 {\n    return 2\n}\n"
	files["app/pkg.mk"] = "const Package = pkg.Package(\n    name: \"app\",\n" + tgBins +
		"    deps: [pkg.Dep(name: \"u\", path: \"../u\", os: \"windows\"), pkg.Dep(name: \"n\", path: \"../n\", arch: \"aarch64\"), " +
		pathDep("v", "../v") + "],\n" +
		"    targets: [\n" +
		"        pkg.Select(os: \"windows\", modules: [pkg.Module(name: \"plat\", dir: \"plat/win\")]),\n" +
		"        pkg.Select(os: \"linux\", arch: \"aarch64\", modules: [pkg.Module(name: \"plat\", dir: \"plat/arm\")]),\n" +
		"        pkg.Select(os: \"linux\", arch: \"x86_64\", modules: [pkg.Module(name: \"plat\", dir: \"plat/lx\")]),\n" +
		"    ],\n)\n"
	files["app/plat/win/p.mk"] = "import u.usrc\n\nexport P(): i32 {\n    return usrc.Get()\n}\n"
	files["app/plat/arm/p.mk"] = "import n.nsrc\n\nexport P(): i32 {\n    return nsrc.Get()\n}\n"
	files["app/plat/lx/p.mk"] = "export P(): i32 {\n    return 0\n}\n"
	files["app/main.mk"] = "import plat\nimport v\n\nexport Main(sys: &System): WriteError!void {\n    var out := sys.Stdout()\n" +
		"    a := plat.P()\n    b := v.V()\n    try Print(mut out, \"{a} {b}\\n\", (a: a, b: b))\n}\n"
	return files
}

// tdFacts are the dependencies a built session took in, by name: its
// packages, the packages whose C imports it translated, the links that
// apply to its target and the dependencies with a module among the link
// roots.
type tdFacts struct{ deps, cimports, links, linked []string }

func tdFactsOf(s *Session) tdFacts {
	var f tdFacts
	for _, dp := range s.deps {
		f.deps = append(f.deps, dp.name)
		if slices.ContainsFunc(s.linkedMods(), func(m *modNode) bool {
			return m.tree == dp.tree || strings.HasPrefix(m.path, dp.cid+".")
		}) {
			f.linked = append(f.linked, dp.name)
		}
	}
	for _, ci := range s.w.depCImports {
		f.cimports = append(f.cimports, ci.man.Name)
	}
	for _, l := range linksFor(s.w.links, s.cfg.Target.Name) {
		f.links = append(f.links, l.Name)
	}
	for _, xs := range [][]string{f.deps, f.cimports, f.links, f.linked} {
		slices.Sort(xs)
	}
	return f
}

// TestDepTarget_BuildPerTarget: u is built, linked and run on Windows only,
// n built and linked for aarch64-linux only, v everywhere; builds of every
// target share one cache, in both orders, so no cached result of one
// target's narrowing serves another.
func TestDepTarget_BuildPerTarget(t *testing.T) {
	tools := needTools(t)
	targets := []types.Target{types.X86_64Windows, types.X86_64Linux, types.Aarch64Linux}
	for _, tg := range targets {
		if miss := tools.Need(tg.LLVMTriple); len(miss) > 0 {
			notRun(t, "the LLVM lacks %v for %s", miss, tg.Name)
		}
	}
	want := map[string]tdFacts{
		types.X86_64Windows.Name: {deps: []string{"u", "v"}, cimports: []string{"u"}, links: []string{"user32.dll"}, linked: []string{"u", "v"}},
		types.X86_64Linux.Name:   {deps: []string{"v"}, linked: []string{"v"}},
		types.Aarch64Linux.Name:  {deps: []string{"n", "v"}, cimports: []string{"n"}, links: []string{"nz"}, linked: []string{"n", "v"}},
	}
	app := filepath.Join(writeTree(t, tdFiles()), "app")
	cache := t.TempDir()
	for _, order := range [][]types.Target{targets, {targets[2], targets[1], targets[0]}} {
		for _, tg := range order {
			s, err := NewSession(Config{Root: app, Tools: tools, CacheDir: cache, Target: tg})
			if err != nil {
				t.Fatal(err)
			}
			r, paths, err := s.Build(filepath.Join(t.TempDir(), "app"+exeSuffix(tg)))
			if err != nil || len(r.Report.Diags) > 0 || len(paths) != 1 {
				t.Fatalf("%s: build: %v\n%s", tg.Name, err, r.Report.Text(r.Sources))
			}
			if got, w := tdFactsOf(s), want[tg.Name]; !slices.Equal(got.deps, w.deps) || !slices.Equal(got.cimports, w.cimports) ||
				!slices.Equal(got.links, w.links) || !slices.Equal(got.linked, w.linked) {
				t.Errorf("%s: took in %+v, want %+v", tg.Name, got, w)
			}
			if tg == types.X86_64Windows && HostTarget() == types.X86_64Windows {
				if out, errOut, code := runExe(t, tg, paths[0], ""); code != 0 || out != "5 2\n" {
					t.Errorf("run: exit %d, %q %q", code, out, errOut)
				}
			}
		}
	}
}

// TestDepTarget_TestOnlyOffTarget: q is n under the name q in deps
// (aarch64 only) and under qt in test_deps. On x86_64-windows only qt
// reaches it, so mk build there links none of it: its C source, which
// stops with #error off aarch64, is not compiled.
func TestDepTarget_TestOnlyOffTarget(t *testing.T) {
	tools := needTools(t)
	files := map[string]string{
		"q/pkg.mk": "const Package = pkg.Package(\n    name: \"q\",\n" +
			"    c_sources: [pkg.CSource(path: \"c/q.c\", flags: [])],\n    unsafe_modules: [\"qsrc\"],\n)\n",
		"q/c/q.c":       "#if !defined(__aarch64__)\n#error q is linked on another target\n#endif\nint q_c(void) { return 3; }\n",
		"q/qsrc/q.mk":   "extern q_c(): i32\n\nexport Q(): i32 {\n    var x: i32 = 0\n    unsafe \"q_c is plain C\" {\n        x = q_c()\n    }\n    return x\n}\n",
		"app/pkg.mk":    "const Package = pkg.Package(\n    name: \"app\",\n" + tgBins + "    deps: [pkg.Dep(name: \"q\", path: \"../q\", arch: \"aarch64\")],\n    test_deps: [" + pathDep("qt", "../q") + "],\n)\n",
		"app/main.mk":   "export Main(sys: &System): WriteError!void {\n    var out := sys.Stdout()\n    try Print(mut out, \"ok\\n\", ())\n}\n",
		"app/q_test.mk": "import qt.qsrc\n\ntest \"q\" {\n    Assert(qsrc.Q() >= 0)\n}\n",
	}
	app := filepath.Join(writeTree(t, files), "app")
	cache := t.TempDir()
	for _, c := range []struct {
		target types.Target
		linked []string
	}{{types.X86_64Windows, nil}, {types.Aarch64Linux, []string{"q"}}, {types.X86_64Windows, nil}} {
		if miss := tools.Need(c.target.LLVMTriple); len(miss) > 0 {
			notRun(t, "the LLVM lacks %v for %s", miss, c.target.Name)
		}
		s, err := NewSession(Config{Root: app, Tools: tools, CacheDir: cache, Target: c.target})
		if err != nil {
			t.Fatal(err)
		}
		r, paths, err := s.Build(filepath.Join(t.TempDir(), "app"+exeSuffix(c.target)))
		if err != nil || len(r.Report.Diags) > 0 || len(paths) != 1 {
			t.Fatalf("%s: mk build: %v\n%s", c.target.Name, err, r.Report.Text(r.Sources))
		}
		if got := tdFactsOf(s); !slices.Equal(got.linked, c.linked) {
			t.Errorf("%s: linked %q, want %q", c.target.Name, got.linked, c.linked)
		}
	}
}

// TestDepTarget_TreeShowsEveryDep: mk tree and mk why show the resolution,
// which is the same on every target: the root's aarch64-only a and b's
// windows-only w appear on each target, whatever its build keeps.
func TestDepTarget_TreeShowsEveryDep(t *testing.T) {
	t.Parallel()
	app := filepath.Join(writeTree(t, depGraphPkg()), "app")
	for _, tg := range []types.Target{types.X86_64Linux, types.Aarch64Linux, types.X86_64Windows} {
		cfg := Config{Root: app, Target: tg, LazyStd: true}
		s, err := NewSession(cfg)
		if err != nil {
			t.Fatal(err)
		}
		tree, err := s.Tree()
		if err != nil {
			t.Fatal(err)
		}
		clean(t, tree.Check)
		if got, want := strings.Join(tree.Lines, "\n"), "app\n  a (../a)\n  b (../b)\n    a (../a) (above)\n    w (../w)"; got != want {
			t.Errorf("%s: mk tree\n%s\nwant\n%s", tg.Name, got, want)
		}
		s, err = NewSession(cfg)
		if err != nil {
			t.Fatal(err)
		}
		why, err := s.Why("w")
		if err != nil {
			t.Fatalf("%s: mk why w: %v", tg.Name, err)
		}
		if got, want := strings.Join(why.Lines, "\n"), "app -> b (../b) -> w (../w)"; !strings.HasPrefix(got, want) {
			t.Errorf("%s: mk why w\n%s\nwant it to start %q", tg.Name, got, want)
		}
	}
}

// TestDepTarget_FastBuildSeesDeps: on a target its only Dep does not
// cover, the build still resolves that Dep, so an edit that breaks its
// manifest is reported by the next build, never replayed past.
func TestDepTarget_FastBuildSeesDeps(t *testing.T) {
	tools := needTools(t)
	host := HostTarget()
	other := "linux"
	if targetOS(host) == "linux" {
		other = "windows"
	}
	files := map[string]string{
		"w/pkg.mk":    "const Package = pkg.Package(\n    name: \"w\",\n)\n",
		"w/w.mk":      "export W(): i32 {\n    return 1\n}\n",
		"app/pkg.mk":  "const Package = pkg.Package(\n    name: \"app\",\n" + tgBins + "    deps: [pkg.Dep(name: \"w\", path: \"../w\", os: \"" + other + "\")],\n)\n",
		"app/main.mk": "export Main(sys: &System): WriteError!void {\n    var out := sys.Stdout()\n    try Print(mut out, \"ok\\n\", ())\n}\n",
	}
	root := writeTree(t, files)
	app := filepath.Join(root, "app")
	cache := t.TempDir()
	build := func() Result {
		s, err := NewSession(Config{Root: app, Tools: tools, CacheDir: cache, Target: host})
		if err != nil {
			t.Fatal(err)
		}
		r, _, err := s.Build(filepath.Join(t.TempDir(), "app"+exeSuffix(host)))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	for i := 0; i < 2; i++ {
		if r := build(); len(r.Report.Diags) > 0 {
			t.Fatalf("build %d:\n%s", i, r.Report.Text(r.Sources))
		}
	}
	if err := os.WriteFile(filepath.Join(root, "w", "pkg.mk"), []byte("const Package = pkg.Package(\n    name: 7,\n)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := build(); len(r.Report.Diags) == 0 {
		t.Errorf("the build after w's manifest broke reported nothing")
	}
}
