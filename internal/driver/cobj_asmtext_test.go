// Why: a C unit's inline assembly may read files of its own (.incbin,
// .include), which the integrated assembler opens and no -MD list names;
// a warm build must not link an object assembled from an older one.
// What: TestCObj_InlineAsmFileEdited (an edit of a file that a C source's,
// a header's or a C import header's inline assembly reads rebuilds the
// object, however the directive reaches the unit) and
// TestCObj_PlainUnitsCached (units with no such directive, std.libc and
// resource headers included, are still stored).
// How: packages built and run against one cache under Config.CacheVerify,
// the read file edited and then restored between the builds.

package driver

import (
	"path/filepath"
	"strings"
	"testing"

	"mk/internal/cache"
)

// blobAsm is a file-scope asm statement that defines k_blob_v in .data
// from the directive dir, a C expression of string literals.
func blobAsm(dir string) string {
	return `__asm__(".data\n.globl k_blob_v\nk_blob_v:\n" ` + dir + ` "\n.text\n");` + "\n"
}

// blobFn declares k_blob_v under its assembler name on every object format
// and returns its first byte from k_fn (static inline in a header).
func blobFn(static bool) string {
	s := "extern const unsigned char k_blob_v[] __asm__(\"k_blob_v\");\n"
	if static {
		return s + "static inline int k_fn(void) { return k_blob_v[0]; }\n"
	}
	return s + "int k_fn(void) { return k_blob_v[0]; }\n"
}

// TestCObj_InlineAsmFileEdited: k_fn returns the first byte of k_blob_v,
// which inline assembly places from lib/val.bin (.incbin) or lib/val.inc
// (.include of a .byte line); an edit of that file changes what the warm
// build prints, and restoring it prints the first value again.
func TestCObj_InlineAsmFileEdited(t *testing.T) {
	needTools(t)
	bin := [2]string{"\x07", "\x09"}
	inc := [2]string{".byte 7\n", ".byte 9\n"}
	for _, tc := range []struct {
		name   string
		header string            // lib/k.h, the C import's header
		c      string            // lib/k.c; "" for none
		flags  string            // the C source's flags in the manifest
		extra  map[string]string // other files of the package
		file   string            // the file the assembly reads
		vals   [2]string         // its text before and after the edit
	}{
		{name: "incbin in the C source", header: "int k_fn(void);\n", c: blobFn(false) + blobAsm(`".incbin \"lib/val.bin\""`),
			file: "lib/val.bin", vals: bin},
		{name: "include in the C source", header: "int k_fn(void);\n", c: blobFn(false) + blobAsm(`".include \"lib/val.inc\""`),
			file: "lib/val.inc", vals: inc},
		// Adjacent literals join, and the assembler folds a directive's case.
		{name: "split and cased directive", header: "int k_fn(void);\n", c: blobFn(false) + blobAsm(`".INC" "Bin \"lib/val.bin\""`),
			file: "lib/val.bin", vals: bin},
		// The directive is in a header the C source includes; the source
		// names only the file.
		{name: "directive in an included header", header: "int k_fn(void);\n",
			c:     "#include \"blob.h\"\n" + blobFn(false) + "K_BLOB(\"lib/val.bin\");\n",
			extra: map[string]string{"lib/blob.h": "#define K_BLOB(f) " + strings.TrimSuffix(strings.TrimSuffix(blobAsm(`".incbin \"" f "\""`), "\n"), ";") + "\n"},
			file:  "lib/val.bin", vals: bin},
		// The directive is the value of a macro the C source's flags define.
		{name: "directive in a flag's macro", header: "int k_fn(void);\n",
			c:     "#define K_STR(x) #x\n#define K_XSTR(x) K_STR(x)\n" + blobFn(false) + blobAsm(`K_XSTR(K_DIRECTIVE) " \"lib/val.bin\""`),
			flags: `"-DK_DIRECTIVE=.incbin"`, file: "lib/val.bin", vals: bin},
		// The C import's header holds the assembly, which reaches the shim
		// that wraps the static inline k_fn.
		{name: "incbin in the C import header", header: blobFn(true) + blobAsm(`".incbin \"lib/val.bin\""`),
			file: "lib/val.bin", vals: bin},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := cBin("incb", tc.header, tc.c, cMain("", "        b := k.k_fn()\n", "{b}", "b: b"))
			if tc.flags != "" {
				files["pkg.mk"] = strings.Replace(files["pkg.mk"], `flags: []`, `flags: [`+tc.flags+`]`, 1)
			}
			for k, v := range tc.extra {
				files[k] = v
			}
			files[tc.file] = tc.vals[0]
			dir := writeTree(t, files)
			cache := t.TempDir()
			if out := buildRunVerified(t, dir, cache); out != "7\n" {
				t.Fatalf("first build printed %q, want 7", out)
			}
			writeFileAt(t, dir, tc.file, tc.vals[1])
			if out := buildRunVerified(t, dir, cache); out != "9\n" {
				t.Errorf("after editing %s printed %q, want 9", tc.file, out)
			}
			writeFileAt(t, dir, tc.file, tc.vals[0])
			if out := buildRunVerified(t, dir, cache); out != "7\n" {
				t.Errorf("after restoring %s printed %q, want 7", tc.file, out)
			}
		})
	}
}

// TestCObj_PlainUnitsCached: a shim and a C source whose texts (std.libc's
// and the resource directory's headers among them) spell no assembler file
// directive are both stored in KindCObj.
func TestCObj_PlainUnitsCached(t *testing.T) {
	needTools(t)
	files := cBin("plainc", "#include <stdint.h>\nstatic inline int k_inl(void) { return 3; }\nint k_fn(void);\n",
		"#include <stdint.h>\n#include <string.h>\n#include \"k.h\"\nint k_fn(void) { return (int)strlen(\"four\") + (int)sizeof(uint8_t) - 1; }\n",
		cMain("", "        a := k.k_inl()\n        b := k.k_fn()\n", "{a} {b}", "a: a, b: b"))
	dir, cacheDir := writeTree(t, files), t.TempDir()
	if out := buildRunVerified(t, dir, cacheDir); out != "3 4\n" {
		t.Fatalf("build printed %q, want 3 4", out)
	}
	sums, err := filepath.Glob(filepath.Join(cache.DirPath(cacheDir, string(cache.KindCObj)), "*", "*.sum"))
	if err != nil {
		t.Fatal(err)
	}
	if len(sums) != 2 {
		t.Errorf("%d C objects stored, want 2 (the shim and lib/k.c)", len(sums))
	}
	if out := buildRunVerified(t, dir, cacheDir); out != "3 4\n" {
		t.Errorf("warm build printed %q, want 3 4", out)
	}
}
