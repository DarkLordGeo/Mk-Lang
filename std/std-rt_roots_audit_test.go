// Why: moving-GC verification requires ensuring LLVM -O3 ThinLTO cannot
// CSE/LICM-hoist Root.Get() across relocations, custom vm.Region stacks with
// guard pages switch safely under EnterExternalStack, and linear/borrow errors
// reject Root[T] leaks and dangling borrows at compile time.
//
// What: TestRt_MovingGC50NestedThinLTO, TestRt_MovingGCExternalStackLinux, and
// TestRt_RootScopeNegativeRejections.
//
// How: executes a 50-frame nested moving-GC simulator compiled with --release
// (poisoning old buffers with 0xDEADBEEF_DEADBEEF on every cycle), runs a
// custom rsp assembly switch into an export extern callback, and checks mk check
// diagnostics for Root[T] and ExternalStack violations.

package std

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const movingGCTortureSrc = `import std.raw
import std.runtime
import std.vm

struct GcObj {
    magic: u64
    id: u64
    depth: u64
    payload: u64
}

const ObjMagic: u64 = 0xCAFE_BEEF_1234_0000
const PoisonWord: u64 = 0xDEADBEEF_DEADBEEF
const SpaceBytes: int = 262144

struct GcHeap {
    spaces: [2]*u8
    active: int
    top: int
    prev_top: int
    relocs: u64
}

var ActiveGc: raw.Atomic[uint] = raw.Atomic[uint].New(0)

GcInit(alloc: &Alloc): GcHeap {
    unsafe "Spaces live until caller frees them at end of Main" {
        b0 := alloc.Bytes(SpaceBytes, 16)
        b1 := alloc.Bytes(SpaceBytes, 16)
        if raw.IsNull(b0) || raw.IsNull(b1) {
            Panic("GcInit allocation failed")
        }
        return GcHeap(spaces: [b0, b1], active: 0, top: 0, prev_top: 0, relocs: 0)
    }
}

GcFree(alloc: &Alloc, gc: mut GcHeap) {
    unsafe "spaces[0] and spaces[1] were allocated by GcInit" {
        alloc.FreeBytes(gc.spaces[0], SpaceBytes, 16)
        alloc.FreeBytes(gc.spaces[1], SpaceBytes, 16)
    }
}

GcAlloc(gc: mut GcHeap, id: u64, depth: u64, payload: u64): u64 {
    unsafe "active space has capacity for this torture run" {
        sz := SizeOf[GcObj]()
        if gc.top + sz > SpaceBytes {
            Panic("GcAlloc overflow")
        }
        ptr := raw.PtrCast[u8, GcObj](raw.Offset(gc.spaces[gc.active], gc.top))
        gc.top += sz
        *ptr = GcObj(magic: ObjMagic ^ id, id: id, depth: depth, payload: payload)
        return u64(raw.Addr(ptr))
    }
}

RelocateSlot(slot: mut u64) {
    unsafe "ActiveGc points to active GcHeap during Visit" {
        gc := raw.FromAddr[GcHeap](ActiveGc.Load())
        old_addr := *slot
        if old_addr == 0 {
            return
        }
        old_obj := raw.FromAddr[GcObj](Trunc[uint](old_addr))
        if (*old_obj).magic != (ObjMagic ^ (*old_obj).id) {
            Panic("moving GC saw poisoned or corrupted object during relocation")
        }
        to := 1 - (*gc).active
        sz := SizeOf[GcObj]()
        if (*gc).top + sz > SpaceBytes {
            Panic("to-space overflow")
        }
        dst := raw.PtrCast[u8, GcObj](raw.Offset((*gc).spaces[to], (*gc).top))
        (*gc).top += sz
        *dst = *old_obj
        *slot = u64(raw.Addr(dst))
        (*gc).relocs += 1
    }
}

GcCollectAndPoison(gc: mut GcHeap, rs: &runtime.RootScope) {
    unsafe "single-threaded moving GC torture switches spaces and poisons old buffer" {
        old_space := gc.active
        old_words := (gc.top + 7) / 8
        gc.prev_top = gc.top
        gc.top = 0
        ActiveGc.Store(raw.Addr(raw.OfMut(gc)))
        rs.Visit(RelocateSlot)
        ActiveGc.Store(0)
        gc.active = 1 - old_space
        // Poison entire prior live slice with 0xDEADBEEF_DEADBEEF so any stale
        // register/CSE/LICM cached Root pointer traps on read.
        wp := raw.PtrCast[u8, u64](gc.spaces[old_space])
        for i in 0..old_words {
            raw.Write(raw.Offset(wp, i), PoisonWord)
        }
    }
}

CheckObjAddr(addr: u64, id: u64, depth: u64, payload: u64) {
    unsafe "addr must point to active space, never poisoned old space" {
        p := raw.FromAddr[GcObj](Trunc[uint](addr))
        obj := *p
        if obj.magic == PoisonWord {
            Panic("optimizer hoisted stale Root handle across GC relocation (saw 0xDEADBEEF)")
        }
        if obj.magic != (ObjMagic ^ id) || obj.id != id || obj.depth != depth || obj.payload != payload {
            Panic("Root handle payload mismatch after GC relocation")
        }
    }
}

Nest50(gc: mut GcHeap, rs: &runtime.RootScope, depth: u64, salt: u64): u64 {
    id1 := (depth * 2) + 1 + salt
    id2 := (depth * 2) + 2 + salt
    p1 := (depth + 1) *% 0x1020_3040_5060_7081 +% salt
    p2 := (depth + 1) *% 0x9988_7766_5544_3321 ^ salt

    var r1 := rs.Push(GcAlloc(gc, id1, depth, p1))
    defer r1.Pop()
    var r2 := rs.Push(GcAlloc(gc, id2, depth, p2))
    defer r2.Pop()

    // Read before GC, trigger full moving GC + 0xDEADBEEF poison, then read AGAIN
    // so any CSE/LICM hoisting of r1.Get() or r2.Get() into a register fails.
    CheckObjAddr(r1.Get(), id1, depth, p1)
    GcCollectAndPoison(gc, rs)
    CheckObjAddr(r1.Get(), id1, depth, p1)
    CheckObjAddr(r2.Get(), id2, depth, p2)

    p2_new := p2 +% 17
    r2.Set(GcAlloc(gc, id2, depth, p2_new))
    GcCollectAndPoison(gc, rs)
    CheckObjAddr(r2.Get(), id2, depth, p2_new)

    var sub: u64 = 0
    if depth + 1 < 50 {
        sub = Nest50(gc, rs, depth + 1, salt)
    }

    // Check again after 50 deeper levels executed ~100 more moving GC cycles.
    CheckObjAddr(r1.Get(), id1, depth, p1)
    CheckObjAddr(r2.Get(), id2, depth, p2_new)
    unsafe "reads live payload after child frames relocated this frame's roots" {
        o1 := *raw.FromAddr[GcObj](Trunc[uint](r1.Get()))
        o2 := *raw.FromAddr[GcObj](Trunc[uint](r2.Get()))
        return (sub +% o1.payload +% o2.payload) ^ u64(depth + 1)
    }
}

struct ExtArg {
    expect_lo: uint
    expect_hi: uint
    salt: u64
    out_sum: u64
    ok: bool
}

export extern ExtMovingGcEntry(arg: uint): uint {
    unsafe "arg points to ExtArg alive across external-stack callback" {
        ea := raw.FromAddr[ExtArg](arg)
        b := runtime.StackBounds()
        if b.lo != (*ea).expect_lo || b.hi != (*ea).expect_hi || runtime.StackRemaining() == 0 {
            return 1
        }
        if io := runtime.TaskIo() {
            io.Yield() else { return 2 }
        }
        var rs := runtime.RootScope.NewWithSlab(8)
        defer rs.Free()
        // Trigger local RootScope + Visit inside external-stack callback.
        var r := rs.Push(u64(0x1122_3344_5566_7788 ^ (*ea).salt))
        defer r.Pop()
        rs.Visit(fn(slot: mut u64) {
            *slot = *slot +% 0x1010_1010_1010_1010
        })
        (*ea).out_sum = r.Get()
        (*ea).ok = true
        return 0
    }
}

SwitchAndCall(new_sp: uint, fn_addr: uint, arg: uint): uint {
    var out: uint = 0
    if Target.arch == Arch.X64 {
        unsafe "16-byte aligned custom vm.Region stack switch supporting Win64 + SysV ABIs" {
            asm("push rbx\nmov rbx, rsp\nmov rsp, r8\nsub rsp, 32\nmov rdi, rdx\nmov rcx, rdx\ncall r9\nmov rsp, rbx\npop rbx",
                in("r8") new_sp, in("r9") fn_addr, in("rdx") arg, out("rax") out, out("rdi") _, out("rcx") _, clobber_abi("C"))
        }
    } else if Target.arch == Arch.Arm64 {
        var x := arg
        unsafe "16-byte aligned custom vm.Region stack switch on arm64" {
            asm("sub sp, sp, #16\nstr x19, [sp]\nmov x19, sp\nmov sp, x2\nblr x1\nmov sp, x19\nldr x19, [sp]\nadd sp, sp, #16",
                inout("x0") x, in("x1") fn_addr, in("x2") new_sp, clobber_abi("C"))
        }
        out = x
    }
    return out
}

export Main(sys: &System): vm.Error!void {
    salt: u64 = if sys.args.Len() > 1 { 0x1234 } else { 0x55AA }

    // 1. 50-level nested RootScope moving-GC torture under ThinLTO -O3.
    var rs := runtime.RootScope.NewWithSlab(16)
    defer rs.Free()
    var gc := GcInit(sys.heap.Alloc())
    defer GcFree(sys.heap.Alloc(), mut gc)
    got_sum := Nest50(mut gc, &rs, 0, salt)
    if got_sum == 0 || gc.relocs < 4500 {
        Panic("insufficient moving-GC relocations executed across 50 nested frames")
    }

    // 2. Custom rsp switch using a vm.Region stack with a hardware guard page.
    unsafe "vm.Region reserve/commit/protect and EnterExternalStack are unsafe" {
        ps := vm.PageSize()
        var stk := try vm.Reserve(16 * ps, ps)
        onerr stk.Release()
        try stk.Commit(0, 16 * ps)
        try stk.Protect(0, ps, vm.Prot.None)
        lo := stk.Base() + Trunc[uint](ps)
        hi := stk.Base() + Trunc[uint](16 * ps)
        top := hi & ~Trunc[uint](15)

        var ea := ExtArg(expect_lo: lo, expect_hi: hi, salt: salt, out_sum: 0, ok: false)
        var f: fn(uint): uint = ExtMovingGcEntry
        fn_addr := raw.Read(raw.PtrCast[fn(uint): uint, uint](raw.Of(&f)))
        var rc: uint = 99
        runtime.WithExternalStack(lo, hi, fn() {
            rc = SwitchAndCall(top, fn_addr, raw.Addr(raw.OfMut(mut ea)))
        })
        stk.Release()
        if rc != 0 || !ea.ok || ea.out_sum != ((0x1122_3344_5566_7788 ^ salt) +% 0x1010_1010_1010_1010) {
            Panic("custom vm.Region external stack callback verification failed")
        }
    }
}
`

func writeMovingGCPkg(t *testing.T, target string) (string, string, string) {
	t.Helper()
	root, stdDir := missStd(t)
	man := `const Package = pkg.Package(
    name: "movinggc",
    bins: [pkg.Bin(name: "movinggc", root: "app", link_script: "", cpu: "", subsystem: "console")],
    deps: [],
    c_sources: [],
    c_imports: [],
    asm_sources: [],
    targets: [],
    unsafe_modules: ["app"],
    links: [],
)
`
	dir := filepath.Join(root, "pkg")
	if err := os.MkdirAll(filepath.Join(dir, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pkg.mk"), []byte(man), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app", "main.mk"), []byte(movingGCTortureSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "movinggc-release")
	if strings.Contains(target, "windows") {
		exe += ".exe"
	}
	if out, st := mkCmd(t, dir, stdDir, "build", "--release", "--target", target, "-o", exe, "."); st != 0 {
		if strings.Contains(out, "no usable LLVM") {
			t.Skipf("needs LLVM toolchain: %s", out)
		}
		t.Fatalf("mk build --release (%s): %d\n%s", target, st, out)
	}
	return dir, stdDir, exe
}

func TestRt_MovingGC50NestedThinLTO(t *testing.T) {
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		t.Skip("custom rsp switch requires amd64 or arm64")
	}
	target := "x86_64-windows"
	if runtime.GOOS != "windows" {
		target = "x86_64-linux"
	}
	_, _, exe := writeMovingGCPkg(t, target)
	for _, nc := range []string{"1", "4"} {
		r := runNativeWithEnv(t, exe, []string{"MK_CARRIERS=" + nc})
		if r.code != 0 {
			t.Fatalf("--release ThinLTO MK_CARRIERS=%s: exit %d\nstderr:\n%s", nc, r.code, r.stderr)
		}
	}
}

func TestRt_MovingGCExternalStackLinux(t *testing.T) {
	linuxGate(t)
	dir, _, exe := writeMovingGCPkg(t, "x86_64-linux")
	script := linuxScratchSh("cp '"+rtsWSLPath(exe)+"' \"$MK_LINUX_TMP/gc\" && chmod +x \"$MK_LINUX_TMP/gc\" && MK_CARRIERS=1 \"$MK_LINUX_TMP/gc\" && MK_CARRIERS=4 \"$MK_LINUX_TMP/gc\"") +
		"echo \"EXIT=$s\"; exit \"$s\"\n"
	out := linuxRunScript(t, dir, "run_movinggc.sh", script, 120*time.Second)
	if !strings.Contains(out, "EXIT=0") {
		t.Fatalf("Linux moving GC + vm.Region external stack failed:\n%s", out)
	}
}

func TestRt_RootScopeNegativeRejections(t *testing.T) {
	root, stdDir := missStd(t)
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "double_pop",
			src: `import std.runtime

export Main(sys: &System) {
    _ = sys
    var rs := runtime.RootScope.New()
    defer rs.Free()
    var r := rs.Push(u64(7))
    r.Pop()
    r.Pop()
}
`,
			want: "E0401",
		},
		{
			name: "return_root_past_scope",
			src: `import std.runtime

BadMake(): runtime.Root[u64] {
    var rs := runtime.RootScope.New()
    defer rs.Free()
    return rs.Push(u64(9))
}

export Main(sys: &System) {
    _ = sys
    var r := BadMake()
    r.Pop()
}
`,
			want: "E0503",
		},
		{
			name: "branch_leaked_external_stack",
			src: `import std.runtime

export Main(sys: &System) {
    var ext := runtime.EnterExternalStack(0x1000, 0x2000)
    if sys.args.Len() > 1 {
        ext.Leave()
    }
}
`,
			want: "E0402",
		},
		{
			name: "branch_leaked_root",
			src: `import std.runtime

export Main(sys: &System) {
    var rs := runtime.RootScope.New()
    defer rs.Free()
    var r := rs.Push(u64(42))
    if sys.args.Len() > 1 {
        return
    }
    r.Pop()
}
`,
			want: "E0402",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := filepath.Join(root, tc.name+".mk")
			if err := os.WriteFile(f, []byte(tc.src), 0o644); err != nil {
				t.Fatal(err)
			}
			out, st := mkCmd(t, root, stdDir, "check", f)
			if st == 0 || !strings.Contains(out, tc.want) {
				t.Fatalf("case %s: status %d, want %s\n%s", tc.name, st, tc.want, out)
			}
		})
	}
}
