// Why: a package's C sources compile in the package root, where a flag
// such as -save-temps writes files named after the source's base name
// (x.i, x.bc, x.s); two compiles of c/a/x.c and c/b/x.c in that directory
// at once would read each other's files. Plain flags that write a side
// file (-ftime-trace, -fstack-usage, -ftest-coverage, -gsplit-dwarf) name
// it after the object, and must stay out of the package.
// What: TestCObj_CwdWritingFlagsSameBaseName (six x.c with -save-temps,
// built on eight workers, round after round), its dependency form
// TestCObj_CwdWritingFlagsDep, TestCObj_CwdWritingFlagsInterleaved (plain
// and -save-temps sources mixed: the same objects, bytes and keys on one
// worker and on eight), TestCObj_CwdWritingFlagsFirstError (the first
// failure in manifest order, either kind first) and
// TestCObj_PlainSideFilesStayOut (the side files of plain flags never land
// in the package).
// How: packages written to temp directories and built with Config.Jobs
// above one; every file under the package root is listed before and after
// each build.

package driver

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// sameBaseSrc is one C source c/<dir>/x.c, whose function <dir>_fn
// returns val, compiled with flags (an Mk list body).
type sameBaseSrc struct {
	dir, flags string
	val        int
}

// sameBasePkg is cBin's package with srcs as its C sources; the program
// prints each source's value, in order.
func sameBasePkg(name string, srcs []sameBaseSrc) (map[string]string, string) {
	var header, stmts, format, record, want []string
	var list []string
	files := map[string]string{}
	for i, s := range srcs {
		v := "v" + strconv.Itoa(i)
		header = append(header, "int "+s.dir+"_fn(void);\n")
		stmts = append(stmts, "        "+v+" := k."+s.dir+"_fn()\n")
		format, record = append(format, "{"+v+"}"), append(record, v+": "+v)
		want = append(want, strconv.Itoa(s.val))
		list = append(list, `pkg.CSource(path: "c/`+s.dir+`/x.c", flags: [`+s.flags+`])`)
		files["c/"+s.dir+"/x.c"] = "int " + s.dir + "_fn(void) { return " + strconv.Itoa(s.val) + "; }\n"
	}
	pkg := cBin(name, strings.Join(header, ""), "", cMain("", strings.Join(stmts, ""), strings.Join(format, " "), strings.Join(record, ", ")))
	pkg["pkg.mk"] = strings.Replace(pkg["pkg.mk"], "c_sources: [],", "c_sources: ["+strings.Join(list, ", ")+"],", 1)
	for k, v := range files {
		pkg[k] = v
	}
	return pkg, strings.Join(want, " ") + "\n"
}

// treeFiles lists every file under dir, slash-separated and sorted.
func treeFiles(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		out = append(out, filepath.ToSlash(rel))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

// checkAdded fails unless the files under dir are before's and, beside
// them, the C imports' bindings the build writes under gen/ and names in
// the package root that allowed holds.
func checkAdded(t *testing.T, what, dir string, before []string, allowed ...string) {
	t.Helper()
	for _, f := range treeFiles(t, dir) {
		if !slices.Contains(before, f) && !slices.Contains(allowed, f) && !strings.HasPrefix(f, "gen/") {
			t.Errorf("%s: the build left %s in the package", what, f)
		}
	}
}

// saveTemps are the files -save-temps writes for a source x.c.
var saveTemps = []string{"x.i", "x.bc", "x.s"}

// checkSaveTemps fails unless the package root dir holds saveTemps.
func checkSaveTemps(t *testing.T, what, dir string) {
	t.Helper()
	for _, f := range saveTemps {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("%s: no %s in the package root: %v", what, f, err)
		}
	}
}

// TestCObj_CwdWritingFlagsSameBaseName: six sources named x.c, each
// compiled with -save-temps, which writes x.i, x.bc and x.s in the working
// directory. Built on eight workers, every round links each source's own
// object; the temporaries are in the package root, as a C build run from
// the root leaves them, and nowhere else in the package.
func TestCObj_CwdWritingFlagsSameBaseName(t *testing.T) {
	needTools(t)
	var srcs []sameBaseSrc
	for i, d := range []string{"a", "b", "c", "d", "e", "f"} {
		srcs = append(srcs, sameBaseSrc{d, `"-save-temps"`, 11 * (i + 1)})
	}
	files, want := sameBasePkg("st", srcs)
	dir := writeTree(t, files)
	before := treeFiles(t, dir)
	for round := 0; round < 4; round++ {
		if out := buildRunCfgVerified(t, Config{Root: dir, CacheDir: t.TempDir(), Jobs: 8}); out != want {
			t.Errorf("round %d printed %q, want %q", round, out, want)
		}
		checkAdded(t, "round "+strconv.Itoa(round), dir, before, saveTemps...)
		checkSaveTemps(t, "round "+strconv.Itoa(round), dir)
	}
}

// TestCObj_CwdWritingFlagsDep: the same sources in a dependency compile in
// the dependency's root, one at a time, and nothing lands in the root of
// the package being built.
func TestCObj_CwdWritingFlagsDep(t *testing.T) {
	needTools(t)
	dirs := []string{"a", "b", "c", "d", "e", "f"}
	var list, externs, sum []string
	ws := map[string]string{}
	for i, d := range dirs {
		list = append(list, `pkg.CSource(path: "c/`+d+`/x.c", flags: ["-save-temps"])`)
		ws["h/c/"+d+"/x.c"] = "int " + d + "_fn(void) { return " + strconv.Itoa(i+1) + "; }\n"
		externs = append(externs, "extern "+d+"_fn(): i32\n")
		sum = append(sum, d+"_fn() * "+strconv.Itoa(1<<(4*i)))
	}
	ws["h/pkg.mk"] = "const Package = pkg.Package(\n    name: \"h\",\n    c_sources: [" + strings.Join(list, ", ") + "],\n" +
		"    unsafe_modules: [\"src\"],\n)\n"
	ws["h/src/h.mk"] = strings.Join(externs, "") + "\nexport H(): i32 {\n    var x: i32 = 0\n    unsafe \"the functions are plain C\" {\n" +
		"        x = " + strings.Join(sum, " + ") + "\n    }\n    return x\n}\n"
	ws["app/pkg.mk"] = "const Package = pkg.Package(\n    name: \"app\",\n    bins: [pkg.Bin(name: \"app\", root: \".\", subsystem: \"console\")],\n" +
		"    deps: [" + pathDep("h", "../h") + "],\n)\n"
	ws["app/main.mk"] = "import h.src\n\nexport Main(sys: &System): WriteError!void {\n    var out := sys.Stdout()\n" +
		"    v := src.H()\n    try Print(mut out, \"{v}\\n\", (v: v))\n}\n"
	root := writeTree(t, ws)
	app, h := filepath.Join(root, "app"), filepath.Join(root, "h")
	appBefore, hBefore := treeFiles(t, app), treeFiles(t, h)
	want := strconv.Itoa(0x654321) + "\n"
	for round := 0; round < 4; round++ {
		if out := buildRunCfgVerified(t, Config{Root: app, CacheDir: t.TempDir(), Jobs: 8}); out != want {
			t.Errorf("round %d printed %q, want %q", round, out, want)
		}
		checkAdded(t, "round "+strconv.Itoa(round)+" (app)", app, appBefore)
		checkAdded(t, "round "+strconv.Itoa(round)+" (h)", h, hBefore, saveTemps...)
		checkSaveTemps(t, "round "+strconv.Itoa(round)+" (h)", h)
	}
}

// TestCObj_CwdWritingFlagsInterleaved: plain sources and -save-temps
// sources, all named x.c, alternate in the manifest. The objects, their
// bytes and their keys are the same on one worker and on eight, cold and
// warm; the plain sources are cached by their dependencies, the others by
// their bytes.
func TestCObj_CwdWritingFlagsInterleaved(t *testing.T) {
	needTools(t)
	var srcs []sameBaseSrc
	for i, d := range []string{"p0", "a", "p1", "b", "p2", "c", "p3", "d"} {
		flags := `"-DUNUSED=` + strconv.Itoa(i) + `"`
		if !strings.HasPrefix(d, "p") {
			flags = `"-save-temps"`
		}
		srcs = append(srcs, sameBaseSrc{d, flags, i + 1})
	}
	files, want := sameBasePkg("il", srcs)
	dir := writeTree(t, files)
	cfg := Config{Root: dir, Tools: needTools(t), CacheDir: t.TempDir(), Jobs: 1}
	s, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r, paths, err := s.Build(filepath.Join(t.TempDir(), "p"+exeSuffix(HostTarget())))
	if err != nil || len(r.Report.Diags) > 0 || len(paths) != 1 {
		t.Fatalf("build at 1 job: %v\n%s", err, r.Report.Text(r.Sources))
	}
	cacheDir := filepath.Join(t.TempDir(), "cache")
	serial := compileCObjs(t, s, cacheDir, 1)
	if len(serial.names) != len(srcs) {
		t.Fatalf("%d objects %q, want %d", len(serial.names), serial.names, len(srcs))
	}
	if serial.compiled != len(srcs) {
		t.Errorf("the cold run compiled %d C objects, want %d", serial.compiled, len(srcs))
	}
	for round := 0; round < 3; round++ {
		if err := os.RemoveAll(cacheDir); err != nil {
			t.Fatal(err)
		}
		for _, warm := range []bool{false, true} {
			run := compileCObjs(t, s, cacheDir, 8)
			if d := sameRun(serial, run); d != "" {
				t.Errorf("round %d (warm %v) on eight workers: %s", round, warm, d)
			}
			// A warm run compiles the -save-temps sources again: their
			// objects are not cached.
			if want := map[bool]int{false: len(srcs), true: len(srcs) / 2}[warm]; run.compiled != want {
				t.Errorf("round %d (warm %v) compiled %d C objects, want %d", round, warm, run.compiled, want)
			}
		}
	}
	cfg.Jobs, cfg.CacheDir = 8, t.TempDir()
	if out := buildRunCfgVerified(t, cfg); out != want {
		t.Errorf("build at 8 jobs printed %q, want %q", out, want)
	}
}

// TestCObj_CwdWritingFlagsFirstError: a failing -save-temps source and a
// failing plain source; the build names the one the manifest lists first,
// whichever kind it is, at any worker count.
func TestCObj_CwdWritingFlagsFirstError(t *testing.T) {
	needTools(t)
	for _, order := range [][2]string{{`"-save-temps"`, `"-DUNUSED=1"`}, {`"-DUNUSED=1"`, `"-save-temps"`}} {
		files := cBin("fe", "int k_fn(void);\n", "", cMain("", "        b := k.k_fn()\n", "{b}", "b: b"))
		var list []string
		for i, name := range []string{"ok0", "a", "ok1", "b", "ok2"} {
			flags := `"-save-temps"`
			switch name {
			case "a":
				flags = order[0]
			case "b":
				flags = order[1]
			}
			list = append(list, `pkg.CSource(path: "c/`+name+`/x.c", flags: [`+flags+`])`)
			files["c/"+name+"/x.c"] = "int " + name + "_fn" + strconv.Itoa(i) + "(void) { return 0; }\n"
		}
		files["c/a/x.c"] = "#error first broken source\n"
		files["c/b/x.c"] = "#error second broken source\n"
		files["pkg.mk"] = strings.Replace(files["pkg.mk"], "c_sources: [],", "c_sources: ["+strings.Join(list, ", ")+"],", 1)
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
			if len(r.Report.Diags) != 1 || !strings.Contains(text, "first broken") || strings.Contains(text, "second broken") {
				t.Errorf("a %s, b %s, %d jobs: %d diagnostics\n%s", order[0], order[1], jobs, len(r.Report.Diags), text)
			}
		}
	}
}

// TestCObj_PlainSideFilesStayOut: plain flags whose compile writes a side
// file name it after the object, in the build's own directory: six x.c
// built with them on eight workers leave the package as it was, link
// each source's own object, and every hit equals a fresh compile. They
// are cached by their dependencies, but with -gsplit-dwarf, whose object
// names its .dwo by its path in the build's work directory.
func TestCObj_PlainSideFilesStayOut(t *testing.T) {
	needTools(t)
	var bare []sameBaseSrc
	for i, d := range []string{"a", "b", "c", "d", "e", "f"} {
		bare = append(bare, sameBaseSrc{d, "", 7 * (i + 1)})
	}
	// The same package without flags, for the number of objects cached.
	plain, want := sameBasePkg("sf", bare)
	base := t.TempDir()
	if out := buildRunCfgVerified(t, Config{Root: writeTree(t, plain), CacheDir: base}); out != want {
		t.Fatalf("the package without flags printed %q, want %q", out, want)
	}
	bareGot := cobjSums(t, base)
	for _, tc := range []struct {
		flags  string
		cached int
	}{
		{`"-g", "-ftime-trace", "-fstack-usage", "-ftest-coverage"`, len(bare)},
		{`"-g", "-gsplit-dwarf", "-ftime-trace", "-fstack-usage", "-ftest-coverage"`, 0},
	} {
		var srcs []sameBaseSrc
		for _, s := range bare {
			srcs = append(srcs, sameBaseSrc{s.dir, tc.flags, s.val})
		}
		files, _ := sameBasePkg("sf", srcs)
		dir := writeTree(t, files)
		before := treeFiles(t, dir)
		cacheDir := t.TempDir()
		for round := 0; round < 3; round++ {
			if out := buildRunCfgVerified(t, Config{Root: dir, CacheDir: cacheDir, Jobs: 8}); out != want {
				t.Errorf("%s, round %d printed %q, want %q", tc.flags, round, out, want)
			}
			checkAdded(t, tc.flags+", round "+strconv.Itoa(round), dir, before)
		}
		if got := cobjSums(t, cacheDir); got != bareGot-len(bare)+tc.cached {
			t.Errorf("%s: %d C objects cached, want %d", tc.flags, got, bareGot-len(bare)+tc.cached)
		}
	}
}
