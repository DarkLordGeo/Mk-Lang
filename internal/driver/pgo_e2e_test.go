// Why: profile-guided optimization spans the runtime (writing profiles),
// mk profile merge and codegen (branch weights); only a real run shows the
// pieces fit.
// What: pgoLoopProgram, TestPGOEndToEnd, TestPGOVPEndToEnd and
// TestPGOVPWithPanicHook, on x86_64-windows natively and x86_64-linux through
// the target's runner.
// How: the instrumented program writes <name>-<pid>.mkprof into
// MK_PROFILE_DIR at exit (std/rt/profile.mk); two runs are merged and the
// --pgo build's IR must carry the merged entry count and branch weights.
// MK_PROFILE_DIR is given as the runner's path and passed through WSLENV.

package driver

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mk/internal/pgo"
	"mk/internal/toolchain"
	"mk/internal/types"
)

// pgoLoopProgram calls Pick(i) for i in 0..10: Pick's entry runs 10 times,
// the x > 3 edge 6 times and the other 4. The exit status is 0.
const pgoLoopProgram = "Pick(x: int): int {\n    if x > 3 {\n        return 1\n    }\n    return 2\n}\n\n" +
	"export Main(sys: &System): int {\n    var s := 0\n    for i in 0..10 {\n        s += Pick(i)\n    }\n    return s - 14\n}\n"

// pgoBuildExe is one release build of root with mode and file into out; it
// returns the result and every pack's .ll text by pack name.
func pgoBuildExe(t *testing.T, target types.Target, root string, mode PGOMode, file, out string, timings bool) (Result, map[string]string) {
	t.Helper()
	var mu sync.Mutex
	lls := map[string]string{}
	cfg := Config{Root: root, Target: target, Profile: types.Release, PGO: mode, PGOFile: file,
		Tools: needTools(t), TestHooks: TestHooks{OnLL: func(name, ll string) {
			mu.Lock()
			lls[name] = ll
			mu.Unlock()
		}}}
	if timings {
		cfg.Timings = &bytes.Buffer{}
	}
	s, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r, _, err := s.Build(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Report.Diags) > 0 {
		skipKnownBlockers(t, r)
		t.Fatalf("build:\n%s", r.Report.Text(r.Sources))
	}
	return r, lls
}

// runWithProfileDir runs exe through the target's runner prefix (none for
// the host) with MK_PROFILE_DIR=dir, as the runner sees the path; through
// wsl.exe the variable is passed by WSLENV. It wants status 0 and no
// output.
func runWithProfileDir(t *testing.T, prefix []string, exe, dir string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	argv := append(append([]string(nil), prefix...), toolchain.HostPathFor(prefix, exe))
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), "MK_PROFILE_DIR="+toolchain.HostPathFor(prefix, dir))
	if len(prefix) > 0 {
		wslenv := "MK_PROFILE_DIR"
		if old := os.Getenv("WSLENV"); old != "" {
			wslenv = old + ":" + wslenv
		}
		cmd.Env = append(cmd.Env, "WSLENV="+wslenv)
	}
	var o bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &o
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s: %v\n%s", exe, err, o.String())
	}
	if o.Len() != 0 {
		t.Fatalf("%s printed %q", exe, o.String())
	}
}

// readProfile reads a .mkprof and returns Pick's record.
func readProfile(t *testing.T, path string) pgo.Record {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	p, err := pgo.Read(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	for _, r := range p.Records {
		if r.Key == "mk.main.Pick" {
			return r
		}
	}
	t.Fatalf("%s has no record of mk.main.Pick (%d records)", path, len(p.Records))
	return pgo.Record{}
}

// pickDef is the text of Pick's definition in the packs, through its
// closing brace, plus the module's metadata lines.
func pickDef(t *testing.T, lls map[string]string) (string, string) {
	t.Helper()
	for _, ll := range lls {
		for _, def := range strings.Split(ll, "\ndefine ")[1:] {
			if strings.HasPrefix(def[strings.Index(def, "@"):], "@mk.main.Pick(") {
				return def[:strings.Index(def, "\n}\n")], ll
			}
		}
	}
	t.Fatal("no definition of mk.main.Pick in the packs")
	return "", ""
}

// TestPGOEndToEnd: a --pgo-gen run, mk profile merge and a --pgo build
// work and change Pick's entry count and branch weights, on both targets.
func TestPGOEndToEnd(t *testing.T) {
	for _, target := range []types.Target{types.X86_64Windows, types.X86_64Linux} {
		t.Run(target.Name, func(t *testing.T) {
			pgoEndToEnd(t, target, runner(t, target))
		})
	}
}

func pgoEndToEnd(t *testing.T, target types.Target, prefix []string) {
	dir := writeTree(t, map[string]string{"p.mk": pgoLoopProgram})
	root := filepath.Join(dir, "p.mk")
	exe := filepath.Join(t.TempDir(), "p"+exeSuffix(target))
	_, gen := pgoBuildExe(t, target, root, PGOGen, "", exe, false)
	sum, n := profileRecord(t, gen["support"], "mk.main.Pick")

	// Two runs write two profiles (distinct pids) into one directory.
	profDir := t.TempDir()
	runWithProfileDir(t, prefix, exe, profDir)
	runWithProfileDir(t, prefix, exe, profDir)
	files, err := filepath.Glob(filepath.Join(profDir, "p-*.mkprof"))
	if err != nil || len(files) != 2 {
		t.Fatalf("profiles written: %q (%v), want two p-<pid>.mkprof", files, err)
	}
	one := readProfile(t, files[0])
	if one.Checksum != sum || len(one.Counts) != n {
		t.Fatalf("the run's record of Pick: checksum %x, %d counters; the build's table: %x, %d", one.Checksum, len(one.Counts), sum, n)
	}
	if one.Counts[0] != 10 || one.Counts[1]+one.Counts[2] != 10 || one.Counts[1]*one.Counts[2] != 24 {
		t.Fatalf("one run's counts of Pick %v, want the entry 10 and the if's edges 6 and 4", one.Counts)
	}

	// mk profile merge sums them.
	merged := filepath.Join(t.TempDir(), "merged.mkprof")
	if _, err := MergeProfiles(merged, files); err != nil {
		t.Fatal(err)
	}
	m := readProfile(t, merged)
	for i := range m.Counts {
		if m.Counts[i] != 2*one.Counts[i] {
			t.Fatalf("merged counts %v, want twice %v", m.Counts, one.Counts)
		}
	}

	// The --pgo build carries them: entry count 20, branch weights from the
	// if's edge counts, and the program still runs.
	out := filepath.Join(t.TempDir(), "q"+exeSuffix(target))
	r, use := pgoBuildExe(t, target, root, PGOUse, merged, out, true)
	def, _ := pickDef(t, use)
	ll := strings.Join(mapValues(use), "\n")
	if !strings.Contains(ll, fmt.Sprintf(`!"function_entry_count", i64 %d}`, m.Counts[0])) {
		t.Errorf("no function_entry_count %d in the packs; Pick:\n%s", m.Counts[0], def)
	}
	ws := pgo.Weights(m.Counts[1:3])
	want := fmt.Sprintf(`!"branch_weights", i32 %d, i32 %d}`, ws[0], ws[1])
	alt := fmt.Sprintf(`!"branch_weights", i32 %d, i32 %d}`, ws[1], ws[0])
	if !strings.Contains(ll, want) && !strings.Contains(ll, alt) {
		t.Errorf("no branch_weights %v in the packs; Pick:\n%s", ws, def)
	}
	if !strings.Contains(def, "!prof") {
		t.Errorf("Pick carries no !prof:\n%s", def)
	}
	if len(r.PGOStale) != 0 {
		t.Errorf("PGOStale %q with a fresh profile", r.PGOStale)
	}
	runWithProfileDir(t, prefix, out, t.TempDir())

	// An edited Pick (another CFG) makes its record stale: no weights, and
	// --timings names it.
	edited := strings.Replace(pgoLoopProgram, "    return 2\n}", "    if x > 1 {\n        return 2\n    }\n    return 2\n}", 1)
	if err := os.WriteFile(root, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	var tim bytes.Buffer
	r, use = pgoBuildExe(t, target, root, PGOUse, merged, filepath.Join(t.TempDir(), "e"+exeSuffix(target)), true)
	if def, _ := pickDef(t, use); strings.Contains(def, "!prof") {
		t.Errorf("a stale record still gives Pick weights:\n%s", def)
	}
	if len(r.PGOStale) != 1 || r.PGOStale[0] != "mk.main.Pick" {
		t.Errorf("PGOStale %q, want [mk.main.Pick]", r.PGOStale)
	}
	if err := r.WriteTimings(&tim); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tim.String(), "pgo stale mk.main.Pick\n") {
		t.Errorf("--timings output has no stale line:\n%s", tim.String())
	}
}

func mapValues(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

const pgoVPProgram = `HotFn(x: int): int {
    return x + 3
}

ColdFn(x: int): int {
    return x + 10
}

Apply(f: fn(int): int, x: int): int {
    return f(x)
}

export Main(sys: &System): int {
    var s := 0
    for i in 0..20 {
        if i == 19 {
            s += Apply(ColdFn, i)
        } else {
            s += Apply(HotFn, i)
        }
    }
    // sum(0..19) = 190; 19*3 + 10 = 67; total = 257
    return s - 257
}
`

func readAllRecords(t *testing.T, path string) *pgo.Profile {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	p, err := pgo.Read(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return p
}

// TestPGOVPEndToEnd verifies indirect-call value profiling end-to-end:
// --pgo-gen collects top-2 target frequencies and resolves them via ProfileVPTargets
// into the MKVP section of .mkprof, mk profile merge combines multiple runs,
// and --pgo emits !prof !{"VP", i32 0, ...} metadata on the indirect call site.
func TestPGOVPEndToEnd(t *testing.T) {
	for _, target := range []types.Target{types.X86_64Windows, types.X86_64Linux} {
		t.Run(target.Name, func(t *testing.T) {
			prefix := runner(t, target)
			dir := writeTree(t, map[string]string{"p.mk": pgoVPProgram})
			root := filepath.Join(dir, "p.mk")
			exe := filepath.Join(t.TempDir(), "vp"+exeSuffix(target))
			_, _ = pgoBuildExe(t, target, root, PGOGen, "", exe, false)

			profDir := t.TempDir()
			runWithProfileDir(t, prefix, exe, profDir)
			runWithProfileDir(t, prefix, exe, profDir)
			files, err := filepath.Glob(filepath.Join(profDir, "vp-*.mkprof"))
			if err != nil || len(files) != 2 {
				t.Fatalf("VP profiles written: %q (%v), want 2", files, err)
			}

			one := readAllRecords(t, files[0])
			var applyRec *pgo.Record
			for i := range one.Records {
				if one.Records[i].Key == "mk.main.Apply" {
					applyRec = &one.Records[i]
					break
				}
			}
			if applyRec == nil {
				t.Fatalf("mk.main.Apply missing from profile %s", files[0])
			}
			if len(applyRec.VP) != 1 || applyRec.VP[0].Total != 20 {
				t.Fatalf("Apply VP = %+v, want 1 site with Total=20", applyRec.VP)
			}
			hotGUID := pgo.GUID("mk.main.HotFn")
			coldGUID := pgo.GUID("mk.main.ColdFn")
			countsByGUID := map[uint64]uint64{}
			for _, tgt := range applyRec.VP[0].Targets {
				countsByGUID[tgt.GUID] = tgt.Count
			}
			if countsByGUID[hotGUID] != 19 || countsByGUID[coldGUID] != 1 {
				t.Fatalf("VP target counts = %v, want HotFn(%d)=19 ColdFn(%d)=1", countsByGUID, hotGUID, coldGUID)
			}

			merged := filepath.Join(t.TempDir(), "merged.mkprof")
			if _, err := MergeProfiles(merged, files); err != nil {
				t.Fatal(err)
			}
			mp := readAllRecords(t, merged)
			sites, ok := mp.LookupVP("mk.main.Apply", applyRec.Checksum)
			if !ok || len(sites) != 1 || sites[0].Total != 40 {
				t.Fatalf("merged LookupVP = (%+v, %v), want Total=40", sites, ok)
			}

			out := filepath.Join(t.TempDir(), "vp-opt"+exeSuffix(target))
			r, use := pgoBuildExe(t, target, root, PGOUse, merged, out, false)
			if len(r.PGOStale) != 0 {
				t.Errorf("unexpected stale records: %q", r.PGOStale)
			}
			ll := strings.Join(mapValues(use), "\n")
			wantMD := fmt.Sprintf(`!"VP", i32 0, i64 40, i64 %d, i64 38, i64 %d, i64 2}`, hotGUID, coldGUID)
			if !strings.Contains(ll, wantMD) {
				t.Errorf("missing merged VP metadata %q in emitted IR", wantMD)
			}
			runWithProfileDir(t, prefix, out, t.TempDir())
		})
	}
}

const pgoVPPanicHookProgram = `import std.atomic
import std.runtime

var HookCalls: atomic.Atomic[u64] = atomic.Atomic[u64].New(0)

export extern MkPanicHook(info: &runtime.PanicInfo) {
    _ = info
    _ = HookCalls.FetchAdd(1, atomic.SeqCst)
}

HotFn(x: int): int {
    return x + 3
}

ColdFn(x: int): int {
    return x + 10
}

Apply(f: fn(int): int, x: int): int {
    return f(x)
}

CallHook(f: fn(&runtime.PanicInfo), info: &runtime.PanicInfo) {
    f(info)
}

export Main(sys: &System): int {
    _ = sys
    var s := 0
    for i in 0..20 {
        if i == 19 {
            s += Apply(ColdFn, i)
        } else {
            s += Apply(HotFn, i)
        }
    }
    info := runtime.PanicInfo(code: 1, message: "probe", file: "p.mk", line: 1, column: 1)
    for _ in 0..5 {
        CallHook(MkPanicHook, &info)
    }
    if HookCalls.Load(atomic.SeqCst) != 5 {
        return 2
    }
    return s - 257
}
`

const pgoVPPanicHookWinProgram = `import std.raw
import std.runtime

extern GetStdHandle(n: u32): *u8
extern WriteFile(h: *u8, buf: *u8, n: u32, done: *u32, ov: *u8): i32

Say(s: str) {
    var done: u32 = 0
    unsafe "a console write of s's bytes" {
        _ = WriteFile(GetStdHandle(0xFFFFFFF4), raw.StrData(s), Trunc[u32](s.Len()), raw.Of(&done), raw.Null[u8]())
    }
}

export extern MkPanicHook(info: &runtime.PanicInfo) {
    Say("pgo-hook ")
    Say(info.message)
    Say("\n")
}

HotFn(x: int): int {
    return x + 3
}

Apply(f: fn(int): int, x: int): int {
    return f(x)
}

export Main(sys: &System): int {
    if sys.args.Len() > 1 {
        Panic("boom")
    }
    var s := 0
    for i in 0..10 {
        s += Apply(HotFn, i)
    }
    return s - 75
}
`

// pgoBuildExeOpt is pgoBuildExe with an optional --lto=off override.
func pgoBuildExeOpt(t *testing.T, target types.Target, root string, mode PGOMode, file, out string, ltoOff bool) (Result, map[string]string) {
	t.Helper()
	var mu sync.Mutex
	lls := map[string]string{}
	cfg := Config{Root: root, Target: target, Profile: types.Release, LTOOff: ltoOff, PGO: mode, PGOFile: file,
		Tools: needTools(t), TestHooks: TestHooks{OnLL: func(name, ll string) {
			mu.Lock()
			lls[name] = ll
			mu.Unlock()
		}}}
	s, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r, _, err := s.Build(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Report.Diags) > 0 {
		skipKnownBlockers(t, r)
		t.Fatalf("build:\n%s", r.Report.Text(r.Sources))
	}
	return r, lls
}

// TestPGOVPWithPanicHook verifies --pgo-gen and --pgo builds when a hosted
// program defines export extern MkPanicHook alongside indirect calls, under
// both --lto=on and --lto=off: ProfileVPTargets resolves @MkPanicHook to the
// user's strong definition, and the user's hook runs on panic.
func TestPGOVPWithPanicHook(t *testing.T) {
	for _, target := range []types.Target{types.X86_64Windows, types.X86_64Linux} {
		for _, ltoOff := range []bool{false, true} {
			modeName := "lto-on"
			if ltoOff {
				modeName = "lto-off"
			}
			t.Run(target.Name+"/"+modeName, func(t *testing.T) {
				prefix := runner(t, target)
				dir := writeTree(t, map[string]string{"p.mk": pgoVPPanicHookProgram})
				root := filepath.Join(dir, "p.mk")
				genExe := filepath.Join(t.TempDir(), "hookvp"+exeSuffix(target))
				_, _ = pgoBuildExeOpt(t, target, root, PGOGen, "", genExe, ltoOff)

				profDir := t.TempDir()
				runWithProfileDir(t, prefix, genExe, profDir)
				files, err := filepath.Glob(filepath.Join(profDir, "hookvp-*.mkprof"))
				if err != nil || len(files) != 1 {
					t.Fatalf("VP profiles written: %q (%v), want 1", files, err)
				}
				prof := readAllRecords(t, files[0])
				hookGUID := pgo.GUID("MkPanicHook")
				hotGUID := pgo.GUID("mk.main.HotFn")
				coldGUID := pgo.GUID("mk.main.ColdFn")
				gotApply, gotHook := false, false
				for _, rec := range prof.Records {
					if rec.Key == "mk.main.Apply" && len(rec.VP) == 1 && rec.VP[0].Total == 20 {
						counts := map[uint64]uint64{}
						for _, tgt := range rec.VP[0].Targets {
							counts[tgt.GUID] = tgt.Count
						}
						if counts[hotGUID] == 19 && counts[coldGUID] == 1 {
							gotApply = true
						}
					}
					if rec.Key == "mk.main.CallHook" && len(rec.VP) == 1 && rec.VP[0].Total == 5 {
						for _, tgt := range rec.VP[0].Targets {
							if tgt.GUID == hookGUID && tgt.Count == 5 {
								gotHook = true
							}
						}
					}
				}
				if !gotApply || !gotHook {
					t.Fatalf("missing expected VP records (apply=%v, hook=%v) in %s", gotApply, gotHook, files[0])
				}

				merged := filepath.Join(t.TempDir(), "merged.mkprof")
				if _, err := MergeProfiles(merged, files); err != nil {
					t.Fatal(err)
				}
				optExe := filepath.Join(t.TempDir(), "hookvp-opt"+exeSuffix(target))
				r, use := pgoBuildExeOpt(t, target, root, PGOUse, merged, optExe, ltoOff)
				if len(r.PGOStale) != 0 {
					t.Errorf("unexpected stale records: %q", r.PGOStale)
				}
				ll := strings.Join(mapValues(use), "\n")
				wantHookMD := fmt.Sprintf(`!"VP", i32 0, i64 5, i64 %d, i64 5}`, hookGUID)
				if !strings.Contains(ll, wantHookMD) {
					t.Errorf("missing MkPanicHook VP metadata %q in emitted IR", wantHookMD)
				}
				runWithProfileDir(t, prefix, optExe, t.TempDir())

				// On Windows, also verify a panicking run invokes the strong user MkPanicHook
				// in both --pgo-gen and --pgo builds.
				if target.OS == types.OSWindows {
					winDir := writeTree(t, map[string]string{
						"pkg.mk": manifest(map[string]string{
							"name":           `"pgohook"`,
							"bins":           `[pkg.Bin(name: "pgohook", root: ".", link_script: "", cpu: "", subsystem: "", kind: "", abi: "")]`,
							"unsafe_modules": `["."]`,
						}),
						"main.mk": pgoVPPanicHookWinProgram,
					})
					winGen := filepath.Join(t.TempDir(), "pgohook-gen.exe")
					_, _ = pgoBuildExeOpt(t, target, winDir, PGOGen, "", winGen, ltoOff)
					winProfDir := t.TempDir()
					runWithProfileDir(t, prefix, winGen, winProfDir)
					_, errGen, codeGen := runExe(t, target, winGen, "", "panic")
					if codeGen != 101 || !strings.Contains(errGen, "pgo-hook boom\n") {
						t.Errorf("--pgo-gen panic hook: exit %d, stderr %q", codeGen, errGen)
					}
					winFiles, err := filepath.Glob(filepath.Join(winProfDir, "*.mkprof"))
					if err != nil || len(winFiles) != 1 {
						t.Fatalf("win profiles: %q (%v)", winFiles, err)
					}
					winMerged := filepath.Join(t.TempDir(), "win-merged.mkprof")
					if _, err := MergeProfiles(winMerged, winFiles); err != nil {
						t.Fatal(err)
					}
					winOpt := filepath.Join(t.TempDir(), "pgohook-opt.exe")
					_, _ = pgoBuildExeOpt(t, target, winDir, PGOUse, winMerged, winOpt, ltoOff)
					_, errOpt, codeOpt := runExe(t, target, winOpt, "", "panic")
					if codeOpt != 101 || !strings.Contains(errOpt, "pgo-hook boom\n") {
						t.Errorf("--pgo panic hook: exit %d, stderr %q", codeOpt, errOpt)
					}
				}
			})
		}
	}
}
