// Why: direct scalar values in LLVM must agree with the other execution paths.
// What: TestSSATempProgram_ProfileParity runs an imported generic with nested
// fields and a mutable reborrow.
// How: compare a const evaluation and a run-time result in each build mode.

package codegen

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSSATempProgram_ProfileParity(t *testing.T) {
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
		{"calc/calc.mk", `struct Pair[T: Plain] {
    x: i32
    y: T
}

struct Nested[T: Plain] {
    pair: Pair[T]
}

DoubleNext(x: i32): i32 {
    return (x + 1) * 2
}

Bump(x: mut i32) {
    *x += 2
}

/// Computes a result by updating a field through a mutable reborrow.
export Run[T: Plain](n: i32, y: T): i32 {
    var p := Nested[T](pair: Pair[T](x: DoubleNext(n), y: y))
    Bump(mut p.pair.x)
    return p.pair.x
}
`},
		{"main.mk", `import calc

const Expected = calc.Run(3, 32)

/// Prints the same computation at compile time and at run time.
export Main(sys: &System): WriteError!void {
    actual := calc.Run(Cast[i32](sys.args.Len()), 32)
    try sys.Print("{Expected} {actual}\n", (Expected, actual))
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
	}{
		{"dev", nil},
		{"release", []string{"--release"}},
		{"debug", []string{"--debug"}},
		{"native", []string{"--backend=native"}},
	} {
		t.Run(mode.name, func(t *testing.T) {
			if mode.name == "native" && (runtime.GOARCH != "amd64" || (runtime.GOOS != "windows" && runtime.GOOS != "linux")) {
				t.Skip("native backend needs x86-64 Windows or Linux")
			}
			out := filepath.Join(dir, mode.name+".exe")
			args := []string{exe, "build", "--locked", "--offline", "-j", "2", "-o", out}
			args = append(args, mode.flags...)
			runTool(t, append(args, dir)...)
			if got := runTool(t, out, "a", "b"); got != "10 10\n" {
				t.Errorf("compile-time and run-time results = %q, want 10 10", got)
			}
		})
	}
}
