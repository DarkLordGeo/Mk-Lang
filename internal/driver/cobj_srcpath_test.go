// Why: a C object depends on where its source is, not only on its bytes
// (a quoted include searches beside it first, __FILE__ spells its path),
// and an assembly source's .include and .incbin files are inputs that no
// dependency file lists; either way a warm build must not link an object
// compiled from other inputs.
// What: TestCObj_SourceMoved (a manifest that names the same bytes in
// another directory recompiles them) and TestCObj_AsmIncludeEdited (an
// edit of a file a .s or .S source's .include or .incbin reads, or a .S
// source's #include, rebuilds), both with every cache verified.
// How: packages built and run twice against one cache under
// Config.CacheVerify, the manifest or an included file edited between the
// builds.

package driver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// buildRunVerified builds the package at dir for the host with cache, every
// cache hit recomputed (MK_CACHE_VERIFY=1), and runs it.
func buildRunVerified(t *testing.T, dir, cache string) string {
	t.Helper()
	s, err := NewSession(Config{Root: dir, Tools: needTools(t), CacheDir: cache, CacheVerify: true})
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

// writeFileAt writes text to dir/rel.
func writeFileAt(t *testing.T, dir, rel, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(rel)), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestCObj_SourceMoved: the manifest's C source moves from srcold/k.c to
// srcnew/k.c, whose bytes are the same; the warm build compiles the new
// path and prints what a fresh build would.
func TestCObj_SourceMoved(t *testing.T) {
	needTools(t)
	for _, tc := range []struct {
		name  string
		c     string            // both copies of k.c
		extra map[string]string // other files of the package
		path  string            // the C source's path in the manifest after the move
	}{
		// "v.h" is found beside the includer, a different file in each directory.
		{name: "header beside", c: "#include \"v.h\"\nint k_fn(void) { return V; }\n",
			extra: map[string]string{"srcold/v.h": "#define V 1\n", "srcnew/v.h": "#define V 2\n"}, path: "srcnew/k.c"},
		// __FILE__ is the path the compile was given.
		{name: "file macro", c: "int k_fn(void) {\n    const char *f = __FILE__;\n    for (int i = 0; f[i] != 0; i++) {\n" +
			"        if (f[i] == 's' && f[i+1] == 'r' && f[i+2] == 'c' && f[i+3] == 'n' && f[i+4] == 'e' && f[i+5] == 'w') { return 2; }\n" +
			"    }\n    return 1;\n}\n", path: "srcnew/k.c"},
		// The same file named by another spelling of its directory.
		{name: "spelled through dotdot", c: "#include \"v.h\"\nint k_fn(void) { return V; }\n",
			extra: map[string]string{"srcold/v.h": "#define V 1\n", "srcnew/v.h": "#define V 2\n"}, path: "srcold/../srcnew/k.c"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := cBin("moved", "int k_fn(void);\n", "", cMain("", "        b := k.k_fn()\n", "{b}", "b: b"))
			files["pkg.mk"] = strings.Replace(files["pkg.mk"], "c_sources: [],", `c_sources: [pkg.CSource(path: "srcold/k.c", flags: [])],`, 1)
			files["srcold/k.c"] = tc.c
			files["srcnew/k.c"] = tc.c
			for k, v := range tc.extra {
				files[k] = v
			}
			dir := writeTree(t, files)
			cache := t.TempDir()
			if out := buildRunVerified(t, dir, cache); out != "1\n" {
				t.Fatalf("first build printed %q, want 1", out)
			}
			writeFileAt(t, dir, "pkg.mk", strings.Replace(files["pkg.mk"], `"srcold/k.c"`, `"`+tc.path+`"`, 1))
			if out := buildRunVerified(t, dir, cache); out != "2\n" {
				t.Errorf("after moving the C source to %s printed %q, want 2", tc.path, out)
			}
			// Back where it was: the old object is right again.
			writeFileAt(t, dir, "pkg.mk", files["pkg.mk"])
			if out := buildRunVerified(t, dir, cache); out != "1\n" {
				t.Errorf("after moving the C source back printed %q, want 1", out)
			}
		})
	}
}

// TestCObj_AsmIncludeEdited: the assembly source lib/seven.<ext> takes its
// return value from lib/val.inc (an assembler .include, the integrated
// assembler's -I search) or lib/val.bin (.incbin); an edit of that file
// changes what the warm build prints.
func TestCObj_AsmIncludeEdited(t *testing.T) {
	needTools(t)
	const head = "\t.text\n\t.globl asm_seven\nasm_seven:\n"
	for _, tc := range []struct {
		name, file, src, inc, before, after string
	}{
		{name: ".s include", file: "lib/seven.s", src: head + "\t.include \"lib/val.inc\"\n\tret\n",
			inc: "lib/val.inc", before: "\tmovl $7, %eax\n", after: "\tmovl $9, %eax\n"},
		{name: ".S include", file: "lib/seven.S", src: head + "\t.include \"lib/val.inc\"\n\tret\n",
			inc: "lib/val.inc", before: "\tmovl $7, %eax\n", after: "\tmovl $9, %eax\n"},
		// .incbin places the byte after the code; movzbl reads it.
		{name: ".s incbin", file: "lib/seven.s", src: head + "\tmovzbl val(%rip), %eax\n\tret\nval:\n\t.incbin \"lib/val.bin\"\n",
			inc: "lib/val.bin", before: "\x07", after: "\x09"},
		// The preprocessor's own include, which the dependency file lists.
		{name: ".S cpp include", file: "lib/seven.S", src: "#include \"lib/val.h\"\n" + head + "\tmovl $VAL, %eax\n\tret\n",
			inc: "lib/val.h", before: "#define VAL 7\n", after: "#define VAL 9\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{
				"pkg.mk": manifest(map[string]string{"name": `"asminc"`, "bins": `[pkg.Bin(name: "asminc", root: "app", link_script: "", cpu: "", subsystem: "console")]`,
					"asm_sources": `[pkg.AsmSource(path: "` + tc.file + `", target: "")]`, "unsafe_modules": `["app"]`}),
				"app/main.mk": "extern asm_seven(): i32\n\nexport Main(sys: &System): WriteError!void {\n    var out := sys.Stdout()\n" +
					"    unsafe \"asm_seven is plain C\" {\n        k := asm_seven()\n        try Print(mut out, \"{k}\\n\", (k: k))\n    }\n}\n",
			}
			files[tc.file] = tc.src
			files[tc.inc] = tc.before
			dir := writeTree(t, files)
			cache := t.TempDir()
			if out := buildRunVerified(t, dir, cache); out != "7\n" {
				t.Fatalf("first build printed %q, want 7", out)
			}
			writeFileAt(t, dir, tc.inc, tc.after)
			if out := buildRunVerified(t, dir, cache); out != "9\n" {
				t.Errorf("after editing %s printed %q, want 9", tc.inc, out)
			}
			writeFileAt(t, dir, tc.inc, tc.before)
			if out := buildRunVerified(t, dir, cache); out != "7\n" {
				t.Errorf("after restoring %s printed %q, want 7", tc.inc, out)
			}
		})
	}
}
