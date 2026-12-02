// Why: atomic.Atomic128 must read and write its 16 bytes whole on every
// target, under every build, and refuse at compile time an order that does
// not apply.
// What: TestAtomic128Blocks, its Linux twin, TestAtomic128NativeBackend,
// TestAtomic128Targets, TestAtomic128OrderRejected,
// TestAtomic128MisalignedPanics, TestAtomic128MisalignedImplicit and
// TestAtomic128CompileTime.
// How: mk test --std=std.atomic -run "Atomic128 " (std/atomic/
// tests_atomic128.mk), dev and release at 1 and 8 carriers over jitter seeds,
// dev under --backend=native, and on x86_64-linux with MK_LINUX=1; mk build
// of a program that runs every operation for aarch64-linux, aarch64-macos,
// x86_64-freestanding and x86_64-linux, whose code is built but not run;
// programs that run each operation on a packed struct's Atomic128 field
// below its alignment, built dev, release and native, whose exit status and
// panic message are checked; mk check of programs with a bad order, and of
// consts and globals made at compile time.

package std

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// a128Count is the number of Atomic128 blocks in tests_atomic128.mk.
func a128Count(t *testing.T) int {
	t.Helper()
	b, err := os.ReadFile(filepath.FromSlash("atomic/tests_atomic128.mk"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(strings.ReplaceAll(string(b), "\r\n", "\n"), "\ntest \"Atomic128 ")
}

// a128Test runs every Atomic128 block with extra flags and wants each to
// pass.
func a128Test(t *testing.T, root, stdDir string, extra ...string) {
	t.Helper()
	args := append([]string{"test", "--std=std.atomic", "-run", "Atomic128 "}, extra...)
	out, status := mkCmd(t, root, stdDir, args...)
	if strings.Contains(out, "no usable LLVM") {
		t.Skipf("needs the LLVM toolchain: %s", out)
	}
	if status != 0 || !strings.Contains(out, " 0 failed") || !strings.Contains(out, fmt.Sprintf("%d passed", a128Count(t))) {
		t.Errorf("mk %s, MK_CARRIERS=%s, MK_TEST_SEED=%s: status %d\n%s", strings.Join(args, " "), os.Getenv("MK_CARRIERS"), os.Getenv("MK_TEST_SEED"), status, out)
	}
}

// TestAtomic128Blocks: every Atomic128 block, dev and release, 1 and 8
// carriers, jitter seeds 1 to sync2Seeds(). At 8 carriers the readers and
// writers run on different threads, so a load or store split into two
// 8-byte accesses shows as a torn pair.
func TestAtomic128Blocks(t *testing.T) {
	root, stdDir := missStd(t)
	for _, profile := range []string{"dev", "release"} {
		for _, n := range syncCarriers {
			t.Run(fmt.Sprintf("%s/carriers=%d", profile, n), func(t *testing.T) {
				t.Setenv("MK_CARRIERS", fmt.Sprint(n))
				for seed := 1; seed <= sync2Seeds(); seed++ {
					t.Setenv("MK_TEST_SEED", fmt.Sprint(seed))
					if profile == "release" {
						a128Test(t, root, stdDir, "-release")
					} else {
						a128Test(t, root, stdDir)
					}
				}
			})
		}
	}
}

// TestAtomic128LinuxBlocks: the blocks on x86_64-linux, dev and release at
// 8 carriers. Only with MK_LINUX=1, under tools/wsl-lock.ps1, go test -p 1.
func TestAtomic128LinuxBlocks(t *testing.T) {
	stdioNeedWSL(t)
	root, stdDir := missStd(t)
	t.Setenv("WSLENV", "MK_CARRIERS/u:MK_TEST_SEED/u")
	t.Setenv("MK_CARRIERS", "8")
	for seed := 1; seed <= 2; seed++ {
		t.Setenv("MK_TEST_SEED", fmt.Sprint(seed))
		a128Test(t, root, stdDir, "--target", "x86_64-linux")
		a128Test(t, root, stdDir, "--target", "x86_64-linux", "-release")
	}
}

// TestAtomic128NativeBackend: the blocks under the native back end at 8
// carriers.
func TestAtomic128NativeBackend(t *testing.T) {
	root, stdDir := missStd(t)
	t.Setenv("MK_CARRIERS", "8")
	a128Test(t, root, stdDir, "--backend=native")
}

// a128Every runs every operation at every order it takes; the targets'
// programs call it.
const a128Every = `import std.atomic

Every(x: &atomic.Atomic128): u64 {
    var t: u64 = 0
    t += x.Load(atomic.Relaxed).lo + x.Load(atomic.Acquire).hi + x.Load(atomic.SeqCst).lo + x.Load(atomic.Unordered).hi
    x.Store(1, 2, atomic.Relaxed)
    x.Store(3, 4, atomic.Release)
    x.Store(5, 6, atomic.SeqCst)
    x.Store(7, 8, atomic.Unordered)
    t += x.Swap(1, 1, atomic.Relaxed).lo + x.Swap(2, 2, atomic.Acquire).lo + x.Swap(3, 3, atomic.Release).lo
    t += x.Swap(4, 4, atomic.AcqRel).lo + x.Swap(5, 5, atomic.SeqCst).lo
    r1 := x.CompareExchange(5, 5, 6, 6, atomic.Relaxed, atomic.Relaxed)
    r2 := x.CompareExchange(6, 6, 7, 7, atomic.Acquire, atomic.Acquire)
    r3 := x.CompareExchange(7, 7, 8, 8, atomic.Release, atomic.Relaxed)
    r4 := x.CompareExchange(8, 8, 9, 9, atomic.AcqRel, atomic.SeqCst)
    r5 := x.CompareExchange(9, 9, 10, 10, atomic.SeqCst, atomic.Acquire)
    t += r1.lo + r2.hi + r3.lo + r4.hi + r5.lo
    return t
}
`

// TestAtomic128Targets: the operations build for aarch64-linux and
// aarch64-macos, dev and release (the exclusive-pair loops go through
// LLVM's assembler), for x86_64-freestanding, whose baseline has no
// cmpxchg16b of its own, and for x86_64-linux. These are built, not run;
// TestAtomic128LinuxBlocks runs x86_64-linux.
func TestAtomic128Targets(t *testing.T) {
	hosted := a128Every + "\nexport Main(sys: &System): WriteError!void {\n    x := atomic.Atomic128.New(1, 2)\n    n := Every(&x)\n    try sys.Print(\"{n}\\n\", (n,))\n}\n"
	free := a128Every + "\nexport extern MkEntry() {\n    x := atomic.Atomic128.New(1, 2)\n    _ = Every(&x)\n}\n"
	for _, c := range []struct {
		target, src string
		release     bool
	}{
		{"aarch64-linux", hosted, false}, {"aarch64-linux", hosted, true},
		{"aarch64-macos", hosted, false}, {"aarch64-macos", hosted, true},
		{"x86_64-freestanding", free, false}, {"x86_64-freestanding", free, true},
		{"x86_64-linux", hosted, false}, {"x86_64-linux", hosted, true},
	} {
		name := c.target + "/dev"
		if c.release {
			name = c.target + "/release"
		}
		t.Run(name, func(t *testing.T) {
			root, stdDir := missStd(t)
			if err := os.WriteFile(filepath.Join(root, "main.mk"), []byte(c.src), 0o644); err != nil {
				t.Fatal(err)
			}
			args := []string{"build", "--target", c.target, "-o", filepath.Join(root, "main.out")}
			if c.release {
				args = append(args, "--release")
			}
			args = append(args, "main.mk")
			out, status := mkCmd(t, root, stdDir, args...)
			if strings.Contains(out, "no usable LLVM") {
				t.Skipf("needs the LLVM toolchain: %s", out)
			}
			if status != 0 {
				t.Errorf("mk %s: status %d\n%s", strings.Join(args, " "), status, out)
			}
		})
	}
}

// TestAtomic128OrderRejected: every order an operation can have checks
// clean; one it cannot have is E0706 at the call, naming the clause.
func TestAtomic128OrderRejected(t *testing.T) {
	root, stdDir := missStd(t)
	write := func(name, body string) {
		src := "import std.atomic\n\nexport Probe() {\n    a := atomic.Atomic128.New(1, 2)\n" + body + "    _ = a.Load(atomic.Relaxed)\n}\n\nexport Main(sys: &System) {\n}\n"
		if err := os.WriteFile(filepath.Join(root, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var good strings.Builder
	for _, o := range []string{"Relaxed", "Acquire", "SeqCst", "Unordered"} {
		fmt.Fprintf(&good, "    _ = a.Load(atomic.%s)\n", o)
	}
	for _, o := range []string{"Relaxed", "Release", "SeqCst", "Unordered"} {
		fmt.Fprintf(&good, "    a.Store(2, 3, atomic.%s)\n", o)
	}
	for _, o := range []string{"Relaxed", "Acquire", "Release", "AcqRel", "SeqCst"} {
		fmt.Fprintf(&good, "    _ = a.Swap(3, 4, atomic.%s)\n", o)
		for _, f := range []string{"Relaxed", "Acquire", "SeqCst"} {
			fmt.Fprintf(&good, "    _ = a.CompareExchange(1, 2, 3, 4, atomic.%s, atomic.%s)\n", o, f)
		}
	}
	write("good.mk", good.String())
	if out, status := mkCmd(t, root, stdDir, "check", "good.mk"); status != 0 {
		t.Fatalf("mk check good.mk: status %d\n%s", status, out)
	}
	for _, c := range []struct{ name, line, clause string }{
		{"load release", "    _ = a.Load(atomic.Release)\n", "o.CanLoad()"},
		{"load acqrel", "    _ = a.Load(atomic.AcqRel)\n", "o.CanLoad()"},
		{"store acquire", "    a.Store(1, 2, atomic.Acquire)\n", "o.CanStore()"},
		{"store acqrel", "    a.Store(1, 2, atomic.AcqRel)\n", "o.CanStore()"},
		{"swap unordered", "    _ = a.Swap(1, 2, atomic.Unordered)\n", "o.CanModify()"},
		{"cas success unordered", "    _ = a.CompareExchange(1, 2, 3, 4, atomic.Unordered, atomic.Relaxed)\n", "success.CanModify()"},
		{"cas failure release", "    _ = a.CompareExchange(1, 2, 3, 4, atomic.SeqCst, atomic.Release)\n", "failure.CanLoad()"},
		{"cas failure unordered", "    _ = a.CompareExchange(1, 2, 3, 4, atomic.SeqCst, atomic.Unordered)\n", "failure.CanModify()"},
	} {
		t.Run(c.name, func(t *testing.T) {
			name := strings.ReplaceAll(c.name, " ", "_") + ".mk"
			write(name, c.line)
			out, status := mkCmd(t, root, stdDir, "check", name)
			if status == 0 || !strings.Contains(out, name+":5:") || !strings.Contains(out, "E0706") || !strings.Contains(out, c.clause) {
				t.Errorf("mk check %s: status %d, want E0706 at line 5 naming %q\n%s", name, status, c.clause, out)
			}
		})
	}
}

// a128Wide is a module that borrows an Atomic128 field of a packed struct
// below its alignment (at offset 1, 4, 8 or 9 of a 16-aligned host) and
// runs one operation on it; layout "16" is the same at offset 16, aligned.
const a128Wide = `import std.atomic

packed struct P1 {
    t: u8
    a: atomic.Atomic128
}

packed struct P4 {
    t: u32
    a: atomic.Atomic128
}

packed(8) struct P8 {
    t: u64
    a: atomic.Atomic128
}

packed struct P9 {
    t: u64
    u: u8
    a: atomic.Atomic128
}

packed struct P16 {
    t: [16]u8
    a: atomic.Atomic128
}

align(16) struct Host1 {
    p: P1
}

align(16) struct Host4 {
    p: P4
}

align(16) struct Host8 {
    p: P8
}

align(16) struct Host9 {
    p: P9
}

align(16) struct Host16 {
    p: P16
}

var H1: Host1 = Host1(p: P1(t: 1, a: atomic.Atomic128.New(1, 2)))
var H4: Host4 = Host4(p: P4(t: 4, a: atomic.Atomic128.New(1, 2)))
var H8: Host8 = Host8(p: P8(t: 8, a: atomic.Atomic128.New(1, 2)))
var H9: Host9 = Host9(p: P9(t: 9, u: 9, a: atomic.Atomic128.New(1, 2)))
var H16: Host16 = Host16(p: P16(t: [0; 16], a: atomic.Atomic128.New(1, 2)))

// Apply runs the operation op names on x.
Apply(x: &atomic.Atomic128, op: str): u64 {
    if op == "load" {
        return x.Load(atomic.SeqCst).lo
    } else if op == "store" {
        x.Store(3, 4, atomic.Release)
        return x.Load(atomic.Relaxed).hi
    } else if op == "swap" {
        return x.Swap(3, 4, atomic.AcqRel).hi
    }
    return x.CompareExchange(1, 2, 3, 4, atomic.SeqCst, atomic.Relaxed).lo
}

export Run(layout: str, op: str): u64 {
    unsafe "the field is borrowed below its type's alignment, to reach the operations' check" {
        if layout == "1" {
            return Apply(&H1.p.a, op)
        } else if layout == "4" {
            return Apply(&H4.p.a, op)
        } else if layout == "8" {
            return Apply(&H8.p.a, op)
        } else if layout == "9" {
            return Apply(&H9.p.a, op)
        }
        return Apply(&H16.p.a, op)
    }
}
`

// a128WideMain runs wide.Run on the layout and operation its arguments name.
const a128WideMain = `import wide

export Main(sys: &System): WriteError!void {
    n := wide.Run(sys.args[1], sys.args[2])
    try sys.Print("ran {n}\n", (n,))
}
`

// a128WidePkg is the package of a128Wide and a128WideMain, with wide listed
// as an unsafe module.
const a128WidePkg = `const Package = pkg.Package(
    name: "packed",
    bins: [pkg.Bin(name: "packed", root: ".", link_script: "", cpu: "", subsystem: "console")],
    deps: [],
    c_sources: [],
    c_imports: [],
    asm_sources: [],
    targets: [],
    unsafe_modules: ["wide"],
    links: [],
)
`

// a128Implicit calls Load on a packed struct's Atomic128 field at offset 1
// with no explicit borrow; the call is line 15. a128ImplicitUnsafe makes
// the same call inside unsafe, which a128ImplicitPkg allows.
const a128Implicit = `import std.atomic

packed struct P {
    t: u8
    a: atomic.Atomic128
}

align(16) struct Host {
    p: P
}

var G: Host = Host(p: P(t: 1, a: atomic.Atomic128.New(5, 6)))

export Main(sys: &System): WriteError!void {
    r := G.p.a.Load(atomic.SeqCst)
    try sys.Print("ran {a} {b}\n", (a: r.lo, b: r.hi))
}
`

var a128ImplicitUnsafe = strings.Replace(a128Implicit, "    r := G.p.a.Load(atomic.SeqCst)\n",
	"    var r: (lo: u64, hi: u64) = (lo: 0, hi: 0)\n    unsafe \"the field is borrowed below its type's alignment, to reach the operation's check\" {\n        r = G.p.a.Load(atomic.SeqCst)\n    }\n", 1)

const a128ImplicitPkg = `const Package = pkg.Package(
    name: "implicit",
    bins: [pkg.Bin(name: "implicit", root: ".", link_script: "", cpu: "", subsystem: "console")],
    deps: [],
    c_sources: [],
    c_imports: [],
    asm_sources: [],
    targets: [],
    unsafe_modules: ["."],
    links: [],
)
`

// a128NotBlock is the panic message of an operation on an Atomic128 whose
// two words are not one aligned 16-byte block.
const a128NotBlock = "Atomic128: the two words are not one aligned 16-byte block"

// a128Exec runs exe with args in dir and returns its stdout and stderr
// together and its exit status.
func a128Exec(t *testing.T, dir, exe string, args ...string) (string, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	status := 0
	if ee, ok := err.(*exec.ExitError); ok {
		status = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(out.String(), "\r\n", "\n"), status
}

// a128Modes are the builds the misaligned programs run under.
var a128Modes = []struct {
	name  string
	flags []string
}{
	{"dev", nil}, {"release", []string{"--release"}}, {"native", []string{"--backend=native"}},
}

// TestAtomic128MisalignedPanics: every operation on an Atomic128 that a
// packed struct holds below its alignment panics with code 1 before it
// touches the word, in dev, release and under the native back end, at
// offsets 1, 4, 8 and 9 of a 16-byte boundary; at offset 16 each runs. A
// misaligned word never reaches the 16-byte instructions, which fault on
// it (cmpxchg16b) or are not atomic on it.
func TestAtomic128MisalignedPanics(t *testing.T) {
	root, stdDir := missStd(t)
	dir := filepath.Join(root, "packed")
	for name, src := range map[string]string{"pkg.mk": a128WidePkg, "main.mk": a128WideMain, "wide/wide.mk": a128Wide} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range a128Modes {
		t.Run(m.name, func(t *testing.T) {
			exe := filepath.Join(root, "packed-"+m.name)
			if runtime.GOOS == "windows" {
				exe += ".exe"
			}
			args := append(append([]string{"build"}, m.flags...), "-o", exe, ".")
			out, status := mkCmd(t, dir, stdDir, args...)
			if strings.Contains(out, "no usable LLVM") {
				t.Skipf("needs the LLVM toolchain: %s", out)
			}
			if status != 0 {
				t.Fatalf("mk %s: status %d\n%s", strings.Join(args, " "), status, out)
			}
			for _, op := range []string{"load", "store", "swap", "cas"} {
				for _, layout := range []string{"1", "4", "8", "9"} {
					out, status := a128Exec(t, dir, exe, layout, op)
					if status != 101 || !strings.Contains(out, "panic: ") || !strings.Contains(out, a128NotBlock) || strings.Contains(out, "ran ") {
						t.Errorf("%s at offset %s: status %d, want 101 and the panic %q\n%s", op, layout, status, a128NotBlock, out)
					}
				}
				out, status := a128Exec(t, dir, exe, "16", op)
				if status != 0 || !strings.Contains(out, "ran ") {
					t.Errorf("%s at offset 16: status %d, want 0\n%s", op, status, out)
				}
			}
		})
	}
}

// TestAtomic128MisalignedImplicit: a method call on a packed struct's
// Atomic128 field below its alignment, with no explicit borrow, is E1101
// at check, as an explicit borrow is; inside unsafe it panics with code 1
// at the operation in every build, and never runs the 16-byte
// instructions on the misaligned word.
func TestAtomic128MisalignedImplicit(t *testing.T) {
	root, stdDir := missStd(t)
	if err := os.WriteFile(filepath.Join(root, "main.mk"), []byte(a128Implicit), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, status := mkCmd(t, root, stdDir, "check", "main.mk"); status == 0 || !strings.Contains(out, "main.mk:15:") || !strings.Contains(out, "E1101") {
		t.Fatalf("mk check main.mk: status %d, want E1101 at line 15\n%s", status, out)
	}
	root = filepath.Join(root, "implicit")
	for name, src := range map[string]string{"pkg.mk": a128ImplicitPkg, "main.mk": a128ImplicitUnsafe} {
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range a128Modes {
		t.Run(m.name, func(t *testing.T) {
			exe := filepath.Join(root, "implicit-"+m.name)
			if runtime.GOOS == "windows" {
				exe += ".exe"
			}
			args := append(append([]string{"build"}, m.flags...), "-o", exe, ".")
			out, status := mkCmd(t, root, stdDir, args...)
			if strings.Contains(out, "no usable LLVM") {
				t.Skipf("needs the LLVM toolchain: %s", out)
			}
			if status != 0 {
				t.Fatalf("mk %s: status %d\n%s", strings.Join(args, " "), status, out)
			}
			out, status = a128Exec(t, root, exe)
			if status != 101 || !strings.Contains(out, a128NotBlock) || strings.Contains(out, "ran ") {
				t.Errorf("status %d, want 101 and the panic %q\n%s", status, a128NotBlock, out)
			}
		})
	}
}

// TestAtomic128CompileTime: New runs at compile time, so a `var` global
// may be initialized with it, and a const of one is E0408 (not plain);
// every other operation is inline assembly after a check of the word's
// address, which a const refuses with E0901 at the const.
func TestAtomic128CompileTime(t *testing.T) {
	root, stdDir := missStd(t)
	write := func(name, src string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	global := "import std.atomic\n\nvar G: atomic.Atomic128 = atomic.Atomic128.New(1, 2)\n\nexport Main(sys: &System): WriteError!void {\n    p := G.Load(atomic.SeqCst)\n    try sys.Print(\"{a} {b}\\n\", (a: p.lo, b: p.hi))\n}\n"
	write("global.mk", global)
	if out, status := mkCmd(t, root, stdDir, "check", "global.mk"); status != 0 {
		t.Fatalf("mk check global.mk: status %d\n%s", status, out)
	}
	// A const must be plain data, so a const Atomic128, alone or in a
	// struct, is E0408.
	for _, c := range []struct{ name, decl string }{
		{"const_word.mk", "const C: atomic.Atomic128 = atomic.Atomic128.New(1, 2)\n"},
		{"const_field.mk", "struct S {\n    a: atomic.Atomic128\n}\n\nconst C: S = S(a: atomic.Atomic128.New(1, 2))\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			write(c.name, "import std.atomic\n\n"+c.decl+"\nexport Main(sys: &System) {\n}\n")
			out, status := mkCmd(t, root, stdDir, "check", c.name)
			if status == 0 || !strings.Contains(out, "E0408") {
				t.Errorf("mk check %s: status %d, want E0408\n%s", c.name, status, out)
			}
		})
	}
	for _, op := range []string{
		"x.Load(atomic.Relaxed).lo",
		"x.Swap(3, 4, atomic.SeqCst).hi",
		"x.CompareExchange(1, 2, 3, 4, atomic.SeqCst, atomic.Relaxed).lo",
	} {
		name := "const_" + op[2:strings.Index(op, "(")] + ".mk"
		t.Run(name, func(t *testing.T) {
			src := "import std.atomic\n\nF(): u64 {\n    x := atomic.Atomic128.New(1, 2)\n    return " + op + "\n}\n\nconst C: u64 = F()\n\nexport Main(sys: &System) {\n}\n"
			write(name, src)
			out, status := mkCmd(t, root, stdDir, "check", name)
			if status == 0 || !strings.Contains(out, name+":8:") || !strings.Contains(out, "E0901") || !strings.Contains(out, "refused") {
				t.Errorf("mk check %s: status %d, want E0901 at line 8\n%s", name, status, out)
			}
		})
	}
}
