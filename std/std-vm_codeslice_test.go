// Why: a CodeSlice is how a JIT lets compiler tasks write code while other
// tasks run it; the checker must refuse every way to get two writable views
// of one page, and the slices must work while tasks really run at once.
//
// What: TestVm_CodeSliceDiscipline (compile-time rejection of region
// changes under a live slice, two writers on one slice, a slice used after
// Done or not ended, a writer sent to a task, and calls outside unsafe; a
// clean five-target check of valid use), TestVm_CodeSliceConcurrentJit and
// TestVm_CodeSliceConcurrentJitLinux (two compiler tasks commit, decommit,
// edit and run code in their slices while two runner tasks call code in a
// third, on an aligned region, in dev, release and the native backend).
//
// How: writes small packages under missStd and runs mk check, or builds the
// program and runs it with four carriers; the program fails unless every
// call returned what was written and the runners called code while the
// compilers were mid-loop. The Linux leg runs only with MK_LINUX=1.

package std

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestVm_CodeSliceDiscipline(t *testing.T) {
	root, stdDir := missStd(t)
	cases := []struct {
		name string
		src  string
		want string // expected diagnostic code, or "" for a clean check on every target
	}{
		{
			name: "valid_slices_cross_tasks",
			src: `import std.vm

NeedSend[T: Send]() {
}

NeedShare[T: Share]() {
}

Kinds() {
    NeedSend[vm.CodeSlice]()
    NeedShare[vm.CodeSlice]()
}

Compile(s: mut vm.CodeSlice) {
    unsafe "write the slice's first page" {
        s.Commit(0, vm.PageSize()) else {
            return
        }
        var w := s.EditRange(0, vm.PageSize()) else {
            return
        }
        defer w.Done()
        w.Bytes()[0] = 0xC3
        w.Flush(0, 1)
    }
}

Own(s: vm.CodeSlice) {
    unsafe "end the slice this task holds" {
        var t := s
        t.Decommit(0, vm.PageSize()) else {}
        t.Done()
    }
}

Run(c: &vm.CodeRegion, out: mut uint) {
    unsafe "read an entry while slices are out" {
        *out = c.Entry(0)
    }
}

Peek(s: &vm.CodeSlice, out: mut uint) {
    unsafe "read a slice's entry" {
        *out = s.Entry(0)
    }
}

export Main(sys: &System): vm.Error!void {
    unsafe "split an aligned region among tasks, then edit it whole" {
        ps := vm.PageSize()
        var c := try vm.CodeRegion.ReserveAligned(8 * ps, 1 << 20)
        onerr c.Release()
        var a := try c.Split(0, 2 * ps)
        onerr a.Done()
        var b := try c.Split(2 * ps, 2 * ps)
        onerr b.Done()
        var d := try c.Split(4 * ps, 2 * ps)
        onerr d.Done()
        // Two slices' windows are open at once: their pages are disjoint.
        try b.Commit(0, ps)
        try d.Commit(0, ps)
        var wb := try b.Edit()
        var wd := d.EditRange(0, ps) else e {
            wb.Done()
            fail e
        }
        wb.Bytes()[0] = 0xC3
        wd.Bytes()[0] = 0xC3
        wd.Done()
        wb.Done()
        var x: uint = 0
        var y: uint = 0
        scope sc := sys.io.Scope() {
            sc.go Compile(mut a)
            sc.go Own(b)
            sc.go Run(&c, mut x)
            sc.go Peek(&d, mut y)
        }
        a.Done()
        d.Done()
        try c.Decommit(0, 8 * ps)
        var w := try c.Edit()
        w.Done()
        c.Release()
    }
}
`,
		},
		{
			name: "region_edit_while_slice_live_rejected",
			src: `import std.vm

export Main(sys: &System): vm.Error!void {
    unsafe "Edit the region while a slice holds pages of it" {
        var c := try vm.CodeRegion.New(2 * vm.PageSize())
        onerr c.Release()
        var s := try c.Split(0, vm.PageSize())
        var w := try c.Edit()
        w.Done()
        s.Done()
        c.Release()
    }
}
`,
			want: "E0501",
		},
		{
			name: "region_edit_range_while_slice_live_rejected",
			src: `import std.vm

export Main(sys: &System): vm.Error!void {
    unsafe "EditRange of the region over a live slice's page" {
        var c := try vm.CodeRegion.New(2 * vm.PageSize())
        onerr c.Release()
        var s := try c.Split(0, vm.PageSize())
        var w := try c.EditRange(0, vm.PageSize())
        w.Done()
        s.Done()
        c.Release()
    }
}
`,
			want: "E0501",
		},
		{
			name: "region_commit_while_slice_live_rejected",
			src: `import std.vm

export Main(sys: &System): vm.Error!void {
    unsafe "Commit the region while a slice is out" {
        var c := try vm.CodeRegion.Reserve(2 * vm.PageSize())
        onerr c.Release()
        var s := try c.Split(0, vm.PageSize())
        try c.Commit(0, vm.PageSize())
        s.Done()
        c.Release()
    }
}
`,
			want: "E0501",
		},
		{
			name: "region_decommit_while_slice_live_rejected",
			src: `import std.vm

export Main(sys: &System): vm.Error!void {
    unsafe "Decommit the region while a slice is out" {
        var c := try vm.CodeRegion.New(2 * vm.PageSize())
        onerr c.Release()
        var s := try c.Split(0, vm.PageSize())
        try c.Decommit(0, vm.PageSize())
        s.Done()
        c.Release()
    }
}
`,
			want: "E0501",
		},
		{
			name: "region_release_while_slice_live_rejected",
			src: `import std.vm

export Main(sys: &System): vm.Error!void {
    unsafe "Release the region while a slice is out" {
        var c := try vm.CodeRegion.New(2 * vm.PageSize())
        onerr c.Release()
        var s := try c.Split(0, vm.PageSize())
        c.Release()
        s.Done()
    }
}
`,
			want: "E0503",
		},
		{
			name: "two_writers_on_one_slice_rejected",
			src: `import std.vm

export Main(sys: &System): vm.Error!void {
    unsafe "two windows on one slice" {
        var c := try vm.CodeRegion.New(2 * vm.PageSize())
        onerr c.Release()
        var s := try c.Split(0, 2 * vm.PageSize())
        var w1 := try s.EditRange(0, vm.PageSize())
        var w2 := try s.EditRange(vm.PageSize(), vm.PageSize())
        w2.Done()
        w1.Done()
        s.Done()
        c.Release()
    }
}
`,
			want: "E0501",
		},
		{
			name: "slice_commit_while_writer_live_rejected",
			src: `import std.vm

export Main(sys: &System): vm.Error!void {
    unsafe "Commit a slice under its own window" {
        var c := try vm.CodeRegion.Reserve(2 * vm.PageSize())
        onerr c.Release()
        var s := try c.Split(0, 2 * vm.PageSize())
        var w := try s.Edit()
        try s.Commit(0, vm.PageSize())
        w.Done()
        s.Done()
        c.Release()
    }
}
`,
			want: "E0501",
		},
		{
			name: "slice_entry_while_writer_live_rejected",
			src: `import std.vm

export Main(sys: &System): vm.Error!void {
    unsafe "Entry of a slice under its own window" {
        var c := try vm.CodeRegion.New(vm.PageSize())
        onerr c.Release()
        var s := try c.Split(0, vm.PageSize())
        var w := try s.Edit()
        _ = s.Entry(0)
        w.Done()
        s.Done()
        c.Release()
    }
}
`,
			want: "E0504",
		},
		{
			name: "slice_done_while_writer_live_rejected",
			src: `import std.vm

export Main(sys: &System): vm.Error!void {
    unsafe "end a slice under its own window" {
        var c := try vm.CodeRegion.New(vm.PageSize())
        onerr c.Release()
        var s := try c.Split(0, vm.PageSize())
        var w := try s.Edit()
        s.Done()
        w.Done()
        c.Release()
    }
}
`,
			want: "E0503",
		},
		{
			name: "slice_used_after_done_rejected",
			src: `import std.vm

export Main(sys: &System): vm.Error!void {
    unsafe "Edit a slice after Done" {
        var c := try vm.CodeRegion.New(vm.PageSize())
        onerr c.Release()
        var s := try c.Split(0, vm.PageSize())
        s.Done()
        var w := try s.Edit()
        w.Done()
        c.Release()
    }
}
`,
			want: "E0401",
		},
		{
			name: "slice_copied_rejected",
			src: `import std.vm

export Main(sys: &System): vm.Error!void {
    unsafe "a second handle on the same pages" {
        var c := try vm.CodeRegion.New(vm.PageSize())
        onerr c.Release()
        var s := try c.Split(0, vm.PageSize())
        var t := s
        var w := try s.Edit()
        w.Done()
        t.Done()
        c.Release()
    }
}
`,
			want: "E0401",
		},
		{
			name: "slice_not_ended_rejected",
			src: `import std.vm

export Main(sys: &System): vm.Error!void {
    unsafe "forget Done on a slice" {
        var c := try vm.CodeRegion.New(vm.PageSize())
        onerr c.Release()
        var s := try c.Split(0, vm.PageSize())
        _ = s.Entry(0)
        c.Release()
    }
}
`,
			want: "E0402",
		},
		{
			name: "slice_writer_sent_rejected",
			src: `import std.vm

Take(w: vm.CodeWriter) {
    unsafe "close the writer" {
        w.Done()
    }
}

export Main(sys: &System): vm.Error!void {
    unsafe "send a slice's writer to a task" {
        var c := try vm.CodeRegion.New(vm.PageSize())
        onerr c.Release()
        var s := try c.Split(0, vm.PageSize())
        var w := try s.Edit()
        scope sc := sys.io.Scope() {
            sc.go Take(w)
        }
        s.Done()
        c.Release()
    }
}
`,
			want: "E1001",
		},
		{
			name: "split_needs_unsafe",
			src: `import std.vm

Bad(c: &vm.CodeRegion): vm.Error!void {
    s := try c.Split(0, 4096)
    s.Done()
}

export Main(sys: &System) {
}
`,
			want: "E1101",
		},
		{
			name: "reserve_aligned_needs_unsafe",
			src: `import std.vm

Bad(): vm.Error!void {
    c := try vm.CodeRegion.ReserveAligned(4096, 1 << 20)
    c.Release()
}

export Main(sys: &System) {
}
`,
			want: "E1101",
		},
		{
			name: "decommit_needs_unsafe",
			src: `import std.vm

Bad(c: mut vm.CodeRegion): vm.Error!void {
    try c.Decommit(0, 4096)
}

export Main(sys: &System) {
}
`,
			want: "E1101",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(root, tc.name)
			if err := os.MkdirAll(filepath.Join(dir, "app"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "pkg.mk"), []byte(vmWriterPkg), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "app", "main.mk"), []byte(tc.src), 0o644); err != nil {
				t.Fatal(err)
			}
			out, status := mkCmd(t, dir, stdDir, "check", ".")
			if tc.want == "" {
				if status != 0 {
					t.Fatalf("mk check: status %d\n%s", status, out)
				}
				for _, target := range []string{"x86_64-linux", "aarch64-linux", "aarch64-macos", "x86_64-macos", "x86_64-nutshell"} {
					tout, tst := mkCmd(t, dir, stdDir, "check", "--target", target, ".")
					if tst != 0 {
						t.Errorf("mk check --target %s: status %d\n%s", target, tst, tout)
					}
				}
				return
			}
			if status == 0 || !strings.Contains(out, tc.want) {
				t.Errorf("mk check: status %d, want %s\n%s", status, tc.want, out)
			}
		})
	}
}

const codeSliceJitSrc = `import std.raw
import std.vm

// mov eax, imm32; ret
const RetX64: [6]u8 = [0xB8, 0, 0, 0, 0, 0xC3]
// movz w0, #0; ret
const RetArm64: [8]u8 = [0x00, 0x00, 0x80, 0x52, 0xC0, 0x03, 0x5F, 0xD6]

// The bound on each wait and on each runner's calls, so a schedule that
// never overlaps the tasks ends and fails rather than hangs.
const Bound: int = 200_000_000

WriteImmRet(w: mut []u8, v: u32) {
    if Target.arch == Arch.Arm64 {
        insn: u32 = 0x52800000 | ((v & 0xFFFF) << 5)
        w[0] = Trunc[u8](insn)
        w[1] = Trunc[u8](insn >> 8)
        w[2] = Trunc[u8](insn >> 16)
        w[3] = Trunc[u8](insn >> 24)
        for i in 4..8 {
            w[i] = RetArm64[i]
        }
        return
    }
    w[0] = RetX64[0]
    w[1] = Trunc[u8](v)
    w[2] = Trunc[u8](v >> 8)
    w[3] = Trunc[u8](v >> 16)
    w[4] = Trunc[u8](v >> 24)
    w[5] = RetX64[5]
}

CallU32(addr: uint): u32 {
    unsafe "addr is the entry of flushed code that returns a u32" {
        f := raw.FnFromAddr[fn(): u32](addr)
        return f()
    }
}

// Jit waits for its runner to be calling, then n times commits a page of
// s (decommitting it first once every page has been used), checks it reads
// zero, writes and runs code there; phase is 1 while it loops, 2 after.
Jit(s: mut vm.CodeSlice, pages: int, n: int, base: u32, phase: &raw.Atomic[u32], runner: &raw.Atomic[u32], ok: mut int) {
    unsafe "the slice's pages are this task's alone" {
        ps := vm.PageSize()
        var spin := 0
        for runner.Load() == 0 && spin < Bound {
            spin += 1
        }
        phase.Store(1)
        for i in 0..n {
            o := (i % pages) * ps
            if i >= pages {
                s.Decommit(o, ps) else {
                    Panic("Decommit refused")
                }
            }
            s.Commit(o, ps) else {
                Panic("Commit refused")
            }
            var w := s.EditRange(o, ps) else {
                Panic("EditRange refused")
            }
            var b := w.Bytes()
            zero := b[0] == 0 && b[8] == 0 && b[ps - 1] == 0
            v := base + Trunc[u32](i)
            WriteImmRet(b, v)
            w.Flush(0, 8)
            w.Done()
            if zero && CallU32(s.Entry(o)) == v {
                *ok += 1
            }
        }
        phase.Store(2)
    }
}

// Run calls the code at entry until its compiler's phase is 2; calls
// counts them, during those made while the compiler was mid-loop, bad
// those that did not return want.
Run(entry: uint, want: u32, phase: &raw.Atomic[u32], runner: &raw.Atomic[u32], calls: mut int, during: mut int, bad: mut int) {
    runner.Store(1)
    for _ in 0..Bound {
        p := phase.Load()
        if p == 2 {
            return
        }
        if CallU32(entry) != want {
            *bad += 1
        }
        *calls += 1
        if p == 1 {
            *during += 1
        }
    }
}

// RunSlice is Run on the entry of s, a slice another task holds.
RunSlice(s: &vm.CodeSlice, want: u32, phase: &raw.Atomic[u32], runner: &raw.Atomic[u32], calls: mut int, during: mut int, bad: mut int) {
    unsafe "the slice's first page holds flushed code no task edits" {
        Run(s.Entry(0), want, phase, runner, calls, during, bad)
    }
}

export Main(sys: &System): vm.Error|WriteError!void {
    unsafe "a code space split among compiler tasks while runner tasks call its code" {
        ps := vm.PageSize()
        var c := try vm.CodeRegion.ReserveAligned(32 * ps, 1 << 21)
        onerr c.Release()
        if c.Entry(0) % (1 << 21) != 0 {
            Panic("ReserveAligned: Entry(0) not aligned")
        }
        var r := try c.Split(24 * ps, 8 * ps)
        onerr r.Done()
        try r.Commit(0, ps)
        var w := try r.EditRange(0, ps)
        WriteImmRet(w.Bytes(), 4242)
        w.Flush(0, 8)
        w.Done()
        var a := try c.Split(0, 12 * ps)
        onerr a.Done()
        var b := try c.Split(12 * ps, 12 * ps)
        onerr b.Done()
        n := 3000
        var pa := raw.Atomic[u32].New(0)
        var pb := raw.Atomic[u32].New(0)
        var ra := raw.Atomic[u32].New(0)
        var rb := raw.Atomic[u32].New(0)
        var oka := 0
        var okb := 0
        var calls1 := 0
        var calls2 := 0
        var during1 := 0
        var during2 := 0
        var bad1 := 0
        var bad2 := 0
        scope sc := sys.io.Scope() {
            sc.go Jit(mut a, 12, n, 1000, &pa, &ra, mut oka)
            sc.go Jit(mut b, 7, n, 9000, &pb, &rb, mut okb)
            sc.go Run(c.Entry(24 * ps), 4242, &pa, &ra, mut calls1, mut during1, mut bad1)
            sc.go RunSlice(&r, 4242, &pb, &rb, mut calls2, mut during2, mut bad2)
        }
        try sys.Print("compiled {a} {b}; ran {c1} {c2}, {d1} {d2} mid-compile, {e1} {e2} wrong\n", (a: oka, b: okb, c1: calls1, c2: calls2, d1: during1, d2: during2, e1: bad1, e2: bad2))
        if oka != n || okb != n {
            Panic("a compiler task's code did not run as written")
        }
        if bad1 != 0 || bad2 != 0 {
            Panic("a runner saw code it did not expect")
        }
        if during1 == 0 || during2 == 0 {
            Panic("no runner call overlapped its compiler")
        }
        a.Done()
        b.Done()
        r.Done()
        try c.Decommit(0, 32 * ps)
        try c.Commit(0, ps)
        var w2 := try c.Edit()
        WriteImmRet(w2.Bytes(), 7)
        w2.Flush(0, 8)
        w2.Done()
        if CallU32(c.Entry(0)) != 7 {
            Panic("the region did not run code written whole after the slices ended")
        }
        c.Release()
        try sys.Print("CODESLICE_OK\n", ())
    }
}
`

// buildCodeSliceJit builds codeSliceJitSrc for target with the extra build
// flags, returning the package directory and the executable.
func buildCodeSliceJit(t *testing.T, target, name string, flags ...string) (string, string) {
	t.Helper()
	root, stdDir := missStd(t)
	dir := filepath.Join(root, "pkg")
	if err := os.MkdirAll(filepath.Join(dir, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pkg.mk"), []byte(auditVmPkg), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app", "main.mk"), []byte(codeSliceJitSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "codeslice-"+name)
	if strings.Contains(target, "windows") {
		exe += ".exe"
	}
	args := append(append([]string{"build", "--target", target}, flags...), "-o", exe, ".")
	if out, st := mkCmd(t, dir, stdDir, args...); st != 0 {
		if strings.Contains(out, "no usable LLVM") {
			t.Skipf("needs LLVM toolchain: %s", out)
		}
		t.Fatalf("mk build %s %v: status %d\n%s", target, flags, st, out)
	}
	return dir, exe
}

// codeSliceProfiles are the builds the concurrent test runs: the dev
// profile on LLVM and on the native backend, and release.
var codeSliceProfiles = []struct {
	name  string
	flags []string
}{
	{"dev", nil},
	{"release", []string{"--release"}},
	{"native", []string{"--backend", "native"}},
}

func TestVm_CodeSliceConcurrentJit(t *testing.T) {
	target := "x86_64-windows"
	if runtime.GOOS != "windows" {
		target = "x86_64-linux"
	}
	for _, p := range codeSliceProfiles {
		t.Run(p.name, func(t *testing.T) {
			_, exe := buildCodeSliceJit(t, target, p.name, p.flags...)
			r := runNativeWithEnv(t, exe, []string{"MK_CARRIERS=4"})
			if r.code != 0 || !strings.Contains(r.stdout, "CODESLICE_OK") {
				t.Fatalf("%s: exit %d\nstdout:\n%s\nstderr:\n%s", p.name, r.code, r.stdout, r.stderr)
			}
			t.Logf("%s: %s", p.name, strings.TrimSpace(r.stdout))
		})
	}
}

func TestVm_CodeSliceConcurrentJitLinux(t *testing.T) {
	linuxGate(t)
	for _, p := range codeSliceProfiles {
		t.Run(p.name, func(t *testing.T) {
			dir, exe := buildCodeSliceJit(t, "x86_64-linux", p.name, p.flags...)
			script := linuxScratchSh(
				"cp '"+rtsWSLPath(exe)+"' \"$MK_LINUX_TMP/cs\" && chmod +x \"$MK_LINUX_TMP/cs\" && "+
					"MK_CARRIERS=4 \"$MK_LINUX_TMP/cs\"",
			) + "echo \"DONE=$s\"; exit \"$s\"\n"
			out := linuxRunScript(t, dir, "run_codeslice.sh", script, 180*time.Second)
			checkOrderedSubstrings(t, out, []string{"CODESLICE_OK", "DONE=0"})
		})
	}
}
