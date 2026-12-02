// Why: a C-ABI library marked runtime: "none" must omit task/scheduler runtime
// startup and exports cleanly across dev, release, and --lto=off while still
// supporting pure C-ABI functions and lazy-initialized heap allocations.
// What: TestLibSansRuntime_ManifestValidation,
// TestLibSansRuntime_TaskUsesRejected, TestLibSansRuntime_ArtifactsAndSymbols,
// TestLibSansRuntime_ClangHostEndToEnd, and TestLibSansRuntime_PrekeyStdObjAndVerify.
// How: checks manifest validation, E0202 rejection of task/Io runtime uses,
// generated C headers and ELF/archive symbol tables, freestanding Windows C host
// builds across dynamic and static outputs (including multi-thread calloc/free),
// and prekey/StdObj cache reuse with MK_CACHE_VERIFY.

package driver

import (
	"context"
	"debug/elf"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"mk/internal/diag"
	"mk/internal/source"
	"mk/internal/types"
)

const sansLibSource = `import std.libc

/// A point in the plane.
export struct Point {
    export x: i32
    export y: i32
}

/// Twice doubles n.
export extern Twice(n: i32): i32 {
    return n * 2
}

/// Sum adds the coordinates of p.
export extern Sum(p: &Point): i64 {
    return i64(p.x) + i64(p.y)
}

export extern Len(s: str): int {
    return s.Len()
}

/// BufAlloc allocates n zeroed bytes on the lazy-initialized process heap.
export extern BufAlloc(n: uint): *u8 {
    return libc.calloc(n, 1)
}

/// BufFree returns p to the process heap, including from another OS thread.
export extern BufFree(p: *u8) {
    libc.free(p)
}
`

func sansLibPkg(t *testing.T, name, kind, rtMode, src string) string {
	t.Helper()
	binExpr := `pkg.Bin(name: "` + name + `", root: ".", link_script: "", cpu: "", subsystem: "", kind: "` + kind + `", abi: "", runtime: "` + rtMode + `")`
	return writeTree(t, map[string]string{
		"pkg.mk": manifest(map[string]string{
			"name": `"` + name + `"`,
			"bins": `[` + binExpr + `]`,
		}),
		"lib.mk": src,
	})
}

func buildWithOpts(t *testing.T, root string, target types.Target, prof types.Profile, ltoOff bool, cacheDir string, out string, verify bool) (Result, []string, []PackEvent) {
	t.Helper()
	var mu sync.Mutex
	var events []PackEvent
	cfg := Config{
		Root:         root,
		Target:       target,
		Profile:      prof,
		LTOOff:       ltoOff,
		Tools:        needTools(t),
		CacheDir:     cacheDir,
		ReleaseFront: true,
		CacheVerify:  verify,
		TestHooks: TestHooks{
			OnPack: func(e PackEvent) {
				mu.Lock()
				events = append(events, e)
				mu.Unlock()
			},
		},
	}
	s, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	res, paths, err := s.Build(out)
	if err != nil {
		t.Fatal(err)
	}
	return res, paths, events
}

func TestLibSansRuntime_ManifestValidation(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		kind string
		rt   string
		want string
	}{
		{"exe-with-none", "", "none", `"none"`},
		{"unknown-runtime", "dynamic", "bogus", `"bogus"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := sansLibPkg(t, "badrt", tc.kind, tc.rt, sansLibSource)
			res, paths, _ := buildWithOpts(t, root, types.X86_64Windows, types.Dev, false, t.TempDir(), t.TempDir()+string(filepath.Separator), false)
			if len(paths) != 0 || len(res.Report.Diags) != 1 {
				t.Fatalf("paths=%v diags:\n%s", paths, res.Report.Text(res.Sources))
			}
			d := res.Report.Diags[0].Diag
			if d.Code != diag.E0202 || factText(d, "manifest") != "bins[0].runtime" || factText(d, "reason") != "invalid" || !strings.Contains(d.Message, tc.want) {
				t.Fatalf("unexpected diag: code=%s facts=%v msg=%q", d.Code, d.Facts, d.Message)
			}
		})
	}
}

func TestLibSansRuntime_TaskUsesRejected(t *testing.T) {
	t.Parallel()
	sources := []struct {
		name string
		src  string
	}{
		{
			name: "task-io-sleep",
			src: `import std.runtime
import std.time

export extern Wait(ms: i32): i32 {
    io := runtime.TaskIo() else { return -1 }
    io.Sleep(time.Millis(i64(ms))) else { return -2 }
    return ms + 1
}
`,
		},
		{
			name: "io-scope-cancel",
			src: `import std.runtime

PollTask(): bool {
    io := runtime.TaskIo() else { return false }
    scope s := io.Scope() {
        s.Cancel()
    }
    return true
}

export extern CheckTask(): i32 {
    if PollTask() {
        return 1
    }
    return 0
}
`,
		},
	}
	for _, kind := range []string{"dynamic", "static"} {
		for _, sc := range sources {
			t.Run(kind+"/"+sc.name, func(t *testing.T) {
				root := sansLibPkg(t, "badtask", kind, "none", sc.src)
				res, paths, _ := buildWithOpts(t, root, types.X86_64Windows, types.Dev, false, t.TempDir(), t.TempDir()+string(filepath.Separator), false)
				if len(paths) != 0 || len(res.Report.Diags) == 0 {
					t.Fatalf("expected task rejection, got paths=%v\n%s", paths, res.Report.Text(res.Sources))
				}
				found := false
				for _, td := range res.Report.Diags {
					d := td.Diag
					if d.Code == diag.E0202 && factText(d, "module") == "std.task" && factText(d, "reason") == "not-built" {
						found = true
					}
				}
				if !found {
					t.Fatalf("expected E0202 std.task not-built, got:\n%s", res.Report.Text(res.Sources))
				}
			})
		}
	}
}

func TestLibSansRuntime_ArtifactsAndSymbols(t *testing.T) {
	t.Parallel()
	forbidden := []string{
		"_start",
		"mk_start",
		"sanslib_mk_start",
		"sanslib_mk_stop",
		"MkLibStart",
		"MkLibStop",
		"FromCNeeded",
		"RunFromC",
		"std.task.Start",
	}

	rootDyn := sansLibPkg(t, "sanslib", "dynamic", "none", sansLibSource)
	outDyn := t.TempDir()
	resDyn, pathsDyn, _ := buildWithOpts(t, rootDyn, types.X86_64Linux, types.Dev, false, t.TempDir(), outDyn, false)
	defer clean(t, resDyn)
	if len(pathsDyn) != 1 || filepath.Base(pathsDyn[0]) != "libsanslib.so.1" {
		t.Fatalf("linux dynamic paths=%v\n%s", pathsDyn, resDyn.Report.Text(resDyn.Sources))
	}
	hdr := readFile(t, filepath.Join(outDyn, "sanslib.h"))
	for _, want := range []string{"int32_t Twice(int32_t n);", "int64_t Sum(const Point * p);", "int64_t Len(MkStr s);", "uint8_t * BufAlloc(uint64_t n);", "void BufFree(uint8_t * p);"} {
		if !strings.Contains(hdr, want) {
			t.Errorf("header missing %q:\n%s", want, hdr)
		}
	}
	for _, bad := range []string{"sanslib_mk_start", "sanslib_mk_stop", "SanslibMkOptions"} {
		if strings.Contains(hdr, bad) {
			t.Errorf("sans-runtime header unexpectedly contains %q:\n%s", bad, hdr)
		}
	}

	ef, err := elf.Open(pathsDyn[0])
	if err != nil {
		t.Fatal(err)
	}
	defer ef.Close()
	syms, err := ef.DynamicSymbols()
	if err != nil {
		t.Fatal(err)
	}
	var defs []string
	for _, s := range syms {
		if s.Section != elf.SHN_UNDEF && elf.ST_TYPE(s.Info) == elf.STT_FUNC {
			defs = append(defs, s.Name)
		}
	}
	slices.Sort(defs)
	wantSyms := []string{"BufAlloc", "BufFree", "Len", "Sum", "Twice"}
	if !slices.Equal(defs, wantSyms) {
		t.Errorf("ELF dynamic functions=%q, want %q", defs, wantSyms)
	}

	rootStatic := sansLibPkg(t, "sanslib", "static", "none", sansLibSource)
	outStatic := t.TempDir()
	resStatic, pathsStatic, _ := buildWithOpts(t, rootStatic, types.X86_64Linux, types.Dev, false, t.TempDir(), outStatic, false)
	defer clean(t, resStatic)
	if len(pathsStatic) != 1 || filepath.Base(pathsStatic[0]) != "libsanslib.a" {
		t.Fatalf("linux static paths=%v\n%s", pathsStatic, resStatic.Report.Text(resStatic.Sources))
	}
	idx := archiveIndex(t, pathsStatic[0])
	if !slices.Contains(idx, "Twice") || !slices.Contains(idx, "BufAlloc") {
		t.Errorf("archive index missing expected exports: %q", idx)
	}
	for _, bad := range forbidden {
		if slices.Contains(idx, bad) {
			t.Errorf("sans-runtime archive unexpectedly defines %q", bad)
		}
	}
}

const sansHostC = `#include "sanslib.h"
typedef void *HANDLE;
__declspec(dllimport) void __stdcall ExitProcess(unsigned code);
__declspec(dllimport) HANDLE __stdcall CreateThread(void *a, size_t s, unsigned long (__stdcall *f)(void *), void *p, unsigned long fl, unsigned long *id);
__declspec(dllimport) unsigned long __stdcall WaitForSingleObject(HANDLE h, unsigned long ms);
__declspec(dllimport) int __stdcall CloseHandle(HANDLE h);

typedef struct Job {
    uint8_t *ptr;
    uint64_t len;
    uint8_t tag;
} Job;

enum { WORKERS = 4, PER_WORKER = 64 };
static Job jobs[WORKERS * PER_WORKER];
static volatile int32_t worker_err[WORKERS];

static unsigned long __stdcall free_worker(void *arg) {
    uintptr_t wid = (uintptr_t)arg;
    for (int i = 0; i < PER_WORKER; i++) {
        /* Read and free blocks allocated on another thread to exercise cross-thread reclaim. */
        uintptr_t idx = ((wid + 1) % WORKERS) * PER_WORKER + (uintptr_t)i;
        Job *j = &jobs[idx];
        for (uint64_t k = 0; k < j->len; k++) {
            if (j->ptr[k] != j->tag) {
                worker_err[wid] = 1;
                return 1;
            }
        }
        BufFree(j->ptr);
    }
    return 0;
}

static unsigned long __stdcall alloc_worker(void *arg) {
    uintptr_t wid = (uintptr_t)arg;
    static const uint64_t sizes[4] = {24, 96, 512, 2048};
    for (int i = 0; i < PER_WORKER; i++) {
        uint64_t sz = sizes[i & 3];
        uint8_t *p = BufAlloc(sz);
        if (!p) {
            worker_err[wid] = 2;
            return 2;
        }
        for (uint64_t k = 0; k < sz; k++) {
            if (p[k] != 0) {
                worker_err[wid] = 3;
                return 3;
            }
        }
        uint8_t tag = (uint8_t)(0x21 + wid * 17 + i);
        volatile uint8_t *vp = p;
        for (uint64_t k = 0; k < sz; k++) {
            vp[k] = tag;
        }
        size_t jidx = (size_t)wid * PER_WORKER + (size_t)i;
        jobs[jidx].ptr = p;
        jobs[jidx].len = sz;
        jobs[jidx].tag = tag;
    }
    return 0;
}

void start(void) {
    Point pt = {3, 4};
    MkStr s = {(const uint8_t *)"hello", 5};
    if (Twice(20) + Sum(&pt) + Len(s) != 52) ExitProcess(1);

    for (int round = 0; round < 3; round++) {
        HANDLE hs[WORKERS];
        for (uintptr_t w = 0; w < WORKERS; w++) {
            worker_err[w] = 0;
            hs[w] = CreateThread(0, 0, alloc_worker, (void *)w, 0, 0);
            if (!hs[w]) ExitProcess(2);
        }
        for (int w = 0; w < WORKERS; w++) {
            WaitForSingleObject(hs[w], 0xFFFFFFFF);
            CloseHandle(hs[w]);
            if (worker_err[w] != 0) ExitProcess((unsigned)(10 + worker_err[w]));
        }
        for (uintptr_t w = 0; w < WORKERS; w++) {
            hs[w] = CreateThread(0, 0, free_worker, (void *)w, 0, 0);
            if (!hs[w]) ExitProcess(3);
        }
        for (int w = 0; w < WORKERS; w++) {
            WaitForSingleObject(hs[w], 0xFFFFFFFF);
            CloseHandle(hs[w]);
            if (worker_err[w] != 0) ExitProcess((unsigned)(20 + worker_err[w]));
        }
    }
    ExitProcess(0);
}
`

const sansLoadC = `#include "sanslib.h"
typedef void *HMODULE;
__declspec(dllimport) HMODULE __stdcall LoadLibraryA(const char *name);
__declspec(dllimport) void *__stdcall GetProcAddress(HMODULE m, const char *name);
__declspec(dllimport) void __stdcall ExitProcess(unsigned code);

void start(void) {
    HMODULE m = LoadLibraryA("sanslib.dll");
    if (!m) ExitProcess(1);
    int32_t (*twice)(int32_t) = (int32_t (*)(int32_t))GetProcAddress(m, "Twice");
    uint8_t *(*alloc_fn)(uint64_t) = (uint8_t *(*)(uint64_t))GetProcAddress(m, "BufAlloc");
    void (*free_fn)(uint8_t *) = (void (*)(uint8_t *))GetProcAddress(m, "BufFree");
    if (!twice || !alloc_fn || !free_fn) ExitProcess(2);
    if (GetProcAddress(m, "sanslib_mk_start") || GetProcAddress(m, "sanslib_mk_stop") ||
        GetProcAddress(m, "MkLibStart") || GetProcAddress(m, "FromCNeeded")) {
        ExitProcess(3);
    }
    uint8_t *p = alloc_fn(64);
    if (!p || p[0] != 0 || p[63] != 0) ExitProcess(4);
    p[0] = 7;
    free_fn(p);
    ExitProcess((unsigned)twice(21));
}
`

func TestLibSansRuntime_ClangHostEndToEnd(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("SKIP: Windows host leg runs only on Windows")
	}
	tools := needTools(t)
	modes := []struct {
		name   string
		prof   types.Profile
		ltoOff bool
	}{
		{"dev", types.Dev, false},
		{"release", types.Release, false},
		{"release-lto-off", types.Release, true},
	}
	for _, m := range modes {
		t.Run(m.name, func(t *testing.T) {
			k32 := filepath.Join(t.TempDir(), "k32.lib")
			if err := tools.ImportLib(context.Background(), "kernel32.dll", []string{
				"CloseHandle", "CreateThread", "ExitProcess", "GetProcAddress", "LoadLibraryA", "WaitForSingleObject",
			}, "x64", k32); err != nil {
				t.Fatal(err)
			}

			dynDir := t.TempDir()
			resDyn, pathsDyn, _ := buildWithOpts(t, sansLibPkg(t, "sanslib", "dynamic", "none", sansLibSource), types.X86_64Windows, m.prof, m.ltoOff, t.TempDir(), dynDir, false)
			defer clean(t, resDyn)
			if len(pathsDyn) != 1 || filepath.Base(pathsDyn[0]) != "sanslib.dll" {
				t.Fatalf("dyn paths=%v\n%s", pathsDyn, resDyn.Report.Text(resDyn.Sources))
			}
			for _, std := range [][]string{{"-x", "c", "-std=c11"}, {"-x", "c++", "-std=c++17"}} {
				runTool(t, dynDir, tools.Clang, append(append([]string{"--target=x86_64-pc-windows-msvc", "-ffreestanding", "-Wall", "-Werror", "-fsyntax-only"}, std...), filepath.Join(dynDir, "sanslib.h"))...)
			}
			hostExe := clangHost(t, tools, dynDir, "host", sansHostC, filepath.Join(dynDir, "sanslib.lib"), k32)
			if _, stderr, code := runExe(t, types.X86_64Windows, hostExe, ""); code != 0 {
				t.Errorf("dynamic host exit %d (want 0), stderr=%s", code, stderr)
			}
			loadExe := clangHost(t, tools, dynDir, "load", sansLoadC, k32)
			if _, stderr, code := runExe(t, types.X86_64Windows, loadExe, ""); code != 42 {
				t.Errorf("LoadLibrary host exit %d (want 42), stderr=%s", code, stderr)
			}

			stDir := t.TempDir()
			resSt, pathsSt, _ := buildWithOpts(t, sansLibPkg(t, "sanslib", "static", "none", sansLibSource), types.X86_64Windows, m.prof, m.ltoOff, t.TempDir(), stDir, false)
			defer clean(t, resSt)
			if len(pathsSt) != 1 || filepath.Base(pathsSt[0]) != "sanslib.lib" {
				t.Fatalf("static paths=%v\n%s", pathsSt, resSt.Report.Text(resSt.Sources))
			}
			// kernel32.lib covers the host's CreateThread/ExitProcess; the .lib supplies sanslib and std.
			stExe := clangHost(t, tools, stDir, "host", sansHostC, pathsSt[0], k32)
			if _, stderr, code := runExe(t, types.X86_64Windows, stExe, ""); code != 0 {
				t.Errorf("static host exit %d (want 0), stderr=%s", code, stderr)
			}
		})
	}
}

func TestLibSansRuntime_PrekeyStdObjAndVerify(t *testing.T) {
	t.Parallel()
	tools := needTools(t)
	_ = tools
	srcA := `import std.math

export extern CalcA(x: f64): f64 {
    return math.Sin(x) + 1.0
}
`
	srcB := `import std.math

export extern CalcB(x: f64): f64 {
    return math.Sin(x) + 2.0
}
`
	wsA := sansLibPkg(t, "liba", "static", "none", srcA)
	wsB := sansLibPkg(t, "libb", "static", "none", srcB)
	wsBRuntime := sansLibPkg(t, "libb", "dynamic", "", srcB)

	buildID := source.HashString("test", "sansrt-reuse")
	modes := []struct {
		name   string
		prof   types.Profile
		ltoOff bool
	}{
		{"dev", types.Dev, false},
		{"release", types.Release, false},
		{"release-lto-off", types.Release, true},
	}

	run := func(root, cacheDir, outDir string, prof types.Profile, ltoOff bool, id source.Hash, verify bool) ([]string, []PackEvent, Result) {
		var mu sync.Mutex
		var events []PackEvent
		cfg := Config{
			Root:         root,
			Target:       types.X86_64Windows,
			Profile:      prof,
			LTOOff:       ltoOff,
			BuildID:      id,
			Tools:        tools,
			CacheDir:     cacheDir,
			ReleaseFront: true,
			CacheVerify:  verify,
			TestHooks: TestHooks{
				OnPack: func(e PackEvent) {
					mu.Lock()
					events = append(events, e)
					mu.Unlock()
				},
			},
		}
		s, err := NewSession(cfg)
		if err != nil {
			t.Fatal(err)
		}
		res, paths, err := s.Build(outDir)
		if err != nil {
			t.Fatal(err)
		}
		return paths, events, res
	}

	for _, m := range modes {
		t.Run(m.name, func(t *testing.T) {
			cacheDir := t.TempDir()
			paths1, cold, res1 := run(wsA, cacheDir, t.TempDir(), m.prof, m.ltoOff, buildID, false)
			clean(t, res1)
			if len(paths1) != 1 || len(res1.Report.Diags) != 0 {
				t.Fatalf("cold liba failed: paths=%v\n%s", paths1, res1.Report.Text(res1.Sources))
			}
			if len(cold) == 0 {
				t.Fatalf("expected pack events for cold build")
			}

			// Warm prekey hit on wsA (non-verify build reuses all keyed packs).
			paths2, warm, res2 := run(wsA, cacheDir, t.TempDir(), m.prof, m.ltoOff, buildID, false)
			clean(t, res2)
			if len(paths2) != 1 || len(res2.Report.Diags) != 0 {
				t.Fatalf("warm liba failed: paths=%v\n%s", paths2, res2.Report.Text(res2.Sources))
			}
			warmChecked := 0
			for _, e := range warm {
				if !e.HasPre {
					continue
				}
				warmChecked++
				if e.Emitted {
					t.Errorf("warm sans-runtime pack %s (%s) missed prekey: Emitted=true", e.Name, e.First)
				}
			}
			if warmChecked == 0 {
				t.Fatalf("warm build had no prekey-enabled packs")
			}

			// MK_CACHE_VERIFY clean pass on wsA.
			pathsVerify, _, resVerify := run(wsA, cacheDir, t.TempDir(), m.prof, m.ltoOff, buildID, true)
			clean(t, resVerify)
			if len(pathsVerify) != 1 || len(resVerify.Report.Diags) != 0 {
				t.Fatalf("verify liba failed: paths=%v\n%s", pathsVerify, resVerify.Report.Text(resVerify.Sources))
			}

			// Distinct runtime: "none" workspace reuses std.* objects in shared cache.
			pathsB, cross, resB := run(wsB, cacheDir, t.TempDir(), m.prof, m.ltoOff, buildID, false)
			clean(t, resB)
			if len(pathsB) != 1 || len(resB.Report.Diags) != 0 {
				t.Fatalf("cross wsB failed: paths=%v\n%s", pathsB, resB.Report.Text(resB.Sources))
			}
			stdSeen := 0
			for _, e := range cross {
				if !strings.HasPrefix(e.First, "std.") {
					continue
				}
				stdSeen++
				if !e.HasPre || e.Emitted {
					t.Errorf("wsB std pack %s (%s) missed reuse: HasPre=%v Emitted=%v", e.Name, e.First, e.HasPre, e.Emitted)
				}
			}
			if stdSeen == 0 {
				t.Fatalf("expected std.* packs in wsB build")
			}

			// Changing LTOOff or BuildID must miss cleanly.
			_, diffID, resID := run(wsB, cacheDir, t.TempDir(), m.prof, m.ltoOff, source.HashString("test", "other-id"), false)
			clean(t, resID)
			emittedAfterID := false
			for _, e := range diffID {
				if strings.HasPrefix(e.First, "std.") && e.Emitted {
					emittedAfterID = true
					break
				}
			}
			if !emittedAfterID {
				t.Errorf("changing BuildID did not miss std.* object cache")
			}

			// Building a normal runtime ("") library in the same shared CacheDir still emits runtime hooks cleanly.
			outRt := t.TempDir()
			pathsRt, _, resRt := run(wsBRuntime, cacheDir, outRt, m.prof, m.ltoOff, buildID, false)
			clean(t, resRt)
			if len(pathsRt) != 1 || len(resRt.Report.Diags) != 0 {
				t.Fatalf("runtime libb failed: paths=%v\n%s", pathsRt, resRt.Report.Text(resRt.Sources))
			}
			hdrRt := readFile(t, filepath.Join(outRt, "libb.h"))
			if !strings.Contains(hdrRt, "libb_mk_start") || !strings.Contains(hdrRt, "libb_mk_stop") {
				t.Errorf("standard runtime header missing mk_start/mk_stop after sans-runtime cache warm:\n%s", hdrRt)
			}
		})
	}
}
