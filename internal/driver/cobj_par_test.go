// Why: a package's C objects compile on several workers; the result must
// not depend on how many: the same objects, in the same link order, under
// the same cache keys, and the same first failure.
// What: TestCObj_ParallelMatchesSerial (the shim, eight C sources and an
// assembly source, compiled cold and warm on one worker and on eight) and
// TestCObj_ParallelFirstError (two failing sources report the first in
// manifest order at any worker count).
// How: a package is built once to translate its C import; then the
// session's world compiles its C objects (world.cObjects) into fresh
// caches with its worker bound set to 1 and to 8, and the objects' names,
// bytes and keys are compared.

package driver

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"mk/internal/cache"
	"mk/internal/source"
)

// parCPkg is a package with a C import whose static inline function the
// program uses (so it has a shim), n C sources, each reaching inc/kv.h
// through a relative -I, and one assembly source.
func parCPkg(n int) map[string]string {
	var srcs []string
	files := map[string]string{}
	header := "static inline int k_inl(int x) { return x + 1; }\n"
	sum := ""
	for i := 0; i < n; i++ {
		is := strconv.Itoa(i)
		srcs = append(srcs, `pkg.CSource(path: "c/s`+is+`.c", flags: ["-DV`+is+`=`+is+`", "-Iinc"])`)
		files["c/s"+is+".c"] = "#include \"lib/k.h\"\n#include \"kv.h\"\nint k_f" + is + "(void) { return V" + is + " + k_inl(0) + KV; }\n"
		header += "int k_f" + is + "(void);\n"
		sum += " + k.k_f" + is + "()"
	}
	main := cMain("", "        b := k.k_inl(1)"+sum+" + asm_seven()\n", "{b}", "b: b")
	main = strings.Replace(main, "\nexport Main", "\nextern asm_seven(): i32\n\nexport Main", 1)
	pkg := cBin("par", header, "", main)
	pkg["pkg.mk"] = strings.Replace(pkg["pkg.mk"], "c_sources: [],", "c_sources: ["+strings.Join(srcs, ", ")+"],", 1)
	pkg["pkg.mk"] = strings.Replace(pkg["pkg.mk"], "asm_sources: [],", `asm_sources: [pkg.AsmSource(path: "lib/seven.s", target: "")],`, 1)
	pkg["inc/kv.h"] = "#define KV 0\n"
	pkg["lib/seven.s"] = "\t.text\n\t.globl asm_seven\nasm_seven:\n\tmovl $7, %eax\n\tret\n"
	for k, v := range files {
		pkg[k] = v
	}
	return pkg
}

// cObjRun is one compile of a package's C objects.
type cObjRun struct {
	names []string // the objects' paths under the work directory
	bytes [][]byte
	keys  []source.Hash
	// compiled is the number of dependency files the run wrote: one per
	// C object Clang compiled, none for a cache hit.
	compiled int
}

// compileCObjs compiles s's C objects into a new work directory with the
// store at cacheDir and at most jobs workers.
func compileCObjs(t *testing.T, s *Session, cacheDir string, jobs int) cObjRun {
	t.Helper()
	st, err := cache.Open(cacheDir, cache.Options{})
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	s.w.sem = make(chan struct{}, jobs)
	objs, keys, ds := s.w.cObjects(context.Background(), needTools(t), st, s.w.cfg.Target.LLVMTriple, false, work, nil)
	if len(ds) > 0 {
		t.Fatalf("cObjects at %d jobs: %s", jobs, ds[0].Message)
	}
	var r cObjRun
	for _, o := range objs {
		rel, err := filepath.Rel(work, o)
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(o)
		if err != nil {
			t.Fatal(err)
		}
		r.names, r.bytes = append(r.names, filepath.ToSlash(rel)), append(r.bytes, b)
	}
	r.keys = keys
	deps, err := filepath.Glob(filepath.Join(work, "*", "*.d"))
	if err != nil {
		t.Fatal(err)
	}
	r.compiled = len(deps)
	return r
}

// sameRun reports how b differs from a, "" when it does not.
func sameRun(a, b cObjRun) string {
	switch {
	case !slices.Equal(a.names, b.names):
		return "objects " + strings.Join(b.names, " ") + ", want " + strings.Join(a.names, " ")
	case !slices.Equal(a.keys, b.keys):
		return "different keys"
	}
	for i := range a.bytes {
		if string(a.bytes[i]) != string(b.bytes[i]) {
			return "object " + a.names[i] + " differs"
		}
	}
	return ""
}

// TestCObj_ParallelMatchesSerial: the C objects compiled on eight
// workers are those compiled on one, cold and warm, and their keys are
// the dependency keys of cacheable objects, not their bytes'.
func TestCObj_ParallelMatchesSerial(t *testing.T) {
	needTools(t)
	const n = 8
	dir := writeTree(t, parCPkg(n))
	cfg := Config{Root: dir, Tools: needTools(t), CacheDir: t.TempDir(), Jobs: 1}
	s, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r, paths, err := s.Build(filepath.Join(t.TempDir(), "p"+exeSuffix(HostTarget())))
	if err != nil || len(r.Report.Diags) > 0 || len(paths) != 1 {
		t.Fatalf("build at 1 job: %v\n%s", err, r.Report.Text(r.Sources))
	}
	// 2 + (0+1) + ... + (7+1) + 7
	want := strconv.Itoa(2+n*(n-1)/2+n+7) + "\n"
	if out, errOut, code := runExe(t, HostTarget(), paths[0], ""); code != 0 || out != want {
		t.Fatalf("run at 1 job: exit %d, %q %q, want %q", code, out, errOut, want)
	}
	// One cache directory, emptied for each cold run: std.libc's headers
	// are written inside it, and their paths are in the keys.
	cacheDir := filepath.Join(t.TempDir(), "cache")
	serial := compileCObjs(t, s, cacheDir, 1)
	if serial.compiled != n+1 {
		t.Errorf("the cold run compiled %d C objects, want %d", serial.compiled, n+1)
	}
	if len(serial.names) != n+2 {
		t.Fatalf("%d objects %q, want the shim, %d C sources and an assembly source", len(serial.names), serial.names, n)
	}
	// Every object but the assembly source's is cached by its dependencies.
	for i, k := range serial.keys[:n+1] {
		if k == source.HashBytes("mk.driver.cobj.bytes.v1", serial.bytes[i]) {
			t.Errorf("object %s is keyed by its bytes", serial.names[i])
		}
	}
	for _, step := range []struct {
		name string
		cold bool
		jobs int
	}{{"parallel cold", true, n}, {"parallel warm", false, n}, {"serial warm", false, 1}, {"two workers cold", true, 2}, {"two workers warm", false, 2}} {
		if step.cold {
			if err := os.RemoveAll(cacheDir); err != nil {
				t.Fatal(err)
			}
		}
		run := compileCObjs(t, s, cacheDir, step.jobs)
		if d := sameRun(serial, run); d != "" {
			t.Errorf("%s: %s", step.name, d)
		}
		// A warm run compiles nothing: every C object is a hit.
		if want := map[bool]int{true: n + 1, false: 0}[step.cold]; run.compiled != want {
			t.Errorf("%s compiled %d C objects, want %d", step.name, run.compiled, want)
		}
	}
	// A whole build on eight workers prints the same.
	cfg.Jobs, cfg.CacheDir = n, t.TempDir()
	if out := buildRunCfgVerified(t, cfg); out != want {
		t.Errorf("build at %d jobs printed %q, want %q", n, out, want)
	}
}

// TestCObj_ParallelFirstError: c/a.c and c/b.c both fail; the build
// names a.c, the first the manifest lists, whatever the worker count.
func TestCObj_ParallelFirstError(t *testing.T) {
	needTools(t)
	files := cBin("perr", "int k_fn(void);\n", "", cMain("", "        b := k.k_fn()\n", "{b}", "b: b"))
	var srcs []string
	for _, name := range []string{"ok0", "a", "ok1", "b", "ok2"} {
		srcs = append(srcs, `pkg.CSource(path: "c/`+name+`.c", flags: [])`)
		files["c/"+name+".c"] = "int " + name + "_fn(void) { return 0; }\n"
	}
	files["c/a.c"] = "#error first broken source\n"
	files["c/b.c"] = "#error second broken source\n"
	files["pkg.mk"] = strings.Replace(files["pkg.mk"], "c_sources: [],", "c_sources: ["+strings.Join(srcs, ", ")+"],", 1)
	dir := writeTree(t, files)
	for _, jobs := range []int{1, 2, 8} {
		s, err := NewSession(Config{Root: dir, Tools: needTools(t), CacheDir: t.TempDir(), Jobs: jobs})
		if err != nil {
			t.Fatal(err)
		}
		r, _, err := s.Build(filepath.Join(t.TempDir(), "p"+exeSuffix(HostTarget())))
		if err != nil {
			t.Fatal(err)
		}
		text := r.Report.Text(r.Sources)
		if len(r.Report.Diags) != 1 || !strings.Contains(text, "a.c did not compile") || strings.Contains(text, "second broken") {
			t.Errorf("%d jobs: %d diagnostics\n%s", jobs, len(r.Report.Diags), text)
		}
	}
}
