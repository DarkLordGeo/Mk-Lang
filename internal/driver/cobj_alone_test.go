// Why: only a compile whose flags may write in the package root must run
// by itself; an object left uncached for another reason (an assembly
// source, a unit whose text spells .incbin) writes nothing there and
// belongs on the workers.
// What: TestCObj_PlainIsNotModelled, over cobjLookup's two verdicts.
// How: jobs with absolute paths in a temp directory, looked up without a
// store, and their plain and modelled fields compared.

package driver

import (
	"path/filepath"
	"testing"

	"mk/internal/toolchain"
)

// TestCObj_PlainIsNotModelled: each job's plain verdict (it may run on the
// workers) and modelled verdict (it may be cached).
func TestCObj_PlainIsNotModelled(t *testing.T) {
	tools := needTools(t)
	dir := t.TempDir()
	for _, tc := range []struct {
		name          string
		asm           bool
		flags         []string
		src           string
		plain, cached bool
	}{
		{"no flags", false, nil, "int f(void) { return 1; }\n", true, true},
		{"search path and macro", false, []string{"-Iinc", "-DX=1", "-isystem", "sys"}, "int f(void) { return 1; }\n", true, true},
		{"side files named after the object", false, []string{"-g", "-ftime-trace", "-fstack-usage"}, "int f(void) { return 1; }\n", true, true},
		{"split DWARF, named by the object's path", false, []string{"-g", "-gsplit-dwarf", "-ftime-trace", "-fstack-usage"}, "int f(void) { return 1; }\n", true, false},
		{"save-temps", false, []string{"-save-temps"}, "int f(void) { return 1; }\n", false, false},
		{"save-temps=obj", false, []string{"-save-temps=obj"}, "int f(void) { return 1; }\n", false, false},
		{"forced include", false, []string{"-include", "inc/pre.h"}, "int f(void) { return 1; }\n", false, false},
		{"response file", false, []string{"@flags.txt"}, "int f(void) { return 1; }\n", false, false},
		{"incbin text", false, nil, "__asm__(\".incbin \\\"b.bin\\\"\");\n", true, false},
		{"assembly source", true, nil, "\tret\n", true, false},
	} {
		in := filepath.Join(dir, "x.c")
		if tc.asm {
			in = filepath.Join(dir, "x.s")
		}
		j := &cobjJob{in: in, rel: filepath.Base(in), asm: tc.asm, src: []byte(tc.src),
			cj: toolchain.CJob{Triple: "x86_64-pc-windows-msvc", Input: in, Output: filepath.Join(dir, "o", "c0.o"), Dir: dir, Flags: tc.flags}}
		if !tc.asm {
			j.cj.DepFile = filepath.Join(dir, "o", "c0.d")
		}
		if cobjLookup(j, nil, nil, tools, false) {
			t.Fatalf("%s: a hit without a store", tc.name)
		}
		if j.plain != tc.plain || j.modelled != tc.cached {
			t.Errorf("%s: plain %v, modelled %v; want %v, %v", tc.name, j.plain, j.modelled, tc.plain, tc.cached)
		}
	}
}
