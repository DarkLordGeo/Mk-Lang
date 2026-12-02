// Why: equal program output does not show whether LLVM emission used SSA.
// What: TestSSATempProgram_StackSlots checks stack slots for an imported
// scalar computation in whole-program builds.
// How: count allocas in the function definition before LLVM optimization,
// with full debug as a control that keeps the temporary slots.

package codegen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSSATempProgram_StackSlots(t *testing.T) {
	needLLVM(t)
	exe := simdMkExe(t)
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "calc"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, file := range []struct {
		name string
		text string
	}{
		{"pkg.mk", `const Package = pkg.Package(
    name: "temps",
    bins: [pkg.Bin(name: "temps", root: ".", subsystem: "console")],
)
`},
		{"calc/calc.mk", `DoubleNext(x: i32): i32 {
    return (x + 1) * 2
}

/// Computes the next doubled value.
export Run(x: i32): i32 {
    return DoubleNext(x)
}
`},
		{"main.mk", `import calc

/// Prints the computed value.
export Main(sys: &System): WriteError!void {
    n := calc.Run(Cast[i32](sys.args.Len()))
    try sys.Print("{n}\n", (n))
}
`},
	} {
		if err := os.WriteFile(filepath.Join(dir, file.name), []byte(file.text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, mode := range []struct {
		name  string
		flags []string
		slots int // parameter and result, plus two expression temporaries in full debug
	}{
		{"dev", nil, 2},
		{"release", []string{"--release"}, 2},
		{"debug", []string{"--debug"}, 4},
	} {
		t.Run(mode.name, func(t *testing.T) {
			out := filepath.Join(dir, mode.name+".exe")
			llDir := filepath.Join(dir, mode.name+"-ll")
			args := []string{exe, "build", "--locked", "--offline", "-j", "2", "--emit-ll", llDir, "-o", out}
			args = append(args, mode.flags...)
			runTool(t, append(args, dir)...)

			packs, err := filepath.Glob(filepath.Join(llDir, "temps", "*.ll"))
			if err != nil {
				t.Fatal(err)
			}
			const symbol = "mk.calc.DoubleNext"
			for _, pack := range packs {
				ll, err := os.ReadFile(pack)
				if err != nil {
					t.Fatal(err)
				}
				ir := fnDefText(string(ll), symbol)
				if ir == "" {
					continue
				}
				if n := strings.Count(ir, " = alloca "); n != mode.slots {
					t.Errorf("%s allocas = %d, want %d:\n%s", symbol, n, mode.slots, ir)
				}
				return
			}
			t.Fatalf("no definition of %s in %s", symbol, llDir)
		})
	}
}
