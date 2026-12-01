// Why: post-integration runtime auditing requires dedicated multi-angle stress,
// optimizer-torture, negative compile-time, and cross-platform concurrency
// verification across scheduler monitor, lock-free heap, sans-runtime
// multi-library isolation, and moving-GC RootScope/ExternalStack invariants.
//
// What: TestRt_MonitorStrandedTaskAnd100Seeds,
// TestRt_Heap500kCrossCarrierStress, TestRt_Heap500kCrossCarrierStressLinux,
// TestRt_SansRuntimeMultiLibConcurrent, TestRt_SansRuntimeMultiLibConcurrentLinux,
// TestRt_MovingGC50NestedThinLTO, TestRt_MovingGCExternalStackLinux, and
// TestRt_RootScopeNegativeRejections.
//
// How: builds self-contained Mk packages and C host harnesses in temporary
// directories against copied/live std trees, executing dev and --release
// (ThinLTO -O3) binaries on Windows and via WSL scratch scripts under MK_LINUX=1.

package std

import (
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

func auditToolsDir(t *testing.T) string {
	t.Helper()
	if env := os.Getenv("MK_LLVM"); env != "" {
		return env
	}
	if p, err := exec.LookPath("clang"); err == nil {
		return filepath.Dir(p)
	}
	for _, cand := range []string{
		`C:\Program Files\LLVM\bin`,
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "LLVM", "bin"),
	} {
		if cand != "" {
			if _, err := os.Stat(filepath.Join(cand, "clang.exe")); err == nil {
				return cand
			}
		}
	}
	t.Skip("clang / LLVM tools not found")
	return ""
}

func runToolOut(t *testing.T, dir, exe string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("%s timed out:\n%s", filepath.Base(exe), out)
	}
	if err != nil {
		t.Fatalf("%s %v failed: %v\n%s", filepath.Base(exe), args, err, out)
	}
	return string(out)
}

func TestRt_MonitorStrandedTaskAnd100Seeds(t *testing.T) {
	root, stdDir := missStd(t)
	cHold := `void mk_audit_hold_enter(volatile unsigned int *flag) {
    while (__atomic_load_n(flag, __ATOMIC_SEQ_CST) == 0u) {
#if defined(__x86_64__) || defined(_M_X64)
        __asm__ volatile("pause" ::: "memory");
#else
        __asm__ volatile("" ::: "memory");
#endif
    }
}

void mk_audit_hold_release(volatile unsigned int *flag) {
    __atomic_store_n(flag, 1u, __ATOMIC_SEQ_CST);
}
`
	man := `const Package = pkg.Package(
    name: "monrescue",
    bins: [pkg.Bin(name: "monrescue", root: "app", link_script: "", cpu: "", subsystem: "console")],
    deps: [],
    c_sources: [pkg.CSource(path: "lib/c_hold.c", flags: [])],
    c_imports: [],
    asm_sources: [],
    targets: [],
    unsafe_modules: ["app"],
    links: [],
)
`
	mkSrc := `import std.raw
import std.sim
import std.time

extern mk_audit_hold_enter(flag: uint)
extern mk_audit_hold_release(flag: uint)

SiblingWorker(gate_addr: uint, sib_done: &raw.Atomic[u32]) {
    unsafe "gate_addr outlives task scope" {
        mk_audit_hold_release(gate_addr)
    }
    _ = sib_done.Add(1)
}

YielderWorker(io: Io, sib_done: &raw.Atomic[u32]) {
    var spins: u64 = 0
    for sib_done.Load() == 0 {
        io.Yield() else {}
        spins += 1
        if spins > 20_000_000 {
            Panic("YielderWorker timed out waiting for rescued sibling task")
        }
    }
}

BlockerWorker(io: Io, gate: &raw.Atomic[u32], sib_done: &raw.Atomic[u32]) {
    // Yielder starts on another carrier; spawn sibling into this carrier's
    // local queue right before entering synchronous blocking C extern.
    io.Sleep(time.Millis(2)) else {}
    scope inner := io.Scope() {
        unsafe "gate pointer outlives inner scope" {
            inner.go SiblingWorker(raw.Addr(raw.Of(gate)), sib_done)
        }
        unsafe "enters SystemStack with gate cleared; SiblingWorker releases it" {
            mk_audit_hold_enter(raw.Addr(raw.Of(gate)))
        }
    }
}

PctWorker(io: Io, ch: &Chan[u64], id: u64, log_sum: &raw.Atomic[u64]) {
    for step in 0..8 {
        io.Yield() else {}
        if (step % 3) == Trunc[int](id % 3) {
            io.Sleep(time.Millis(1)) else {}
        }
        v := ((id + 1) * 100) + Trunc[u64](step)
        ch.Send(io, v) else {}
        got := log_sum.Load()
        log_sum.Store((got *% 1315423911) ^ v)
    }
}

RunOnePctSeed(a: &Arena, seed: u64): u64 {
    var simw := sim.Sim.New(a, seed) else {
        Panic("sim.Sim.New failed")
        return 0
    }
    defer simw.Free()
    sio := simw.Io()
    var ch := Chan[u64].New(a.Alloc(), 2) else {
        Panic("Chan.New failed")
        return 0
    }
    sum := raw.Atomic[u64].New(seed ^ 0x9E37_79B9_7F4A_7C15)
    acc := raw.Atomic[u64].New(0)
    scope s := sio.Scope() {
        for id in 0..4 {
            s.go PctWorker(sio, &ch, Trunc[u64](id), &sum)
        }
        for _ in 0..32 {
            v := ch.Recv(sio) else {
                Panic("Chan.Recv failed")
                break
            }
            cur := acc.Load()
            acc.Store((cur *% 16777619) ^ v)
        }
    }
    return sum.Load() ^ acc.Load()
}

export Main(sys: &System) {
    // Part A: 100-seed deterministic PCT schedule verification.
    var scratch := Arena.New(sys.heap).Must()
    defer scratch.Free()
    var prev: u64 = 0
    var diff_count: int = 0
    for seed in 0..100 {
        h1 := RunOnePctSeed(&scratch, Trunc[u64](seed))
        scratch.Reset()
        h2 := RunOnePctSeed(&scratch, Trunc[u64](seed))
        scratch.Reset()
        if h1 != h2 {
            Panic("PCT seed replay diverged")
        }
        if seed > 0 && h1 != prev {
            diff_count += 1
        }
        prev = h1
    }
    if diff_count < 8 {
        Panic("PCT 100-seed runs collapsed to too few schedules")
    }

    // Part B: Stranded task on stuck in_extern carrier while sibling yields.
    for _ in 0..10 {
        var gate := raw.Atomic[u32].New(0)
        var sib_done := raw.Atomic[u32].New(0)
        scope outer := sys.io.Scope() {
            outer.go YielderWorker(sys.io, &sib_done)
            outer.go BlockerWorker(sys.io, &gate, &sib_done)
        }
        if sib_done.Load() != 1 || gate.Load() != 1 {
            Panic("stranded sibling task did not finish")
        }
    }
}
`
	dir := filepath.Join(root, "pkg")
	if err := os.MkdirAll(filepath.Join(dir, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pkg.mk"), []byte(man), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lib", "c_hold.c"), []byte(cHold), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app", "main.mk"), []byte(mkSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, prof := range []string{"dev", "release"} {
		t.Run(prof, func(t *testing.T) {
			exe := filepath.Join(dir, "monrescue-"+prof)
			if runtime.GOOS == "windows" {
				exe += ".exe"
			}
			args := []string{"build", "-o", exe, "."}
			if prof == "release" {
				args = []string{"build", "--release", "-o", exe, "."}
			}
			if out, st := mkCmd(t, dir, stdDir, args...); st != 0 {
				if strings.Contains(out, "no usable LLVM") {
					t.Skipf("needs LLVM toolchain: %s", out)
				}
				t.Fatalf("mk build %s (%d):\n%s", prof, st, out)
			}
			for _, nc := range []string{"1", "2"} {
				r := runNativeWithEnv(t, exe, []string{"MK_CARRIERS=" + nc})
				if r.code != 0 {
					t.Fatalf("%s MK_CARRIERS=%s: exit %d\nstdout:\n%s\nstderr:\n%s", prof, nc, r.code, r.stdout, r.stderr)
				}
			}
		})
	}
}

const heapStressFixture = `import std.rt

export Alloc(n: int, align: int): *u8 {
    return rt.HeapAlloc(n, align)
}

export Free(p: *u8, n: int, align: int) {
    rt.HeapFree(p, n, align)
}

export Segments(): int {
    return rt.HeapSegments()
}

export Trim(): bool {
    return rt.TrimHeap()
}
`

const heapStressMain = `import std.raw
import std.rtaudit

const Pairs: int = 4
const Waves: int = 5
const ItemsPerPairWave: int = 25_000 // 4 * 5 * 25,000 = 500,000 allocations
const SlotsPerPair: int = 64

SizeFor(k: int): int {
    rem := k % 13
    if rem == 0 { return 16 }
    if rem == 1 { return 32 }
    if rem == 2 { return 48 }
    if rem == 3 { return 64 }
    if rem == 4 { return 96 }
    if rem == 5 { return 128 }
    if rem == 6 { return 256 }
    if rem == 7 { return 512 }
    if rem == 8 { return 1024 }
    if rem == 9 { return 2048 }
    if rem == 10 { return 4096 }
    if rem == 11 { return 8192 }
    return 16384
}

AlignFor(k: int): int {
    rem := k % 3
    if rem == 0 { return 8 }
    if rem == 1 { return 16 }
    return 64
}

FillBlock(p: *u8, n: int, tag: u64) {
    unsafe "p points to a live allocation of n >= 16 bytes" {
        raw.WriteUnaligned(raw.PtrCast[u8, u64](p), tag)
        raw.WriteUnaligned(raw.PtrCast[u8, u64](raw.Offset(p, n - 8)), ~tag)
    }
}

CheckBlock(p: *u8, n: int, tag: u64): bool {
    unsafe "p points to a live allocation of n >= 16 bytes" {
        h := raw.ReadUnaligned(raw.PtrCast[u8, u64](p))
        t := raw.ReadUnaligned(raw.PtrCast[u8, u64](raw.Offset(p, n - 8)))
        return h == tag && t == ~tag
    }
}

Producer(io: Io, pair: int, wave: int, addrs: uint, sizes: uint, aligns: uint, tags: uint, states: uint, bad: &raw.Atomic[u32]) {
    unsafe "backing ring buffers outlive the scope" {
        a := raw.FromAddr[uint](addrs)
        sz := raw.FromAddr[int](sizes)
        al := raw.FromAddr[int](aligns)
        tg := raw.FromAddr[u64](tags)
        st := raw.FromAddr[raw.Atomic[u32]](states)
        base := pair * SlotsPerPair
        for i in 0..ItemsPerPairWave {
            idx := base + (i % SlotsPerPair)
            sp := raw.Offset(st, idx)
            for (*sp).LoadOrd(1) != 0 {
                io.Yield() else {}
            }
            k := wave * ItemsPerPairWave + i
            n := SizeFor(k + pair * 7)
            align := AlignFor(k + pair)
            tag := ((Trunc[u64](wave + 1) << 48) | (Trunc[u64](pair + 1) << 32) | Trunc[u64](i)) ^ 0xA5A5_5A5A_1234_5678
            p := rtaudit.Alloc(n, align)
            if raw.IsNull(p) {
                _ = bad.Add(1)
                (*sp).StoreOrd(2, 2)
                continue
            }
            FillBlock(p, n, tag)
            raw.Write(raw.Offset(a, idx), raw.Addr(p))
            raw.Write(raw.Offset(sz, idx), n)
            raw.Write(raw.Offset(al, idx), align)
            raw.Write(raw.Offset(tg, idx), tag)
            (*sp).StoreOrd(1, 2)
            if (i & 63) == 63 {
                io.Yield() else {}
            }
        }
    }
}

Consumer(io: Io, pair: int, addrs: uint, sizes: uint, aligns: uint, tags: uint, states: uint, bad: &raw.Atomic[u32]) {
    unsafe "backing ring buffers outlive the scope" {
        a := raw.FromAddr[uint](addrs)
        sz := raw.FromAddr[int](sizes)
        al := raw.FromAddr[int](aligns)
        tg := raw.FromAddr[u64](tags)
        st := raw.FromAddr[raw.Atomic[u32]](states)
        base := pair * SlotsPerPair
        for i in 0..ItemsPerPairWave {
            idx := base + (i % SlotsPerPair)
            sp := raw.Offset(st, idx)
            var s := (*sp).LoadOrd(1)
            for s == 0 {
                io.Yield() else {}
                s = (*sp).LoadOrd(1)
            }
            if s == 1 {
                p := raw.FromAddr[u8](raw.Read(raw.Offset(a, idx)))
                n := raw.Read(raw.Offset(sz, idx))
                align := raw.Read(raw.Offset(al, idx))
                tag := raw.Read(raw.Offset(tg, idx))
                if !CheckBlock(p, n, tag) {
                    _ = bad.Add(1)
                }
                rtaudit.Free(p, n, align)
            }
            (*sp).StoreOrd(0, 2)
        }
    }
}

export Main(sys: &System) {
    var bad := raw.Atomic[u32].New(0)
    var addrs: [256]uint = [0; 256]
    var sizes: [256]int = [0; 256]
    var aligns: [256]int = [0; 256]
    var tags: [256]u64 = [0; 256]
    var states: [256]u32 = [0; 256]
    var segs: [5]int = [0; 5]

    for wave in 0..Waves {
        unsafe "stack slot arrays outlive scope" {
            a_b := raw.Addr(raw.Data(addrs[..]))
            s_b := raw.Addr(raw.Data(sizes[..]))
            al_b := raw.Addr(raw.Data(aligns[..]))
            t_b := raw.Addr(raw.Data(tags[..]))
            st_b := raw.Addr(raw.Data(states[..]))
            scope sc := sys.io.Scope() {
                for p in 0..Pairs {
                    sc.go Producer(sys.io, p, wave, a_b, s_b, al_b, t_b, st_b, &bad)
                    sc.go Consumer(sys.io, p, a_b, s_b, al_b, t_b, st_b, &bad)
                }
            }
        }
        _ = rtaudit.Trim()
        segs[wave] = rtaudit.Segments()
    }
    if bad.Load() != 0 {
        Panic("500k cross-carrier heap stress corruption detected")
    }
    if segs[4] > segs[1] + 2 {
        Panic("heap segment count grew across 500k cross-carrier waves")
    }
}
`

func buildHeap500kPkg(t *testing.T, target, prof string) (string, string) {
	t.Helper()
	root := t.TempDir()
	stdDir := copyStd(t, root, map[string]string{"rtaudit/audit.mk": heapStressFixture})
	man := `const Package = pkg.Package(
    name: "heap500k",
    bins: [pkg.Bin(name: "heap500k", root: "app", link_script: "", cpu: "", subsystem: "console")],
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
	if err := os.WriteFile(filepath.Join(dir, "app", "main.mk"), []byte(heapStressMain), 0o644); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "heap500k-"+prof)
	if strings.Contains(target, "windows") {
		exe += ".exe"
	}
	args := []string{"build", "--target", target}
	if prof == "release" {
		args = append(args, "--release")
	}
	args = append(args, "-o", exe, ".")
	if out, st := mkCmd(t, dir, stdDir, args...); st != 0 {
		if strings.Contains(out, "no usable LLVM") {
			t.Skipf("needs LLVM toolchain: %s", out)
		}
		t.Fatalf("mk build %s (%s): status %d\n%s", target, prof, st, out)
	}
	return dir, exe
}

func TestRt_Heap500kCrossCarrierStress(t *testing.T) {
	target := "x86_64-windows"
	if runtime.GOOS != "windows" {
		target = "x86_64-linux"
	}
	for _, prof := range []string{"dev", "release"} {
		t.Run(prof, func(t *testing.T) {
			_, exe := buildHeap500kPkg(t, target, prof)
			for _, nc := range []string{"1", "2", "8"} {
				r := runNativeWithEnv(t, exe, []string{"MK_CARRIERS=" + nc})
				if r.code != 0 {
					t.Fatalf("%s MK_CARRIERS=%s: exit %d\nstderr:\n%s", prof, nc, r.code, r.stderr)
				}
			}
		})
	}
}

func TestRt_Heap500kCrossCarrierStressLinux(t *testing.T) {
	linuxGate(t)
	for _, prof := range []string{"dev", "release"} {
		t.Run(prof, func(t *testing.T) {
			dir, exe := buildHeap500kPkg(t, "x86_64-linux", prof)
			var script strings.Builder
			for _, nc := range []string{"1", "2", "8"} {
				script.WriteString(linuxScratchSh("cp '" + rtsWSLPath(exe) + "' \"$MK_LINUX_TMP/h\" && chmod +x \"$MK_LINUX_TMP/h\" && MK_CARRIERS=" + nc + " \"$MK_LINUX_TMP/h\""))
				script.WriteString("echo \"C" + nc + "=$s\"; if [ \"$s\" -ne 0 ]; then exit \"$s\"; fi\n")
			}
			out := linuxRunScript(t, dir, "run_heap500k.sh", script.String(), 180*time.Second)
			for _, nc := range []string{"1", "2", "8"} {
				if !strings.Contains(out, "C"+nc+"=0") {
					t.Fatalf("Linux %s missing C%s=0:\n%s", prof, nc, out)
				}
			}
		})
	}
}

func writeSansPkg(t *testing.T, root, name, kind, src string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	man := fmt.Sprintf(`const Package = pkg.Package(
    name: "%s",
    bins: [pkg.Bin(name: "%s", root: ".", link_script: "", cpu: "", subsystem: "", kind: "%s", abi: "", runtime: "none")],
    deps: [],
    c_sources: [],
    c_imports: [],
    asm_sources: [],
    targets: [],
    unsafe_modules: [],
    links: [],
)
`, name, name, kind)
	if err := os.WriteFile(filepath.Join(dir, "pkg.mk"), []byte(man), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lib.mk"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

const sansAlphaDynSrc = `import std.libc

export extern AlphaCompute(seed: u64, n: uint): u64 {
    p := libc.calloc(n, 8)
    var acc := seed ^ 0x9E37_79B9_7F4A_7C15
    var k: u64 = 0
    for k < u64(n) {
        acc = (acc *% 6364136223846793005) +% 1442695040888963407 +% k
        k += 1
    }
    libc.free(p)
    return acc
}
`

const sansAlphaDynAlt = `export extern AlphaCompute(seed: u64, rounds: uint): u64 {
    var acc := seed ^ 0x9E37_79B9_7F4A_7C15
    var k: u64 = 0
    for k < u64(rounds) {
        acc = (acc *% 6364136223846793005) +% 1442695040888963407 +% k
        k += 1
    }
    return acc
}
`

const sansBetaDynSrc = `import std.libc

export extern BetaMix(x: u64, rounds: uint): u64 {
    p := libc.calloc(rounds + 8, 4)
    var h := x ^ 0x517C_C1B7_2722_0A95
    var i: u64 = 0
    for i < u64(rounds) {
        h ^= (i *% 0x9E37_79B1_85EB_CA87) +% (h >> 17)
        h *%= 0xBF58_476D_1CE4_E5B9
        i += 1
    }
    libc.free(p)
    return h
}
`

const sansBetaCoreSrc = `export extern BetaCoreMix(x: u64, rounds: uint): u64 {
    var h := x ^ 0x517C_C1B7_2722_0A95
    var i: u64 = 0
    for i < u64(rounds) {
        h ^= (i *% 0x9E37_79B1_85EB_CA87) +% (h >> 17)
        h *%= 0xBF58_476D_1CE4_E5B9
        i += 1
    }
    return h
}
`

func TestRt_SansRuntimeMultiLibConcurrent(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows C Win32 host leg runs on Windows")
	}
	_ = sansAlphaDynAlt
	llvm := auditToolsDir(t)
	clang := filepath.Join(llvm, "clang.exe")
	dlltool := filepath.Join(llvm, "llvm-dlltool.exe")
	root, stdDir := missStd(t)

	// Build two dynamic sans-runtime DLLs (both use std.libc independently)
	// plus two pure-core static archives linked into one C host executable.
	dynOut := filepath.Join(root, "dyn")
	statOut := filepath.Join(root, "stat")
	_ = os.MkdirAll(dynOut, 0o755)
	_ = os.MkdirAll(statOut, 0o755)

	laDyn := writeSansPkg(t, root, "la_dyn", "dynamic", sansAlphaDynSrc)
	lbDyn := writeSansPkg(t, root, "lb_dyn", "dynamic", sansBetaDynSrc)
	laSt := writeSansPkg(t, root, "la_st", "static", sansAlphaDynAlt)
	lbSt := writeSansPkg(t, root, "lb_st", "static", sansBetaCoreSrc)

	for _, b := range []struct {
		dir, out string
	}{
		{laDyn, filepath.Join(dynOut, "la_dyn.dll")},
		{lbDyn, filepath.Join(dynOut, "lb_dyn.dll")},
		{laSt, filepath.Join(statOut, "la_st.lib")},
		{lbSt, filepath.Join(statOut, "lb_st.lib")},
	} {
		if out, st := mkCmd(t, b.dir, stdDir, "build", "--release", "-o", b.out, "."); st != 0 {
			t.Fatalf("mk build %s failed (%d):\n%s", b.out, st, out)
		}
	}

	k32Def := filepath.Join(root, "k32.def")
	k32Lib := filepath.Join(root, "k32.lib")
	_ = os.WriteFile(k32Def, []byte("LIBRARY kernel32.dll\nEXPORTS\nCloseHandle\nCreateThread\nExitProcess\nGetProcAddress\nLoadLibraryA\nWaitForSingleObject\n"), 0o644)
	runToolOut(t, root, dlltool, "-m", "i386:x86-64", "-d", k32Def, "-l", k32Lib)

	dynHostC := `#include <stdint.h>
#include <stddef.h>
typedef void *HANDLE;
typedef void *HMODULE;
__declspec(dllimport) HMODULE __stdcall LoadLibraryA(const char *name);
__declspec(dllimport) void *__stdcall GetProcAddress(HMODULE m, const char *name);
__declspec(dllimport) HANDLE __stdcall CreateThread(void *a, size_t s, unsigned long (__stdcall *f)(void *), void *p, unsigned long fl, unsigned long *id);
__declspec(dllimport) unsigned long __stdcall WaitForSingleObject(HANDLE h, unsigned long ms);
__declspec(dllimport) int __stdcall CloseHandle(HANDLE h);
__declspec(dllimport) void __stdcall ExitProcess(unsigned code);

typedef uint64_t (*AlphaFn)(uint64_t, uint64_t);
typedef uint64_t (*BetaFn)(uint64_t, uint64_t);
static AlphaFn fn_a;
static BetaFn fn_b;
static volatile uint32_t bad[8];

static uint64_t oracle_a(uint64_t seed, uint64_t rounds) {
    uint64_t acc = seed ^ 0x9E3779B97F4A7C15ULL;
    for (uint64_t k = 0; k < rounds; k++) {
        acc = (acc * 6364136223846793005ULL) + 1442695040888963407ULL + k;
    }
    return acc;
}

static uint64_t oracle_b(uint64_t x, uint64_t rounds) {
    uint64_t h = x ^ 0x517CC1B727220A95ULL;
    for (uint64_t i = 0; i < rounds; i++) {
        h ^= (i * 0x9E3779B185EBCA87ULL) + (h >> 17);
        h *= 0xBF58476D1CE4E5B9ULL;
    }
    return h;
}

static unsigned long __stdcall worker(void *arg) {
    uintptr_t wid = (uintptr_t)arg;
    for (uint64_t iter = 0; iter < 4000; iter++) {
        uint64_t s = ((uint64_t)wid << 32) ^ iter;
        uint64_t n = (iter % 16) + 1;
        if (fn_a(s, n) != oracle_a(s, n)) {
            bad[wid] = 1;
            return 1;
        }
        if (fn_b(s + 3, n) != oracle_b(s + 3, n)) {
            bad[wid] = 2;
            return 2;
        }
    }
    return 0;
}

void start(void) {
    HMODULE ma = LoadLibraryA("la_dyn.dll");
    HMODULE mb = LoadLibraryA("lb_dyn.dll");
    if (!ma || !mb) ExitProcess(1);
    fn_a = (AlphaFn)GetProcAddress(ma, "AlphaCompute");
    fn_b = (BetaFn)GetProcAddress(mb, "BetaMix");
    if (!fn_a || !fn_b) ExitProcess(2);
    HANDLE hs[8];
    for (uintptr_t i = 0; i < 8; i++) {
        hs[i] = CreateThread(0, 0, worker, (void *)i, 0, 0);
        if (!hs[i]) ExitProcess(3);
    }
    for (int i = 0; i < 8; i++) {
        WaitForSingleObject(hs[i], 0xFFFFFFFF);
        CloseHandle(hs[i]);
        if (bad[i] != 0) ExitProcess(10 + bad[i]);
    }
    ExitProcess(0);
}
`
	if err := os.WriteFile(filepath.Join(dynOut, "host.c"), []byte(dynHostC), 0o644); err != nil {
		t.Fatal(err)
	}
	dynExe := filepath.Join(dynOut, "host.exe")
	runToolOut(t, dynOut, clang, "--target=x86_64-pc-windows-msvc", "-ffreestanding", "-fno-stack-protector", "-nostdlib", "-fuse-ld=lld", "-std=c11", "-Wl,/entry:start", "-Wl,/subsystem:console", filepath.Join(dynOut, "host.c"), k32Lib, "-o", dynExe)
	if r := runNative(t, dynExe, ""); r.code != 0 {
		t.Fatalf("Win32 2-DLL concurrent host exit %d\nstderr:\n%s", r.code, r.stderr)
	}

	statHostC := `#include <stdint.h>
#include <stddef.h>
typedef void *HANDLE;
__declspec(dllimport) HANDLE __stdcall CreateThread(void *a, size_t s, unsigned long (__stdcall *f)(void *), void *p, unsigned long fl, unsigned long *id);
__declspec(dllimport) unsigned long __stdcall WaitForSingleObject(HANDLE h, unsigned long ms);
__declspec(dllimport) int __stdcall CloseHandle(HANDLE h);
__declspec(dllimport) void __stdcall ExitProcess(unsigned code);

uint64_t AlphaCompute(uint64_t, uint64_t);
uint64_t BetaCoreMix(uint64_t, uint64_t);
static volatile uint32_t bad[8];

static uint64_t oracle_a(uint64_t seed, uint64_t rounds) {
    uint64_t acc = seed ^ 0x9E3779B97F4A7C15ULL;
    for (uint64_t k = 0; k < rounds; k++) {
        acc = (acc * 6364136223846793005ULL) + 1442695040888963407ULL + k;
    }
    return acc;
}

static uint64_t oracle_b(uint64_t x, uint64_t rounds) {
    uint64_t h = x ^ 0x517CC1B727220A95ULL;
    for (uint64_t i = 0; i < rounds; i++) {
        h ^= (i * 0x9E3779B185EBCA87ULL) + (h >> 17);
        h *= 0xBF58476D1CE4E5B9ULL;
    }
    return h;
}

static unsigned long __stdcall worker(void *arg) {
    uintptr_t wid = (uintptr_t)arg;
    for (uint64_t iter = 0; iter < 10000; iter++) {
        uint64_t s = ((uint64_t)wid << 32) ^ iter;
        uint64_t n = (iter % 16) + 1;
        if (AlphaCompute(s, n) != oracle_a(s, n) || BetaCoreMix(s + 3, n) != oracle_b(s + 3, n)) {
            bad[wid] = 1;
            return 1;
        }
    }
    return 0;
}

void start(void) {
    HANDLE hs[8];
    for (uintptr_t i = 0; i < 8; i++) {
        hs[i] = CreateThread(0, 0, worker, (void *)i, 0, 0);
        if (!hs[i]) ExitProcess(3);
    }
    for (int i = 0; i < 8; i++) {
        WaitForSingleObject(hs[i], 0xFFFFFFFF);
        CloseHandle(hs[i]);
        if (bad[i] != 0) ExitProcess(10 + bad[i]);
    }
    ExitProcess(0);
}
`
	if err := os.WriteFile(filepath.Join(statOut, "host.c"), []byte(statHostC), 0o644); err != nil {
		t.Fatal(err)
	}
	statExe := filepath.Join(statOut, "host.exe")
	runToolOut(t, statOut, clang, "--target=x86_64-pc-windows-msvc", "-ffreestanding", "-fno-stack-protector", "-nostdlib", "-fuse-ld=lld", "-std=c11", "-Wl,/entry:start", "-Wl,/subsystem:console", filepath.Join(statOut, "host.c"), filepath.Join(statOut, "la_st.lib"), filepath.Join(statOut, "lb_st.lib"), k32Lib, "-o", statExe)
	if r := runNative(t, statExe, ""); r.code != 0 {
		t.Fatalf("Win32 2-static-archive concurrent host exit %d\nstderr:\n%s", r.code, r.stderr)
	}
}

func TestRt_SansRuntimeMultiLibConcurrentLinux(t *testing.T) {
	linuxGate(t)
	root, stdDir := missStd(t)
	laDyn := writeSansPkg(t, root, "la_dyn", "dynamic", sansAlphaDynSrc)
	lbDyn := writeSansPkg(t, root, "lb_dyn", "dynamic", sansBetaDynSrc)
	laSt := writeSansPkg(t, root, "la_st", "static", sansAlphaDynAlt)
	lbSt := writeSansPkg(t, root, "lb_st", "static", sansBetaCoreSrc)

	outDir := filepath.Join(root, "out")
	_ = os.MkdirAll(outDir, 0o755)
	for _, b := range []struct {
		dir, out string
	}{
		{laDyn, filepath.Join(outDir, "libla_dyn.so")},
		{lbDyn, filepath.Join(outDir, "liblb_dyn.so")},
		{laSt, filepath.Join(outDir, "libla_st.a")},
		{lbSt, filepath.Join(outDir, "liblb_st.a")},
	} {
		if out, st := mkCmd(t, b.dir, stdDir, "build", "--target", "x86_64-linux", "--release", "-o", b.out, "."); st != 0 {
			t.Fatalf("mk build %s failed (%d):\n%s", b.out, st, out)
		}
	}

	linuxHostC := `#define _GNU_SOURCE
#include <dlfcn.h>
#include <pthread.h>
#include <stdint.h>
#include <stdio.h>

typedef uint64_t (*AlphaFn)(uint64_t, uint64_t);
typedef uint64_t (*BetaFn)(uint64_t, uint64_t);
uint64_t AlphaCompute(uint64_t, uint64_t);
uint64_t BetaCoreMix(uint64_t, uint64_t);

static AlphaFn dyn_a;
static BetaFn dyn_b;
static int errs[8];

static uint64_t oracle_a(uint64_t seed, uint64_t rounds) {
    uint64_t acc = seed ^ 0x9E3779B97F4A7C15ULL;
    for (uint64_t k = 0; k < rounds; k++) {
        acc = (acc * 6364136223846793005ULL) + 1442695040888963407ULL + k;
    }
    return acc;
}

static uint64_t oracle_b(uint64_t x, uint64_t rounds) {
    uint64_t h = x ^ 0x517CC1B727220A95ULL;
    for (uint64_t i = 0; i < rounds; i++) {
        h ^= (i * 0x9E3779B185EBCA87ULL) + (h >> 17);
        h *= 0xBF58476D1CE4E5B9ULL;
    }
    return h;
}

static void *worker(void *arg) {
    int wid = (int)(uintptr_t)arg;
    for (uint64_t iter = 0; iter < 5000; iter++) {
        uint64_t s = ((uint64_t)wid << 32) ^ iter;
        uint64_t n = (iter % 16) + 1;
        if (dyn_a(s, n) != oracle_a(s, n) || dyn_b(s + 3, n) != oracle_b(s + 3, n)) {
            errs[wid] = 1;
            return NULL;
        }
        if (AlphaCompute(s, n) != oracle_a(s, n) || BetaCoreMix(s + 3, n) != oracle_b(s + 3, n)) {
            errs[wid] = 2;
            return NULL;
        }
    }
    return NULL;
}

int main(void) {
    void *ha = dlopen("./libla_dyn.so", RTLD_NOW | RTLD_LOCAL);
    void *hb = dlopen("./liblb_dyn.so", RTLD_NOW | RTLD_LOCAL);
    if (!ha || !hb) return 1;
    dyn_a = (AlphaFn)dlsym(ha, "AlphaCompute");
    dyn_b = (BetaFn)dlsym(hb, "BetaMix");
    if (!dyn_a || !dyn_b) return 2;
    pthread_t th[8];
    for (int i = 0; i < 8; i++) {
        if (pthread_create(&th[i], NULL, worker, (void *)(uintptr_t)i) != 0) return 3;
    }
    for (int i = 0; i < 8; i++) {
        pthread_join(th[i], NULL);
        if (errs[i] != 0) return 10 + errs[i];
    }
    puts("LINUX_SANS_OK");
    return 0;
}
`
	if err := os.WriteFile(filepath.Join(outDir, "host.c"), []byte(linuxHostC), 0o644); err != nil {
		t.Fatal(err)
	}
	script := linuxScratchSh(
		"cp '"+rtsWSLPath(outDir)+"'/* \"$MK_LINUX_TMP/\" && cd \"$MK_LINUX_TMP\" && "+
			"cc -O2 host.c libla_st.a liblb_st.a -lpthread -ldl -o host && ./host",
	) + "echo \"EXIT=$s\"; exit \"$s\"\n"
	out := linuxRunScript(t, outDir, "run_sans.sh", script, 120*time.Second)
	if !strings.Contains(out, "LINUX_SANS_OK") {
		t.Fatalf("Linux sans-runtime multi-lib host failed:\n%s", out)
	}
}
