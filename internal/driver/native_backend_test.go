// Why: --backend=native must compile and run complete real Mk programs on
// par with LLVM while automatically falling back per-pack to clang on
// unsupported constructs (inline asm, SIMD, non-x86-64 targets) and keeping
// native vs LLVM cache keys isolated.
//
// What: TestNativeBackendEndToEndRun, TestNativeBackendCacheAndIsolation,
// and TestNativeBackendPerPackFallback.
//
// How: writes temporary Mk packages, drives real builds/runs through
// driver.NewSession with Config.Backend = BackendNative, captures
// TestHooks.OnPack events, and asserts stdout, exit codes, cache hits, and
// per-pack FallbackReason values.

package driver

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"mk/internal/source"
	"mk/internal/toolchain"
	"mk/internal/types"
)

func runDriverProgram(t *testing.T, root string, cfg Config) (string, int, []PackEvent) {
	t.Helper()
	var mu sync.Mutex
	var events []PackEvent
	cfg.Root = root
	cfg.TestHooks.OnPack = func(ev PackEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}
	sess, err := NewSession(cfg)
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	var out, errOut bytes.Buffer
	res, status, err := sess.Run(nil, RunIO{Stdout: &out, Stderr: &errOut})
	if err != nil {
		t.Fatalf("Session.Run: %v (stderr=%s)", err, errOut.String())
	}
	if len(res.Report.Diags) > 0 {
		var diagBuf bytes.Buffer
		_ = res.WriteReport(&diagBuf, false)
		t.Fatalf("diagnostics:\n%s", diagBuf.String())
	}
	return out.String(), status, events
}

func TestNativeBackendEndToEndRun(t *testing.T) {
	dir := t.TempDir()
	src := `
struct Pair {
    a: i64
    b: i64
}

enum Mode {
    Add = 1
    Mul = 2
}

error BadInput

Apply(m: Mode, p: Pair, f: fn(i64, i64): i64): i64 {
    match m {
        Mode.Add { return f(p.a, p.b) }
        Mode.Mul { return p.a * p.b }
    }
}

SumPlus(a: i64, b: i64): i64 {
    return a + b
}

CheckedDiv(a: i64, b: i64): BadInput!i64 {
    if b == 0 {
        fail BadInput
    }
    return a / b
}

export Main(sys: &System): WriteError!void {
    p := Pair(a: 6, b: 7)
    x := Apply(Mode.Add, p, SumPlus)
    y := Apply(Mode.Mul, p, SumPlus)
    q := CheckedDiv(84, 2) else {
        return
    }
    xs := [10, 20, 30, 40]
    var sum := 0
    for v in xs[1..3] {
        sum += v
    }
    s := "native-ok"
    try sys.Print("{s}: x={x} y={y} q={q} sum={sum}\n", (s, x, y, q, sum))
}
`
	mainPath := filepath.Join(dir, "main.mk")
	if err := os.WriteFile(mainPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	llvmOut, llvmStatus, _ := runDriverProgram(t, mainPath, Config{NoCache: true, Backend: BackendLLVM})
	nativeOut, nativeStatus, events := runDriverProgram(t, mainPath, Config{NoCache: true, Backend: BackendNative})

	want := "native-ok: x=13 y=42 q=42 sum=50\n"
	if llvmStatus != 0 || llvmOut != want {
		t.Fatalf("LLVM baseline: status=%d out=%q, want 0 / %q", llvmStatus, llvmOut, want)
	}
	if nativeStatus != 0 || nativeOut != want {
		t.Fatalf("Native backend: status=%d out=%q, want 0 / %q", nativeStatus, nativeOut, want)
	}
	nativePacks := 0
	for _, ev := range events {
		if ev.Native {
			nativePacks++
		}
	}
	if nativePacks == 0 {
		t.Fatalf("expected at least one natively emitted pack, events=%+v", events)
	}
}

func TestNativeBackendCacheAndIsolation(t *testing.T) {
	dir := t.TempDir()
	cacheDir := filepath.Join(dir, "cache")
	srcPath := filepath.Join(dir, "app.mk")
	src := `
export Main(sys: &System): WriteError!void {
    try sys.Print("cached-native\n", ())
}
`
	if err := os.WriteFile(srcPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Cold --backend=native populates native pack cache.
	out1, st1, ev1 := runDriverProgram(t, srcPath, Config{CacheDir: cacheDir, Backend: BackendNative})
	if st1 != 0 || out1 != "cached-native\n" {
		t.Fatalf("cold native: st=%d out=%q", st1, out1)
	}
	coldNative := 0
	for _, ev := range ev1 {
		if ev.Name != "support" && ev.Native && ev.Emitted {
			coldNative++
		}
	}
	if coldNative == 0 {
		t.Fatalf("cold native build did not emit native packs: %+v", ev1)
	}

	// 2. Warm --backend=native hits prekey/object cache for user/std packs.
	out2, st2, ev2 := runDriverProgram(t, srcPath, Config{CacheDir: cacheDir, Backend: BackendNative})
	if st2 != 0 || out2 != "cached-native\n" {
		t.Fatalf("warm native: st=%d out=%q", st2, out2)
	}
	warmEmittedUser := 0
	for _, ev := range ev2 {
		if ev.Name != "support" && ev.Emitted {
			warmEmittedUser++
		}
	}
	if warmEmittedUser != 0 {
		t.Fatalf("warm native build should hit cache for all non-support packs, emitted=%d events=%+v", warmEmittedUser, ev2)
	}

	// 3. Switching to --backend=llvm with the SAME CacheDir must miss LLVM prekeys (never reuse native objects).
	out3, st3, ev3 := runDriverProgram(t, srcPath, Config{CacheDir: cacheDir, Backend: BackendLLVM})
	if st3 != 0 || out3 != "cached-native\n" {
		t.Fatalf("llvm after native: st=%d out=%q", st3, out3)
	}
	llvmEmitted := 0
	for _, ev := range ev3 {
		if ev.Name != "support" && ev.Emitted {
			if ev.Native {
				t.Fatalf("LLVM build reported Native=true: %+v", ev)
			}
			llvmEmitted++
		}
	}
	if llvmEmitted == 0 {
		t.Fatalf("LLVM build unexpectedly hit native cache: %+v", ev3)
	}

	// Verify fastBuildKey separates LLVM vs Native cleanly.
	sessLLVM, err := NewSession(Config{Root: srcPath, Backend: BackendLLVM})
	if err != nil {
		t.Fatal(err)
	}
	sessNative, err := NewSession(Config{Root: srcPath, Backend: BackendNative})
	if err != nil {
		t.Fatal(err)
	}
	tools := &toolchain.Tools{}
	bid := source.NewHasher("test").Sum()
	if sessLLVM.fastBuildKey(bid, tools, "x86-64-v2") == sessNative.fastBuildKey(bid, tools, "x86-64-v2") {
		t.Fatal("fastBuildKey must differ between BackendLLVM and BackendNative")
	}
}

func TestNativeBackendPerPackFallback(t *testing.T) {
	t.Run("InlineAsmFallbackWithNativeStdPacks", func(t *testing.T) {
		dir := t.TempDir()
		pkgMK := `
const Package = pkg.Package(
    name: "hybrid",
    bins: [pkg.Bin(name: "hybrid", root: ".", link_script: "", cpu: "", subsystem: "console")],
    deps: [],
    c_sources: [],
    c_imports: [],
    asm_sources: [],
    targets: [],
    unsafe_modules: ["."],
    links: [],
)
`
		mainMK := `
AddAsm(a: u64, b: u64): u64 {
    var x := a
    unsafe "inline add" {
        asm("add {x}, {b}", x: inout(reg) x, b: in(reg) b, options(pure, nomem, nostack))
    }
    return x
}

export Main(sys: &System): WriteError!void {
    v := AddAsm(19, 23)
    try sys.Print("hybrid={v}\n", (v,))
}
`
		if err := os.WriteFile(filepath.Join(dir, "pkg.mk"), []byte(pkgMK), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "main.mk"), []byte(mainMK), 0o644); err != nil {
			t.Fatal(err)
		}
		out, st, events := runDriverProgram(t, dir, Config{NoCache: true, Backend: BackendNative})
		if st != 0 || out != "hybrid=42\n" {
			t.Fatalf("hybrid inline-asm build/run: status=%d out=%q, want 0 / hybrid=42", st, out)
		}
		sawNative, sawAsmFallback := false, false
		for _, ev := range events {
			if ev.Native {
				sawNative = true
			}
			if strings.Contains(ev.FallbackReason, "inline asm") {
				sawAsmFallback = true
			}
		}
		if !sawAsmFallback {
			t.Fatalf("expected inline-asm pack fallback event, got %+v", events)
		}
		if !sawNative {
			t.Fatalf("expected non-asm packs in the same build to emit natively, got %+v", events)
		}
	})

	t.Run("NonX64TargetFallback", func(t *testing.T) {
		dir := t.TempDir()
		mainPath := filepath.Join(dir, "arm.mk")
		if err := os.WriteFile(mainPath, []byte("export Main(sys: &System): int { return 0 }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		outDir := filepath.Join(dir, "out")
		var mu sync.Mutex
		var events []PackEvent
		sess, err := NewSession(Config{
			Root:    mainPath,
			Target:  types.Aarch64Linux,
			NoCache: true,
			Backend: BackendNative,
			TestHooks: TestHooks{OnPack: func(ev PackEvent) {
				mu.Lock()
				events = append(events, ev)
				mu.Unlock()
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		res, bins, err := sess.Build(outDir)
		if err != nil {
			t.Fatalf("Build arm64 fallback: %v", err)
		}
		if len(res.Report.Diags) > 0 {
			var buf bytes.Buffer
			_ = res.WriteReport(&buf, false)
			t.Fatalf("arm64 fallback diagnostics:\n%s", buf.String())
		}
		if len(bins) != 1 {
			t.Fatalf("bins = %v, want 1", bins)
		}
		for _, ev := range events {
			if ev.Name == "support" {
				continue
			}
			if ev.Native || !strings.Contains(ev.FallbackReason, "non-x86-64") {
				t.Fatalf("expected non-x86-64 fallback on %+v", ev)
			}
		}
	})
}
