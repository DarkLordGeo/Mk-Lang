// Why: std.vm's CodeWriter enforces W^X and exclusive write windows at compile
// time through linearity, mut borrowing, !Send, and unsafe-only gating.
// What: TestVm_CodeWriterDiscipline (compile-time rejection of leaked writers,
// overlapping Entry/Edit/Commit/Release, escaping Bytes slices, a CodeWriter
// sent or shared to a task, and outside-unsafe calls, plus cross-target check
// of valid usage, a CodeRegion crossing tasks and behind a lock included).
// How: writes small packages in temp dirs and runs `mk check` against a copy
// of std, verifying exact error codes and clean cross-target checking.

package std

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const vmWriterPkg = `const Package = pkg.Package(
    name: "vmw",
    bins: [pkg.Bin(name: "vmw", root: "app", link_script: "", cpu: "", subsystem: "console")],
    deps: [],
    c_sources: [],
    c_imports: [],
    asm_sources: [],
    targets: [],
    unsafe_modules: ["app"],
    links: [],
)
`

func TestVm_CodeWriterDiscipline(t *testing.T) {
	root, stdDir := missStd(t)
	cases := []struct {
		name string
		src  string
		want string // expected diagnostic code, or "" for clean check
	}{
		{
			name: "valid_defer_done",
			src: `import std.vm

Emit(c: mut vm.CodeRegion): vm.Error!void {
    unsafe "write inside Edit window" {
        var w := try c.Edit()
        defer w.Done()
        w.Bytes()[0] = 0xC3
        w.Flush(0, 1)
    }
}

export Main(sys: &System): vm.Error!void {
    unsafe "make, edit, query and release" {
        var c := try vm.CodeRegion.New(vm.PageSize())
        onerr c.Release()
        try Emit(mut c)
        _ = c.Entry(0)
        c.Release()
    }
}
`,
			want: "",
		},
		{
			name: "forget_done_is_linear_error",
			src: `import std.vm

export Main(sys: &System): vm.Error!void {
    unsafe "forget Done on linear CodeWriter" {
        var c := try vm.CodeRegion.New(vm.PageSize())
        onerr c.Release()
        var w := try c.Edit()
        w.Flush(0, 1)
        c.Release()
    }
}
`,
			want: "E0402",
		},
		{
			name: "entry_while_editing_rejected",
			src: `import std.vm

export Main(sys: &System): vm.Error!void {
    unsafe "Entry while CodeWriter borrows c mutably" {
        var c := try vm.CodeRegion.New(vm.PageSize())
        onerr c.Release()
        var w := try c.Edit()
        _ = c.Entry(0)
        w.Done()
        c.Release()
    }
}
`,
			want: "E0504",
		},
		{
			name: "double_edit_rejected",
			src: `import std.vm

export Main(sys: &System): vm.Error!void {
    unsafe "second Edit while first CodeWriter is live" {
        var c := try vm.CodeRegion.New(vm.PageSize())
        onerr c.Release()
        var w1 := try c.Edit()
        var w2 := try c.Edit()
        w2.Done()
        w1.Done()
        c.Release()
    }
}
`,
			want: "E0501",
		},
		{
			name: "commit_while_editing_rejected",
			src: `import std.vm

export Main(sys: &System): vm.Error!void {
    unsafe "Commit while CodeWriter is live" {
        var c := try vm.CodeRegion.Reserve(2 * vm.PageSize())
        onerr c.Release()
        var w := try c.Edit()
        try c.Commit(0, vm.PageSize())
        w.Done()
        c.Release()
    }
}
`,
			want: "E0501",
		},
		{
			name: "release_while_editing_rejected",
			src: `import std.vm

export Main(sys: &System): vm.Error!void {
    unsafe "Release while CodeWriter is live" {
        var c := try vm.CodeRegion.New(vm.PageSize())
        onerr c.Release()
        var w := try c.Edit()
        c.Release()
        w.Done()
    }
}
`,
			want: "E0503",
		},
		{
			name: "bytes_after_done_rejected",
			src: `import std.vm

export Main(sys: &System): vm.Error!void {
    unsafe "use Bytes slice after Done" {
        var c := try vm.CodeRegion.New(vm.PageSize())
        onerr c.Release()
        var w := try c.Edit()
        var b := w.Bytes()
        w.Done()
        b[0] = 0xC3
        c.Release()
    }
}
`,
			want: "E0503",
		},
		{
			name: "send_codewriter_rejected",
			src: `import std.vm

Take(w: vm.CodeWriter) {
    unsafe "close writer" {
        w.Done()
    }
}

export Main(sys: &System): vm.Error!void {
    unsafe "attempt to spawn with CodeWriter" {
        var c := try vm.CodeRegion.New(vm.PageSize())
        onerr c.Release()
        var w := try c.Edit()
        scope s := sys.io.Scope() {
            s.go Take(w)
        }
        c.Release()
    }
}
`,
			want: "E1001",
		},
		{
			// A code space shared by compile tasks behind a lock.
			name: "coderegion_behind_lock_crosses_tasks",
			src: `import std.atomic
import std.vm

struct Pool {
    region: ?vm.CodeRegion
}

UseSpin(p: &atomic.Spin[Pool]) {
    var g := p.Lock()
    g.Unlock()
}

UseMutex(io: Io, m: &Mutex[vm.CodeRegion]) {
    var g := m.Lock(io) else {
        return
    }
    defer g.Unlock()
    unsafe "edit the region under the lock" {
        var w := g.Mut().Edit() else {
            return
        }
        defer w.Done()
        w.Bytes()[0] = 0xC3
        w.Flush(0, 1)
    }
}

Run(c: &vm.CodeRegion, out: mut uint) {
    unsafe "read the entry of a region no task edits" {
        *out = c.Entry(0)
    }
}

Own(c: vm.CodeRegion) {
    unsafe "release the region this task owns" {
        c.Release()
    }
}

NeedSend[T: Send]() {
}

NeedShare[T: Share]() {
}

// The owners of doc/std/vm.md's Tasks table.
Kinds() {
    NeedSend[vm.Region]()
    NeedShare[vm.Region]()
    NeedSend[vm.CodeRegion]()
    NeedShare[vm.CodeRegion]()
    NeedSend[vm.Prot]()
    NeedShare[vm.Prot]()
    NeedSend[vm.Error]()
    NeedShare[vm.Error]()
}

export Main(sys: &System): vm.Error!void {
    unsafe "regions made, shared with tasks and released" {
        r := try vm.CodeRegion.Reserve(vm.PageSize())
        n := vm.CodeRegion.New(vm.PageSize()) else {
            r.Release()
            return
        }
        s := atomic.Spin[Pool].New(Pool(region: some(r)))
        m := Mutex[vm.CodeRegion].New(n)
        var a: uint = 0
        var b: uint = 0
        scope sc := sys.io.Scope() {
            sc.go UseSpin(&s)
            sc.go UseMutex(sys.io, &m)
        }
        Pool(region) := s.Into()
        if x := region {
            x.Release()
        }
        c := m.Into()
        scope sc := sys.io.Scope() {
            sc.go Run(&c, mut a)
            sc.go Run(&c, mut b)
        }
        scope sc := sys.io.Scope() {
            sc.go Own(c)
        }
    }
}
`,
			want: "",
		},
		{
			name: "share_codewriter_rejected",
			src: `import std.vm

Peek(w: &vm.CodeWriter) {
}

export Main(sys: &System): vm.Error!void {
    unsafe "attempt to share a CodeWriter with a task" {
        var c := try vm.CodeRegion.New(vm.PageSize())
        onerr c.Release()
        var w := try c.Edit()
        scope s := sys.io.Scope() {
            s.go Peek(&w)
        }
        w.Done()
        c.Release()
    }
}
`,
			want: "E1002",
		},
		{
			name: "codewriter_bounds_rejected",
			src: `import std.vm

NeedSend[T: Send]() {
}

NeedShare[T: Share]() {
}

Kinds() {
    NeedSend[vm.CodeWriter]()
    NeedShare[vm.CodeWriter]()
}

export Main(sys: &System) {
}
`,
			want: "E0701",
		},
		{
			name: "writer_methods_need_unsafe",
			src: `import std.vm

BadEdit(c: mut vm.CodeRegion): vm.Error!void {
    var w := try c.Edit()
    w.Bytes()[0] = 0
    w.Flush(0, 1)
    w.Done()
}

export Main(sys: &System) {
}
`,
			want: "E1101",
		},
		{
			name: "valid_edit_range_defer_done",
			src: `import std.vm

EmitRange(c: mut vm.CodeRegion, ps: int): vm.Error!void {
    unsafe "write inside EditRange window" {
        var w := try c.EditRange(ps, ps)
        defer w.Done()
        w.Bytes()[0] = 0xC3
        w.Flush(0, 1)
    }
}

export Main(sys: &System): vm.Error!void {
    unsafe "make, edit range, query and release" {
        ps := vm.PageSize()
        var c := try vm.CodeRegion.New(2 * ps)
        onerr c.Release()
        try EmitRange(mut c, ps)
        _ = c.Entry(ps)
        c.Release()
    }
}
`,
			want: "",
		},
		{
			name: "double_edit_range_rejected",
			src: `import std.vm

export Main(sys: &System): vm.Error!void {
    unsafe "second EditRange while first CodeWriter is live" {
        ps := vm.PageSize()
        var c := try vm.CodeRegion.New(2 * ps)
        onerr c.Release()
        var w1 := try c.EditRange(0, ps)
        var w2 := try c.EditRange(ps, ps)
        w2.Done()
        w1.Done()
        c.Release()
    }
}
`,
			want: "E0501",
		},
		{
			name: "edit_range_bytes_after_done_rejected",
			src: `import std.vm

export Main(sys: &System): vm.Error!void {
    unsafe "use EditRange Bytes slice after Done" {
        ps := vm.PageSize()
        var c := try vm.CodeRegion.New(2 * ps)
        onerr c.Release()
        var w := try c.EditRange(0, ps)
        var b := w.Bytes()
        w.Done()
        b[0] = 0xC3
        c.Release()
    }
}
`,
			want: "E0503",
		},
		{
			name: "edit_range_needs_unsafe",
			src: `import std.vm

BadRange(c: mut vm.CodeRegion): vm.Error!void {
    var w := try c.EditRange(0, 4096)
    w.Done()
}

export Main(sys: &System) {
}
`,
			want: "E1101",
		},
		{
			name: "register_unwind_needs_unsafe",
			src: `import std.vm

BadUnw(c: mut vm.CodeRegion): vm.Error!void {
    try c.RegisterUnwind(0, 12)
}

export Main(sys: &System) {
}
`,
			want: "E1101",
		},
		{
			name: "register_unwind_cross_target_valid",
			src: `import std.raw
import std.vm

export Main(sys: &System): vm.Error!void {
    unsafe "valid RegisterUnwind and UnregisterUnwind lifecycle" {
        var c := try vm.CodeRegion.New(vm.PageSize())
        onerr c.Release()
        var w := try c.Edit()
        zeros: [4]u8 = [0, 0, 0, 0]
        (mut w.Bytes()[0..4]).CopyFrom(zeros[..])
        w.Flush(0, 4)
        w.Done()
        try c.RegisterUnwind(0, 12)
        c.UnregisterUnwind()
        _ = raw.Addr(raw.FromAddr[u8](c.Entry(0)))
        c.Release()
    }
}
`,
			want: "",
		},
		{
			name: "register_unwind_while_editing_rejected",
			src: `import std.vm

export Main(sys: &System): vm.Error!void {
    unsafe "cannot RegisterUnwind while CodeWriter borrows c mutably" {
        var c := try vm.CodeRegion.New(vm.PageSize())
        onerr c.Release()
        var w := try c.Edit()
        try c.RegisterUnwind(0, 12)
        w.Done()
        c.Release()
    }
}
`,
			want: "E0501",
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

func TestVm_RegisterUnwindWin64Backtrace(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Win64 .pdata/.xdata unwind verification requires Windows host")
	}
	root, stdDir := missStd(t)
	cases := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "panic_through_jit_frame",
			src: `import std.raw
import std.vm

MkPanicCb() {
    Panic("win64-jit-cb")
}

export Main(sys: &System): vm.Error!void {
    unsafe "emit Win64 ABI JIT wrapper with .xdata and .pdata" {
        var c := try vm.CodeRegion.New(vm.PageSize())
        onerr c.Release()
        var w := try c.Edit()
        var b := w.Bytes()
        code: [11]u8 = [0x48, 0x83, 0xEC, 0x28, 0xFF, 0xD1, 0x48, 0x83, 0xC4, 0x28, 0xC3]
        xdata: [8]u8 = [0x01, 0x04, 0x01, 0x00, 0x04, 0x42, 0x00, 0x00]
        pdata: [12]u8 = [0, 0, 0, 0, 11, 0, 0, 0, 64, 0, 0, 0]
        (mut b[0..11]).CopyFrom(code[..])
        (mut b[64..72]).CopyFrom(xdata[..])
        (mut b[80..92]).CopyFrom(pdata[..])
        w.Flush(0, 96)
        w.Done()
        try c.RegisterUnwind(80, 12)
        f := raw.FnFromAddr[fn(fn())](c.Entry(0))
        f(MkPanicCb)
        c.Release()
    }
}
`,
			want: []string{"panic: win64-jit-cb", "backtrace:", "MkPanicCb (app/main.mk)", "0x", "Main (app/main.mk)"},
		},
		{
			name: "fault_in_jit_frame",
			src: `import std.raw
import std.vm

export Main(sys: &System): vm.Error!void {
    unsafe "emit Win64 ABI faulting JIT stub with .xdata and .pdata" {
        var c := try vm.CodeRegion.New(vm.PageSize())
        onerr c.Release()
        var w := try c.Edit()
        var b := w.Bytes()
        // sub rsp, 40; mov rax, [0] (faults at offset 4); add rsp, 40; ret (17 bytes)
        code: [17]u8 = [0x48, 0x83, 0xEC, 0x28, 0x48, 0x8B, 0x04, 0x25, 0, 0, 0, 0, 0x48, 0x83, 0xC4, 0x28, 0xC3]
        xdata: [8]u8 = [0x01, 0x04, 0x01, 0x00, 0x04, 0x42, 0x00, 0x00]
        pdata: [12]u8 = [0, 0, 0, 0, 17, 0, 0, 0, 64, 0, 0, 0]
        (mut b[0..17]).CopyFrom(code[..])
        (mut b[64..72]).CopyFrom(xdata[..])
        (mut b[80..92]).CopyFrom(pdata[..])
        w.Flush(0, 96)
        w.Done()
        try c.RegisterUnwind(80, 12)
        f := raw.FnFromAddr[fn(): u64](c.Entry(0))
        _ = f()
        c.Release()
    }
}
`,
			want: []string{"panic: fault in a code region", "backtrace:", "0x", "Main (app/main.mk)"},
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
			out, status := mkCmd(t, dir, stdDir, "run", ".")
			if status != 101 {
				t.Fatalf("mk run: status %d, want 101\n%s", status, out)
			}
			pos := 0
			for _, sub := range tc.want {
				idx := strings.Index(out[pos:], sub)
				if idx < 0 {
					t.Fatalf("output missing ordered %q after offset %d:\n%s", sub, pos, out)
				}
				pos += idx + len(sub)
			}
		})
	}
}
