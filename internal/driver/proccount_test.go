// Why: object-cache hits and the direct native backend avoid clang, but
// they do not necessarily avoid the release MIR rewrites.
// What: tests of the build's process events, body counts and object keys.
// How: build a small program with cold and warm stores, and exercise the
// body pass on two known MIR bodies and two entries that own no body.

package driver

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"mk/internal/cache"
	"mk/internal/lower"
	"mk/internal/mir"
	"mk/internal/mono"
	"mk/internal/source"
	"mk/internal/toolchain"
	"mk/internal/types"
)

const processCountSource = `Twice(n: int): int {
    return n +% n
}

export Main(sys: &System): int {
    return Twice(sys.args.Len()) -% 2
}
`

type processCountRun struct {
	r      Result
	exe    []byte
	packs  map[string]PackEvent
	counts map[string]int
}

func buildProcessCount(t *testing.T, cfg Config, observe, packs bool) processCountRun {
	t.Helper()
	var mu sync.Mutex
	run := processCountRun{counts: make(map[string]int), packs: make(map[string]PackEvent)}
	if observe {
		cfg.TestHooks.OnProcess = func(tool, class string) {
			switch class {
			case "compile", "thin-backend", "probe", "cimport":
				if tool != toolchain.NameClang {
					t.Errorf("%s ran %q, want clang", class, tool)
				}
			case "index-link", "final-link":
				if tool != toolchain.NameLLDLink && tool != toolchain.NameLLD {
					t.Errorf("%s ran %q, want a COFF linker", class, tool)
				}
			case "other":
			default:
				t.Errorf("unexpected process class %q for %q", class, tool)
			}
			mu.Lock()
			run.counts[class]++
			mu.Unlock()
		}
	}
	if packs {
		cfg.TestHooks.OnPack = func(ev PackEvent) {
			mu.Lock()
			run.packs[ev.Name] = ev
			mu.Unlock()
		}
	}
	s, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r, paths, err := s.Build(filepath.Join(t.TempDir(), "count.exe"))
	if err != nil {
		t.Fatal(err)
	}
	clean(t, r)
	if len(paths) != 1 {
		t.Fatalf("build returned %d paths, want one", len(paths))
	}
	run.r = r
	run.exe, err = os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func (r processCountRun) log(t *testing.T, step string) {
	t.Helper()
	c := r.counts
	t.Logf("%s: compile=%d thin-backend=%d index-link=%d final-link=%d probe=%d cimport=%d other=%d CGBodyRuns=%d CGBodyRewritten=%d",
		step, c["compile"], c["thin-backend"], c["index-link"], c["final-link"], c["probe"], c["cimport"], c["other"],
		r.r.Trace.CGBodyRuns, r.r.Trace.CGBodyRewritten)
}

func TestProcessCount_DevBackends(t *testing.T) {
	tools := needTools(t)
	root := filepath.Join(writeTree(t, map[string]string{"count.mk": processCountSource}), "count.mk")
	for _, tc := range []struct {
		name    string
		backend BackendMode
	}{
		{"LLVM", BackendLLVM},
		{"native", BackendNative},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{Root: root, LLVMDir: tools.Dir, Target: types.X86_64Windows, Backend: tc.backend,
				CacheDir: t.TempDir(), Jobs: 2, BuildID: source.HashString("test", "process-count")}
			cold := buildProcessCount(t, cfg, true, false)
			warm := buildProcessCount(t, cfg, true, false)
			cold.log(t, "cold")
			warm.log(t, "warm")
			compiled := cold.counts["compile"]
			packCount := len(cold.r.Trace.PacksCompiled)
			if compiled == 0 || tc.backend == BackendLLVM && compiled != packCount ||
				tc.backend == BackendNative && compiled >= packCount {
				t.Errorf("got %d compile processes for %d built packs on %s", compiled, packCount, tc.name)
			}
			if cold.counts["final-link"] != 1 || cold.counts["index-link"] != 0 || cold.counts["thin-backend"] != 0 {
				t.Errorf("dev should start one final linker only, got %v", cold.counts)
			}
			maxProbe := 0
			if runtime.GOOS == "windows" {
				// Windows toolchain discovery always probes clang --version
				// rather than reusing a stat-only memo.
				maxProbe = 1
			}
			warmUnexpected := warm.counts["probe"] > maxProbe
			for class, n := range warm.counts {
				if class != "probe" && n != 0 {
					warmUnexpected = true
				}
			}
			if warmUnexpected || len(warm.r.Trace.PacksCompiled) != 0 || !bytes.Equal(cold.exe, warm.exe) {
				t.Errorf("unchanged warm build launched tools, compiled packs or changed the executable: %v", warm.counts)
			}
			for _, r := range []processCountRun{cold, warm} {
				if r.r.Trace.CGBodyRuns != 0 || r.r.Trace.CGBodyRewritten != 0 {
					t.Errorf("dev ran the optimized body pass: %+v", r.r.Trace)
				}
			}
		})
	}
}

func TestProcessCount_CPUFloor(t *testing.T) {
	var events []string
	tl := needTools(t).WithProcessObserver(func(tool, class string) {
		events = append(events, tool+"/"+class)
	})
	w := newWorld(Config{Target: types.X86_64Windows, Jobs: 1})
	const cpu = "x86-64-v2"
	if d := w.cpuFloor(context.Background(), tl, w.cfg.Target.LLVMTriple, cpu, cpu); d != nil {
		t.Fatalf("CPU floor rejected %s: %v", cpu, d)
	}
	if !slices.Equal(events, []string{"clang/probe"}) {
		t.Errorf("CPU-floor events = %v, want [clang/probe]", events)
	}
}

func TestProcessCount_CorpusDiscovery(t *testing.T) {
	var compiles atomic.Int64
	cfg := Config{Target: types.X86_64Windows, LLVMDir: needTools(t).Dir, CacheDir: t.TempDir(), Jobs: 2,
		TestHooks: TestHooks{OnProcess: func(tool, class string) {
			if tool == toolchain.NameClang && class == "compile" {
				compiles.Add(1)
			}
		}}}
	c, err := NewCorpusSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	out := unitOutcome(t, c, "process#1", processCountSource, UnitBuild)
	if !out.Built || out.Ran || compiles.Load() == 0 {
		t.Errorf("corpus unit built=%v ran=%v compile launches=%d, want a compiled unit not run",
			out.Built, out.Ran, compiles.Load())
	}
}

func TestProcessCount_ReleaseBuild(t *testing.T) {
	root := filepath.Join(writeTree(t, map[string]string{"count.mk": processCountSource}), "count.mk")
	cfg := Config{Root: root, Tools: needTools(t), Target: types.X86_64Windows, Profile: types.Release,
		CacheDir: t.TempDir(), Jobs: 2, BuildID: source.HashString("test", "release-process-count")}
	cold := buildProcessCount(t, cfg, true, true)
	cold.log(t, "cold ThinLTO")
	if n := len(cold.packs); n < 2 || cold.counts["compile"] != n || cold.counts["thin-backend"] != n-1 ||
		cold.counts["index-link"] != 1 || cold.counts["final-link"] != 1 {
		t.Fatalf("got %v for %d packs including support, want one compile per pack, backends for all but support, and two links", cold.counts, n)
	}
	if cold.r.Trace.CGBodyRewritten <= 0 || cold.r.Trace.CGBodyRuns < cold.r.Trace.CGBodyRewritten {
		t.Fatalf("unexpected release body runs/rewrites: %d/%d", cold.r.Trace.CGBodyRuns, cold.r.Trace.CGBodyRewritten)
	}
	warm := buildProcessCount(t, cfg, true, true)
	warm.log(t, "warm ThinLTO")
	if warm.r.Trace.CGBodyRuns != cold.r.Trace.CGBodyRuns || warm.r.Trace.CGBodyRewritten != cold.r.Trace.CGBodyRewritten ||
		warm.counts["compile"] != 0 || warm.counts["final-link"] != 0 || warm.counts["index-link"] != 0 || warm.counts["thin-backend"] != 0 {
		t.Errorf("pack-cache hits should not bypass the body pass or start a compile or link")
	}

	cfg.CacheDir = t.TempDir()
	plain := buildProcessCount(t, cfg, false, true)
	if !bytes.Equal(cold.exe, plain.exe) || len(cold.packs) != len(plain.packs) {
		t.Fatal("enabling the observer changed executable bytes or pack count")
	}
	for name, ev := range cold.packs {
		if want, ok := plain.packs[name]; !ok || ev.Obj != want.Obj {
			t.Errorf("pack %s observer-on key %v, observer-off key %v", name, ev.Obj, want.Obj)
		}
	}

	cfg.LTOOff, cfg.CacheDir = true, t.TempDir()
	prime := buildProcessCount(t, cfg, true, true)
	st, err := cache.Open(cfg.CacheDir, cache.Options{})
	if err != nil {
		t.Fatal(err)
	}
	support, ok := prime.packs["support"]
	if !ok {
		t.Fatal("missing support pack event")
	}
	if err := st.RemoveFile(cache.KindObj, support.Obj); err != nil {
		t.Fatal(err)
	}
	binDir, err := st.Dir("bin")
	if err != nil {
		t.Fatal(err)
	}
	stored, err := filepath.Glob(filepath.Join(binDir, "*", "count.exe"))
	if err != nil || len(stored) != 1 {
		t.Fatalf("want one stored executable, got %v (%v)", stored, err)
	}
	if err := os.Remove(stored[0]); err != nil {
		t.Fatal(err)
	}
	relink := buildProcessCount(t, cfg, true, true)
	relink.log(t, "support-only miss with LTO off")
	if relink.counts["compile"] != 1 || relink.counts["final-link"] != 1 ||
		relink.counts["index-link"] != 0 || relink.counts["thin-backend"] != 0 ||
		len(relink.r.Trace.PacksCompiled) != 1 || relink.r.Trace.PacksCompiled[0] != "support" {
		t.Fatalf("support-only miss ran unexpected processes: %v, packs %v", relink.counts, relink.r.Trace.PacksCompiled)
	}
	if !bytes.Equal(prime.exe, relink.exe) {
		t.Error("support-only relink changed executable bytes")
	}

	// OnPack bypasses the whole-build cache. With only OnProcess enabled,
	// the first build can record a fast snapshot and the next can use it.
	buildProcessCount(t, cfg, true, false)
	fast := buildProcessCount(t, cfg, true, false)
	fast.log(t, "whole-build hit with LTO off")
	if len(fast.counts) != 0 || fast.r.Trace.CGBodyRuns != 0 || fast.r.Trace.CGBodyRewritten != 0 ||
		!bytes.Equal(relink.exe, fast.exe) {
		t.Errorf("whole-build hit observed unexpected work or changed the executable")
	}
}

func TestCGBodyCounts_OptimizedInstances(t *testing.T) {
	for _, tc := range []struct {
		name          string
		profile       types.Profile
		runs, rewrite int
	}{
		{"dev", types.Dev, 0, 0},
		{"release", types.Release, 2, 1},
		{"checked", types.Checked, 2, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(Config{Profile: tc.profile, Jobs: 2})
			w.sem5 = &semantics{lcfg: &lower.Config{Types: w.tab}}
			body := func(unreachable bool) *mir.Body {
				b := mir.NewBody(types.NoItem, source.Span{File: 1, End: 1}, types.Void)
				i := b.AddBlock(mir.OriginBody, mir.NoDefer)
				b.Blocks[i].Term = mir.Terminator{Kind: mir.TermReturn}
				if unreachable {
					i = b.AddBlock(mir.OriginBody, mir.NoDefer)
					b.Blocks[i].Term = mir.Terminator{Kind: mir.TermPanic, Panic: types.PanicBounds}
				}
				return b
			}
			unchanged, changed := body(false), body(true)
			in := &mono.Instances{List: []mono.Instance{
				{Body: unchanged}, {Body: changed}, {Body: changed, ShareOf: 2}, {},
			}}
			u := w.unitOf(in, nil, nil)
			r := (&pipeline{}).result(w, 0)
			if r.Trace.CGBodyRuns != tc.runs || r.Trace.CGBodyRewritten != tc.rewrite {
				t.Errorf("body runs/rewrites = %d/%d, want %d/%d",
					r.Trace.CGBodyRuns, r.Trace.CGBodyRewritten, tc.runs, tc.rewrite)
			}
			if u.Funcs[0].Body != unchanged || (u.Funcs[1].Body != changed) != (tc.rewrite != 0) ||
				u.Funcs[2].Body != nil || u.Funcs[3].Body != nil || len(changed.Blocks) != 2 {
				t.Error("body pass changed its inputs or selected the wrong bodies")
			}
		})
	}
}
