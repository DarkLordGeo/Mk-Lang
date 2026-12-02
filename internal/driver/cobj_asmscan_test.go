// Why: the scanner decides which C units stay out of KindCObj; a spelling
// it misses relinks a stale object, one it finds wrongly only uncaches.
// What: TestCObjAsmFileText (the spellings asmFileText finds and texts it
// leaves alone) and TestCObjAsmFree (a unit's source, command line and
// dependencies, an unreadable dependency included).
// How: the functions called directly on literal texts and on files
// written to a temporary directory.

package driver

import (
	"os"
	"path/filepath"
	"testing"

	"mk/internal/cimport"
)

// TestCObjAsmFileText: the spellings of a file-reading assembler directive
// that the scanner finds, and texts it leaves alone.
func TestCObjAsmFileText(t *testing.T) {
	t.Parallel()
	for _, s := range []string{
		`__asm__(".incbin \"a.bin\"");`,
		`__asm__(".include \"a.inc\"");`,
		`__asm__(".INCBIN \"a.bin\"");`,
		`__asm__(".InClUdE \"a.inc\"");`,
		`__asm__(".inc" "bin \"a.bin\"");`,
		"__asm__(\".inc\"\n    \"lude \\\"a.inc\\\"\");",
		"__asm__(\".\" \"incbin a\");",
		"__asm__(\".\"\t\"\" \"incbin a\");",
		"__asm__(\".inc\\\nbin \\\"a.bin\\\"\");",
		"__asm__(\".inc\\\r\nlude \\\"a.inc\\\"\");",
		"#define D .incbin\n",
		"-DK=.incbin",
	} {
		if !asmFileText(s) {
			t.Errorf("%q: no directive found", s)
		}
	}
	for _, s := range []string{
		"#include \"k.h\"\n#  include <string.h>\n",
		"/* Include this header once. */\n",
		"#if __has_include(<x.h>)\n#include_next <y.h>\n#endif\n",
		`__asm__("pause"); const char *s = "inc" "bin";`,
		"-DK=1",
		"",
	} {
		if asmFileText(s) {
			t.Errorf("%q: directive found", s)
		}
	}
}

// TestCObjAsmFree: a directive in the source, an argument or a dependency
// keeps the unit out of the cache, and so does a dependency that cannot be
// read.
func TestCObjAsmFree(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name, text string) cimport.Dep {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return cimport.Dep{Path: p}
	}
	plain, asm := write("plain.h", "#include <stdint.h>\nint f(void);\n"), write("asm.h", "#define B(f) __asm__(\".incbin \\\"\" f \"\\\"\")\n")
	if !cobjAsmFree([]byte("int f(void) { return 1; }\n"), []string{"-c", "-DX=1", "-O2"}) {
		t.Error("a plain source and command line are not free")
	}
	if cobjAsmFree([]byte(`__asm__(".include \"a.inc\"");`), nil) {
		t.Error("a source with .include is free")
	}
	if cobjAsmFree([]byte("int f(void);\n"), []string{"-c", "-DK=.incbin"}) {
		t.Error("a command line defining .incbin is free")
	}
	if !cobjDepsAsmFree([]cimport.Dep{plain}) || !cobjDepsAsmFree(nil) {
		t.Error("plain dependencies are not free")
	}
	if cobjDepsAsmFree([]cimport.Dep{plain, asm}) {
		t.Error("a dependency with .incbin is free")
	}
	if cobjDepsAsmFree([]cimport.Dep{plain, {Path: filepath.Join(dir, "gone.h")}}) {
		t.Error("an unreadable dependency is free")
	}
}
