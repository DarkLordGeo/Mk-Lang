// Why: a C source's flags may name files and directories relative to the
// package (-Iinc, -include inc/pre.h), as a C build run from the package
// root would; they must resolve there, and the object's cache key must
// still cover what they reach.
// What: TestCObj_RelativeFlagPaths (each flag form, built, run, edited and
// rebuilt, with the object cached exactly when its flags are modelled),
// TestCObj_RelativeFlagShadow (a header added to an earlier relative
// directory), TestCObj_RelativeFlagDep (a dependency's C source resolves
// under the dependency's root), TestCObj_RelativeFlagRelease and
// TestCObj_RelativeFlagLinux (build only).
// How: packages written to temp directories and built under
// Config.CacheVerify against one cache; the cache's C object sidecars are
// counted against a package with the same C and no flags.

package driver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mk/internal/cache"
	"mk/internal/types"
)

// relFlagPkg is cBin's package whose C source lib/k.c has the manifest
// flags flags (an Mk list body) and the text c, with files added.
func relFlagPkg(flags, c string, files map[string]string) map[string]string {
	pkgFiles := cBin("relflag", "int k_fn(void);\n", c, cMain("", "        b := k.k_fn()\n", "{b}", "b: b"))
	pkgFiles["pkg.mk"] = strings.Replace(pkgFiles["pkg.mk"], `flags: []`, `flags: [`+flags+`]`, 1)
	for k, v := range files {
		pkgFiles[k] = v
	}
	return pkgFiles
}

// cobjSums is the number of C objects the cache at dir holds.
func cobjSums(t *testing.T, dir string) int {
	t.Helper()
	sums, err := filepath.Glob(filepath.Join(cache.DirPath(dir, string(cache.KindCObj)), "*", "*.sum"))
	if err != nil {
		t.Fatal(err)
	}
	return len(sums)
}

// buildRunCfgVerified builds cfg's package (every cache hit recomputed) and runs
// it on the host.
func buildRunCfgVerified(t *testing.T, cfg Config) string {
	t.Helper()
	cfg.Tools, cfg.CacheVerify = needTools(t), true
	s, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r, paths, err := s.Build(filepath.Join(t.TempDir(), "p"+exeSuffix(HostTarget())))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Report.Diags) > 0 || len(paths) != 1 {
		t.Fatalf("build: %d paths\n%s", len(paths), r.Report.Text(r.Sources))
	}
	out, errOut, code := runExe(t, HostTarget(), paths[0], "")
	if code != 0 {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	return out
}

const relFlagC = "#include \"kv.h\"\nint k_fn(void) { return KV; }\n"

// TestCObj_RelativeFlagPaths: inc/kv.h is reached only through a flag
// that names it relative to the package; the build prints its value, an
// edit of it rebuilds, and the object is in the cache unless its flags
// are ones the key does not model (a forced include).
func TestCObj_RelativeFlagPaths(t *testing.T) {
	needTools(t)
	base := t.TempDir()
	if out := buildRunCfgVerified(t, Config{Root: writeTree(t, relFlagPkg("", "int k_fn(void) { return 3; }\n", nil)), CacheDir: base}); out != "3\n" {
		t.Fatalf("flagless build printed %q", out)
	}
	cached := cobjSums(t, base)
	for _, tc := range []struct {
		name, flags, c string
		modelled       bool
	}{
		{"joined -I", `"-Iinc"`, relFlagC, true},
		{"separate -I", `"-I", "inc"`, relFlagC, true},
		{"dot -I", `"-I./inc"`, relFlagC, true},
		{"dotdot -I", `"-Ilib/../inc"`, relFlagC, true},
		{"iquote", `"-iquote", "inc"`, relFlagC, true},
		{"joined isystem", `"-isysteminc"`, relFlagC, true},
		{"idirafter", `"-idirafter", "inc"`, relFlagC, true},
		{"with a macro", `"-DUNUSED=1", "-Iinc"`, relFlagC, true},
		{"forced include", `"-include", "inc/kv.h"`, "int k_fn(void) { return KV; }\n", false},
		{"imacros", `"-imacros", "inc/kv.h"`, "int k_fn(void) { return KV; }\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeTree(t, relFlagPkg(tc.flags, tc.c, map[string]string{"inc/kv.h": "#define KV 3\n"}))
			cacheDir := t.TempDir()
			cfg := Config{Root: dir, CacheDir: cacheDir}
			if out := buildRunCfgVerified(t, cfg); out != "3\n" {
				t.Fatalf("first build printed %q, want 3", out)
			}
			want := cached
			if !tc.modelled {
				want--
			}
			if got := cobjSums(t, cacheDir); got != want {
				t.Errorf("%d C objects cached, want %d", got, want)
			}
			if out := buildRunCfgVerified(t, cfg); out != "3\n" {
				t.Errorf("warm build printed %q, want 3", out)
			}
			writeFileAt(t, dir, "inc/kv.h", "#define KV 5\n")
			if out := buildRunCfgVerified(t, cfg); out != "5\n" {
				t.Errorf("after editing inc/kv.h printed %q, want 5", out)
			}
			writeFileAt(t, dir, "inc/kv.h", "#define KV 3\n")
			if out := buildRunCfgVerified(t, cfg); out != "3\n" {
				t.Errorf("after restoring inc/kv.h printed %q, want 3", out)
			}
		})
	}
}

// TestCObj_RelativeFlagShadow: kv.h is found in the second relative -I
// directory; one added to the first shadows it, and the warm build
// recompiles.
func TestCObj_RelativeFlagShadow(t *testing.T) {
	needTools(t)
	dir := writeTree(t, relFlagPkg(`"-Ia/inc", "-I", "b/inc"`, relFlagC, map[string]string{"b/inc/kv.h": "#define KV 2\n", "a/inc/README": "empty\n"}))
	cfg := Config{Root: dir, CacheDir: t.TempDir()}
	if out := buildRunCfgVerified(t, cfg); out != "2\n" {
		t.Fatalf("first build printed %q, want 2", out)
	}
	writeFileAt(t, dir, "a/inc/kv.h", "#define KV 7\n")
	if out := buildRunCfgVerified(t, cfg); out != "7\n" {
		t.Errorf("after adding a/inc/kv.h printed %q, want 7", out)
	}
	if err := os.Remove(filepath.Join(dir, "a", "inc", "kv.h")); err != nil {
		t.Fatal(err)
	}
	if out := buildRunCfgVerified(t, cfg); out != "2\n" {
		t.Errorf("after removing a/inc/kv.h printed %q, want 2", out)
	}
}

// relFlagWorkspace is a workspace whose app depends on the path package h,
// whose C source c/h.c reaches h/inc/hv.h through -Iinc; app/inc/hv.h
// says another value, which a compile in the app's root would read.
func relFlagWorkspace() map[string]string {
	return map[string]string{
		"h/pkg.mk": "const Package = pkg.Package(\n    name: \"h\",\n    c_sources: [pkg.CSource(path: \"c/h.c\", flags: [\"-Iinc\"])],\n" +
			"    unsafe_modules: [\"src\"],\n)\n",
		"h/c/h.c":    "#include \"hv.h\"\nint h_c(void) { return HV; }\n",
		"h/inc/hv.h": "#define HV 7\n",
		"h/src/h.mk": "extern h_c(): i32\n\nexport H(): i32 {\n    var x: i32 = 0\n    unsafe \"h_c is plain C\" {\n        x = h_c()\n    }\n    return x\n}\n",
		"app/pkg.mk": "const Package = pkg.Package(\n    name: \"app\",\n    bins: [pkg.Bin(name: \"app\", root: \".\", subsystem: \"console\")],\n" +
			"    deps: [" + pathDep("h", "../h") + "],\n)\n",
		"app/inc/hv.h": "#define HV 1\n",
		"app/main.mk": "import h.src\n\nexport Main(sys: &System): WriteError!void {\n    var out := sys.Stdout()\n" +
			"    v := src.H()\n    try Print(mut out, \"{v}\\n\", (v: v))\n}\n",
	}
}

// TestCObj_RelativeFlagDep: a dependency's relative -I names a directory
// of the dependency, not of the package being built.
func TestCObj_RelativeFlagDep(t *testing.T) {
	needTools(t)
	ws := writeTree(t, relFlagWorkspace())
	cfg := Config{Root: filepath.Join(ws, "app"), CacheDir: t.TempDir()}
	if out := buildRunCfgVerified(t, cfg); out != "7\n" {
		t.Fatalf("first build printed %q, want 7", out)
	}
	writeFileAt(t, ws, "h/inc/hv.h", "#define HV 8\n")
	if out := buildRunCfgVerified(t, cfg); out != "8\n" {
		t.Errorf("after editing h/inc/hv.h printed %q, want 8", out)
	}
}

// TestCObj_RelativeFlagRelease: the same resolution under --release.
func TestCObj_RelativeFlagRelease(t *testing.T) {
	needTools(t)
	dir := writeTree(t, relFlagPkg(`"-Iinc"`, relFlagC, map[string]string{"inc/kv.h": "#define KV 4\n"}))
	if out := buildRunCfgVerified(t, Config{Root: dir, CacheDir: t.TempDir(), Profile: types.Release}); out != "4\n" {
		t.Errorf("release build printed %q, want 4", out)
	}
}

// TestCObj_RelativeFlagLinux: a build for x86_64-linux compiles the C
// source with its relative -I (built, not run).
func TestCObj_RelativeFlagLinux(t *testing.T) {
	tools := needTools(t)
	if miss := tools.Need(types.X86_64Linux.LLVMTriple); len(miss) > 0 {
		notRun(t, "the LLVM lacks %v for x86_64-linux", miss)
	}
	dir := writeTree(t, relFlagPkg(`"-Iinc"`, relFlagC, map[string]string{"inc/kv.h": "#define KV 4\n"}))
	s, err := NewSession(Config{Root: dir, Target: types.X86_64Linux, Tools: tools, CacheDir: t.TempDir(), CacheVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	r, paths, err := s.Build(filepath.Join(t.TempDir(), "p"))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Report.Diags) > 0 || len(paths) != 1 {
		t.Fatalf("build: %d paths\n%s", len(paths), r.Report.Text(r.Sources))
	}
}
