// Why: RootScope/Root[T] must enforce compile-time linear and borrow scoping
// (E0402/E0503) plus LIFO/Visit panics, and EnterExternalStack/active-carrier
// fallback must route real export-extern callbacks, SystemStack/SystemStackDone,
// and fault filters on custom stacks without spawning rogue tasks.
//
// What: TestRt_RootScopeLinearAndBorrowEdges, TestRt_RootScopeRuntimePanics,
// TestRt_RootAndExternalStackCallbacks, and TestRt_RootsCrossTargetCheck.
//
// How: runs mk check on linear/borrow edge programs and, for a package whose
// app module may hold unsafe (Visit needs it), across every hosted target;
// builds such a package and runs its runtime panic cases; and builds a package
// with an export extern callback, bodiless extern memcmp, and fault filter
// invoked from a switched heap stack under MK_CARRIERS=1 in dev and release.

package std

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRt_RootScopeLinearAndBorrowEdges(t *testing.T) {
	root, stdDir := missStd(t)
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "leaked_root",
			src: `import std.runtime

export Main(sys: &System) {
    _ = sys
    var rs := runtime.RootScope.New()
    defer rs.Free()
    var r := rs.Push(u64(1))
    _ = r.Get()
}
`,
			want: "E0402",
		},
		{
			name: "leaked_root_branch",
			src: `import std.runtime

export Main(sys: &System) {
    var rs := runtime.RootScope.New()
    defer rs.Free()
    var r := rs.Push(u64(1))
    if sys.args.Len() > 1 {
        r.Pop()
        return
    }
}
`,
			want: "E0402",
		},
		{
			name: "leaked_root_scope",
			src: `import std.runtime

export Main(sys: &System) {
    _ = sys
    var rs := runtime.RootScope.New()
    _ = rs.Len()
}
`,
			want: "E0402",
		},
		{
			name: "leaked_external_stack",
			src: `import std.runtime

export Main(sys: &System) {
    _ = sys
    _ = runtime.EnterExternalStack(0, 0)
}
`,
			want: "E0402",
		},
		{
			name: "free_scope_while_root_live",
			src: `import std.runtime

export Main(sys: &System) {
    _ = sys
    var rs := runtime.RootScope.New()
    var r := rs.Push(u64(1))
    rs.Free()
    r.Pop()
}
`,
			want: "E0503",
		},
		{
			name: "oversized_root_value",
			src: `import std.runtime

export Main(sys: &System) {
    _ = sys
    var rs := runtime.RootScope.New()
    defer rs.Free()
    var v: [2]u64 = [1, 2]
    var r := rs.Push(v)
    defer r.Pop()
}
`,
			want: "E0706",
		},
		{
			name: "zero_sized_root_value",
			src: `import std.runtime

export Main(sys: &System) {
    _ = sys
    var rs := runtime.RootScope.New()
    defer rs.Free()
    var v: [0]u8 = []
    var r := rs.Push(v)
    defer r.Pop()
}
`,
			want: "E0706",
		},
		{
			name: "valid_lifo_and_external",
			src: `import std.runtime

export Main(sys: &System) {
    _ = sys
    var rs := runtime.RootScope.New()
    defer rs.Free()
    var r1 := rs.Push(u64(1))
    defer r1.Pop()
    var r2 := rs.Push(u64(2))
    defer r2.Pop()
    var ext := runtime.EnterExternalStack(0, 0)
    defer ext.Leave()
}
`,
			want: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file := tc.name + ".mk"
			if err := os.WriteFile(filepath.Join(root, file), []byte(tc.src), 0o644); err != nil {
				t.Fatal(err)
			}
			out, status := mkCmd(t, root, stdDir, "check", file)
			if tc.want == "" {
				if status != 0 {
					t.Fatalf("mk check %s: status %d\n%s", file, status, out)
				}
				return
			}
			if status == 0 || !strings.Contains(out, tc.want) {
				t.Errorf("mk check %s: status %d, want %s\n%s", file, status, tc.want, out)
			}
		})
	}
}

func TestRt_RootScopeRuntimePanics(t *testing.T) {
	t.Parallel()
	src := `import std.runtime

export Main(sys: &System) {
    if sys.args.Len() < 2 {
        return
    }
    mode := sys.args[1]
    if mode == "lifo" {
        var rs := runtime.RootScope.New()
        defer rs.Free()
        var r1 := rs.Push(u64(1))
        var r2 := rs.Push(u64(2))
        r1.Pop()
        r2.Pop()
        return
    }
    if mode == "slab0" {
        var rs := runtime.RootScope.NewWithSlab(0)
        defer rs.Free()
        return
    }
    if mode == "revisit" {
        var rs := runtime.RootScope.New()
        defer rs.Free()
        var r := rs.Push(u64(1))
        defer r.Pop()
        unsafe "the visitor writes no slot" {
            rs.Visit(fn(slot: mut u64) {
                _ = slot
                unsafe "the inner visitor writes no slot" {
                    rs.Visit(fn(inner: mut u64) {
                        _ = inner
                    })
                }
            })
        }
        return
    }
    if mode == "visitpush" {
        var rs := runtime.RootScope.New()
        defer rs.Free()
        var r := rs.Push(u64(1))
        defer r.Pop()
        unsafe "the visitor writes no slot" {
            rs.Visit(fn(slot: mut u64) {
                _ = slot
                var r2 := rs.Push(u64(2))
                r2.Pop()
            })
        }
        return
    }
    if mode == "badbounds1" {
        var ext := runtime.EnterExternalStack(0x2000, 0x1000)
        defer ext.Leave()
        return
    }
    if mode == "badbounds2" {
        var ext := runtime.EnterExternalStack(0x1000, 0)
        defer ext.Leave()
        return
    }
}
`
	root := t.TempDir()
	stdDir := ""
	if !mkIsInternal(t) {
		stdDir = copyStd(t, root, nil)
	}
	dir := rootsWritePkg(t, root, `"src/app"`, map[string]string{"app": src})
	exe := filepath.Join(dir, "rootpanics")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	if out, status := mkCmd(t, dir, stdDir, "build", "-o", exe, "."); status != 0 {
		if strings.Contains(out, "no usable LLVM") {
			t.Skipf("needs the LLVM toolchain: %s", out)
		}
		t.Fatalf("mk build: status %d\n%s", status, out)
	}
	cases := []struct {
		mode string
		want string
	}{
		{"lifo", "runtime.Root.Pop: roots must be popped in LIFO order"},
		{"slab0", "runtime.RootScope.NewWithSlab: slab_slots must be positive"},
		{"revisit", "runtime.RootScope.Visit: re-entrant Visit"},
		{"visitpush", "runtime.RootScope.Push: cannot push while Visit is active"},
		{"badbounds1", "runtime.EnterExternalStack: invalid stack bounds"},
		{"badbounds2", "runtime.EnterExternalStack: invalid stack bounds"},
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			r := runNative(t, exe, "", tc.mode)
			if r.code != 101 || !strings.Contains(r.stderr, tc.want) {
				t.Errorf("mode %s: exit %d, want 101 with %q\nstderr:\n%s", tc.mode, r.code, tc.want, r.stderr)
			}
		})
	}
}

func TestRt_RootAndExternalStackCallbacks(t *testing.T) {
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		t.Skip("custom stack asm switch requires x86_64 or arm64")
	}
	root, stdDir := missStd(t)
	man := `const Package = pkg.Package(
    name: "extcb",
    bins: [pkg.Bin(name: "extcb", root: "app", link_script: "", cpu: "", subsystem: "console")],
    deps: [],
    c_sources: [],
    c_imports: [],
    asm_sources: [],
    targets: [],
    unsafe_modules: ["app"],
    links: [],
)
`
	src := `import std.raw
import std.runtime
import std.vm

extern memcmp(a: uint, b: uint, n: uint): i32

struct CbResult {
    has_io: bool
    lo: uint
    hi: uint
    rem: uint
    root_val: u64
    cmp_ok: bool
    yield_ok: bool
}

var CbCalls: raw.Atomic[i64] = raw.Atomic[i64].New(0)
var FaultsSeen: raw.Atomic[i64] = raw.Atomic[i64].New(0)

// NullLoad reads address 0 (7 bytes on x86_64) then returns 0x1234.
const NullLoad: [8]u8 = [0x8B, 0x04, 0x25, 0x00, 0x00, 0x00, 0x00, 0xC3]

NullFilter(ctx: &runtime.FaultContext): runtime.FaultAction {
    if ctx.Kind() != runtime.FaultKind.Access || ctx.Addr() != 0 {
        return runtime.FaultAction.Pass
    }
    _ = FaultsSeen.Add(1)
    var c := *ctx
    c.SetReg(0, 0x1234)
    c.SetPc(c.Pc() + 7)
    return runtime.FaultAction.Resume(ctx: c)
}

export extern ExtCallback(arg: uint): uint {
    _ = CbCalls.Add(1)
    unsafe "arg points to caller CbResult alive for this synchronous callback" {
        res := raw.FromAddr[CbResult](arg)
        b := runtime.StackBounds()
        (*res).lo = b.lo
        (*res).hi = b.hi
        (*res).rem = runtime.StackRemaining()
        if io := runtime.TaskIo() {
            (*res).has_io = true
            io.Yield() else {
                (*res).yield_ok = false
                return 0
            }
            (*res).yield_ok = true
        } else {
            (*res).has_io = false
            (*res).yield_ok = false
        }
        var rs := runtime.RootScope.NewWithSlab(2)
        defer rs.Free()
        var r := rs.Push(u64(500))
        defer r.Pop()
        rs.Visit(fn(slot: mut u64) {
            *slot = *slot + 77
        })
        (*res).root_val = r.Get()

        // Invoke a bodiless extern outside std (SystemStack + SystemStackDone)
        // directly from the custom external stack, then verify TaskIo still resolves.
        var x: [8]u8 = [1, 2, 3, 4, 5, 6, 7, 8]
        var y: [8]u8 = [1, 2, 3, 4, 5, 6, 7, 9]
        cmp := memcmp(raw.Addr(raw.Data(x[..])), raw.Addr(raw.Data(y[..])), 8)
        if cur_io := runtime.TaskIo() {
            _ = cur_io
            (*res).cmp_ok = cmp < 0
        } else {
            (*res).cmp_ok = false
        }
        return Trunc[uint]((*res).root_val)
    }
}

CallOnCustomStack(new_sp: uint, fn_addr: uint, arg: uint): uint {
    var out: uint = 0
    if Target.arch == Arch.X64 {
        unsafe "switches SP to 16-byte aligned custom stack and calls C ABI fn_addr(arg)" {
            asm("push rbx\nmov rbx, rsp\nmov rsp, r8\nsub rsp, 32\nmov rdi, rdx\nmov rcx, rdx\ncall r9\nmov rsp, rbx\npop rbx",
                in("r8") new_sp, in("r9") fn_addr, in("rdx") arg, out("rax") out, out("rdi") _, out("rcx") _, clobber_abi("C"))
        }
    } else if Target.arch == Arch.Arm64 {
        var x := arg
        unsafe "switches SP to 16-byte aligned custom stack and calls C ABI fn_addr(arg)" {
            asm("sub sp, sp, #16\nstr x19, [sp]\nmov x19, sp\nmov sp, x2\nblr x1\nmov sp, x19\nldr x19, [sp]\nadd sp, sp, #16",
                inout("x0") x, in("x1") fn_addr, in("x2") new_sp, clobber_abi("C"))
        }
        out = x
    }
    return out
}

export extern ExtCodeProbe(code_addr: uint): uint {
    unsafe "code_addr points to flushed NullLoad machine code in CodeRegion" {
        var f: fn(): u32 = raw.FnFromAddr[fn(): u32](code_addr)
        return uint(f())
    }
}

RunSwitch(top: uint, res_addr: uint): uint {
    var f: fn(uint): uint = ExtCallback
    var fn_addr: uint = 0
    unsafe "f is the export extern thunk address" {
        fn_addr = raw.Read(raw.PtrCast[fn(uint): uint, uint](raw.Of(&f)))
    }
    return CallOnCustomStack(top, fn_addr, res_addr)
}

export Main(sys: &System): int {
    _ = sys
    if Target.arch == Arch.X64 {
        unsafe "AddFaultFilter is unsafe only" {
            _ = runtime.AddFaultFilter(NullFilter)
        }
    }
    stack_size := 65536
    alloc := sys.heap.Alloc()
    var mem := raw.Null[u8]()
    unsafe "Bytes allocates a 16-byte aligned 64 KiB custom stack buffer" {
        mem = alloc.Bytes(stack_size, 16)
    }
    Assert(!raw.IsNull(mem))
    defer {
        unsafe "mem was allocated by alloc.Bytes(stack_size, 16)" {
            alloc.FreeBytes(mem, stack_size, 16)
        }
    }
    lo := raw.Addr(mem)
    hi := lo + Trunc[uint](stack_size)
    top := hi & ~Trunc[uint](15)

    // 1. Registered custom stack: export extern thunk must not spawn rogue task,
    // Yield and SystemStack/SystemStackDone must keep TaskIo/StackBounds intact.
    var r1 := CbResult(has_io: false, lo: 0, hi: 0, rem: 0, root_val: 0, cmp_ok: false, yield_ok: false)
    runtime.WithExternalStack(lo, hi, fn() {
        got1 := RunSwitch(top, raw.Addr(raw.OfMut(mut r1)))
        Assert(got1 == 577)
        // Call again after SystemStackDone returned to the external stack.
        var r2 := CbResult(has_io: false, lo: 0, hi: 0, rem: 0, root_val: 0, cmp_ok: false, yield_ok: false)
        got2 := RunSwitch(top, raw.Addr(raw.OfMut(mut r2)))
        Assert(got2 == 577)
        Assert(r2.has_io && r2.cmp_ok && r2.yield_ok && r2.lo == lo && r2.hi == hi && r2.rem > 0)

        if Target.arch == Arch.X64 {
            unsafe "NullLoad is a small machine-code stub testing FaultOwnerHook on external stack" {
                var code := vm.CodeRegion.New(4096).Must()
                defer code.Release()
                var w := code.Edit().Must()
                (mut w.Bytes()[0..8]).CopyFrom(NullLoad[..])
                w.Flush(0, 8)
                w.Done()
                var fp: fn(uint): uint = ExtCodeProbe
                fp_addr := raw.Read(raw.PtrCast[fn(uint): uint, uint](raw.Of(&fp)))
                v := CallOnCustomStack(top, fp_addr, code.Entry(0))
                Assert(v == 0x1234 && FaultsSeen.Load() == 1)
            }
        }
    })
    Assert(r1.has_io && r1.cmp_ok && r1.yield_ok && r1.lo == lo && r1.hi == hi && r1.rem > 0)

    // 2. Unregistered custom stack fallback (no EnterExternalStack).
    var r3 := CbResult(has_io: false, lo: 1, hi: 1, rem: 1, root_val: 0, cmp_ok: false, yield_ok: false)
    got3 := RunSwitch(top, raw.Addr(raw.OfMut(mut r3)))
    Assert(got3 == 577)
    Assert(r3.has_io && r3.cmp_ok && r3.yield_ok && r3.lo == 0 && r3.hi == 0 && r3.rem == 0)
    Assert(CbCalls.Load() == 3)
    return 0
}
`
	dir := filepath.Join(root, "pkg")
	if err := os.MkdirAll(filepath.Join(dir, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pkg.mk"), []byte(man), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app", "main.mk"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, prof := range []string{"dev", "release"} {
		t.Run(prof, func(t *testing.T) {
			exe := filepath.Join(dir, "extcb-"+prof)
			if runtime.GOOS == "windows" {
				exe += ".exe"
			}
			args := []string{"build", "-o", exe, "."}
			if prof == "release" {
				args = []string{"build", "-release", "-o", exe, "."}
			}
			if out, status := mkCmd(t, dir, stdDir, args...); status != 0 {
				if strings.Contains(out, "no usable LLVM") {
					t.Skipf("needs the LLVM toolchain: %s", out)
				}
				t.Fatalf("mk build %s: status %d\n%s", prof, status, out)
			}
			r := runNativeWithEnv(t, exe, []string{"MK_CARRIERS=1"})
			if r.code != 0 {
				t.Fatalf("%s MK_CARRIERS=1: exit %d\nstdout:\n%s\nstderr:\n%s", prof, r.code, r.stdout, r.stderr)
			}
			rMulti := runNativeWithEnv(t, exe, []string{"MK_CARRIERS=4"})
			if rMulti.code != 0 {
				t.Fatalf("%s MK_CARRIERS=4: exit %d\nstdout:\n%s\nstderr:\n%s", prof, rMulti.code, rMulti.stdout, rMulti.stderr)
			}
		})
	}
}

func runNativeWithEnv(t *testing.T, exe string, env []string) nativeRun {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), runTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe)
	cmd.Dir = filepath.Dir(exe)
	cmd.Env = append(os.Environ(), env...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	r := nativeRun{stdout: out.String(), stderr: errb.String()}
	if ctx.Err() != nil {
		t.Fatalf("%s: killed after %s\nstdout:\n%s\nstderr:\n%s", filepath.Base(exe), runTimeout, r.stdout, r.stderr)
	}
	if ee, ok := err.(*exec.ExitError); ok {
		r.code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRt_RootsCrossTargetCheck(t *testing.T) {
	root, stdDir := missStd(t)
	src := `import std.runtime

export Main(sys: &System) {
    _ = sys
    var rs := runtime.RootScope.NewWithSlab(8)
    defer rs.Free()
    var r := rs.Push(u64(42))
    defer r.Pop()
    unsafe "every slot of rs holds a u64 handle, not an address" {
        rs.Visit(fn(slot: mut u64) {
            *slot = *slot + 1
        })
    }
    r.Set(r.Get() + 1)
    var ext := runtime.EnterExternalStack(0x1000, 0x2000)
    defer ext.Leave()
    runtime.WithExternalStack(0, 0, fn() {
        _ = runtime.StackBounds()
        _ = runtime.StackRemaining()
    })
}
`
	dir := rootsWritePkg(t, root, `"src/app"`, map[string]string{"app": src})
	for _, target := range []string{
		"x86_64-windows",
		"x86_64-linux",
		"aarch64-linux",
		"aarch64-macos",
		"x86_64-macos",
		"x86_64-nutshell",
		"aarch64-nutshell",
	} {
		t.Run(target, func(t *testing.T) {
			if out, status := mkCmd(t, dir, stdDir, "check", "--target", target, "."); status != 0 {
				t.Errorf("mk check --target %s failed (%d):\n%s", target, status, out)
			}
		})
	}
}
