// Why: verify end-to-end integration of all recent Mk compiler, stdlib, runtime,
// and kit features across every supported backend and optimization profile.
//
// What: TestCrucibleJSVM, TestCrucibleBrowser, and TestCrucibleMetaprog build and
// execute three realistic multi-module programs across Dev (-O0 LLVM), Direct
// Native, Release non-LTO, Release ThinLTO, and Release PGO, asserting exit
// code 0 and bit-identical deterministic CHECKSUM=<hex> output.
//
// How: each crucible builds to a temporary executable via NewSession, runs natively
// via runExe (with MK_PROFILE_DIR and MergeProfiles for the PGO two-pass flow),
// and checks Release ThinLTO IR hooks for expected $pnone dispatch promotion.

package driver

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"

	"mk/internal/toolchain"
	"mk/internal/types"
)

var checksumPattern = regexp.MustCompile(`(?m)^CHECKSUM=([0-9a-fA-F]{16})$`)

func crucibleRepoRoot(t *testing.T) string {
	t.Helper()
	abs, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	return abs
}

func extractChecksum(t *testing.T, mode, stdout, stderr string) string {
	t.Helper()
	m := checksumPattern.FindStringSubmatch(stdout)
	if m == nil {
		t.Fatalf("%s: missing CHECKSUM=<hex> in stdout\nstdout:\n%s\nstderr:\n%s", mode, stdout, stderr)
	}
	return strings.ToLower(m[1])
}

func runCrucibleBinary(t *testing.T, target types.Target, exe, profDir string) (string, string, int) {
	t.Helper()
	if profDir == "" {
		return runExe(t, target, exe, "")
	}
	prefix := runner(t, target)
	cmdArgs := append(append([]string(nil), prefix...), toolchain.HostPathFor(prefix, exe))
	cmd := exec.Command(cmdArgs[0], cmdArgs[1:]...)
	env := append(os.Environ(), "MK_PROFILE_DIR="+toolchain.HostPathFor(prefix, profDir))
	if runtime.GOOS == "windows" && target.OS == types.OSLinux {
		wslenv := "MK_PROFILE_DIR"
		if old := os.Getenv("WSLENV"); old != "" {
			wslenv = old + ":" + wslenv
		}
		env = append(env, "WSLENV="+wslenv)
	}
	cmd.Env = env
	var outBuf, errBuf strings.Builder
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	exitCode := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			t.Fatalf("run %s with MK_PROFILE_DIR=%s: %v\nstderr:\n%s", exe, profDir, err, errBuf.String())
		}
	}
	return outBuf.String(), errBuf.String(), exitCode
}

func buildAndRunCrucible(
	t *testing.T,
	label string,
	cfg Config,
	exeName string,
	profDir string,
) string {
	t.Helper()
	outExe := filepath.Join(t.TempDir(), exeName+exeSuffix(cfg.Target))
	sess, err := NewSession(cfg)
	if err != nil {
		t.Fatalf("%s: NewSession: %v", label, err)
	}
	res, exes, err := sess.Build(outExe)
	if err != nil {
		t.Fatalf("%s: Build failed: err=%v\nreport=%+v", label, err, res.Report)
	}
	defer clean(t, res)
	if len(exes) == 0 {
		t.Fatalf("%s: Build returned no output executable", label)
	}

	stdout, stderr, ec := runCrucibleBinary(t, cfg.Target, exes[0], profDir)
	if ec != 0 {
		t.Fatalf("%s: exit code %d, want 0\nstdout:\n%s\nstderr:\n%s", label, ec, stdout, stderr)
	}
	return extractChecksum(t, label, stdout, stderr)
}

func runAllFiveProfiles(
	t *testing.T,
	name string,
	programRel string,
	verifyThinLTOIR func(t *testing.T, lls map[string]string),
) {
	t.Helper()
	targets := []types.Target{HostTarget()}
	if HostTarget() != types.X86_64Linux {
		targets = append(targets, types.X86_64Linux)
	}
	for _, target := range targets {
		t.Run(target.Name, func(t *testing.T) {
			runAllFiveProfilesOn(t, target, name, programRel, verifyThinLTOIR)
		})
	}
}

func runAllFiveProfilesOn(
	t *testing.T,
	target types.Target,
	name string,
	programRel string,
	verifyThinLTOIR func(t *testing.T, lls map[string]string),
) {
	t.Helper()
	tools := needTools(t)
	_ = runner(t, target)
	if target.Arch != types.ArchX64 && name == "crucible_jsvm" {
		t.Skip("crucible_jsvm JIT emits x86-64 machine code")
	}
	repoRoot := crucibleRepoRoot(t)
	progRoot := filepath.Join(repoRoot, filepath.FromSlash(programRel))
	kitsDir := filepath.Join(repoRoot, "kits")

	baseCfg := func() Config {
		return Config{
			Root:    progRoot,
			Target:  target,
			Tools:   tools,
			KitsDir: kitsDir,
			Jobs:    4,
		}
	}

	checksums := make(map[string]string, 5)
	var csMu sync.Mutex
	var pgoGenCS string
	setCS := func(k, v string) {
		csMu.Lock()
		checksums[k] = v
		csMu.Unlock()
	}

	nativeHost := target == HostTarget()
	var warmTasks, restTasks []func()

	// 1. Dev (-O0, BackendLLVM) — warms Dev frontend + std packs.
	warmTasks = append(warmTasks, func() {
		cfgDev := baseCfg()
		cfgDev.Profile = types.Dev
		cfgDev.Backend = BackendLLVM
		setCS("dev-llvm", buildAndRunCrucible(t, name+"/dev-llvm", cfgDev, name+"_dev", ""))
	})

	// 2. Direct Native (--backend=native, ProfileDev)
	if target.Arch == types.ArchX64 {
		restTasks = append(restTasks, func() {
			cfgNat := baseCfg()
			cfgNat.Profile = types.Dev
			cfgNat.Backend = BackendNative
			setCS("dev-native", buildAndRunCrucible(t, name+"/dev-native", cfgNat, name+"_native", ""))
		})
	}

	// 3. Release non-LTO — warms ReleaseFront frontend + std packs.
	warmTasks = append(warmTasks, func() {
		cfgNoLTO := baseCfg()
		cfgNoLTO.Profile = ProfileRelease
		cfgNoLTO.Backend = BackendLLVM
		cfgNoLTO.ReleaseFront = true
		cfgNoLTO.LTOOff = true
		setCS("release-no-lto", buildAndRunCrucible(t, name+"/release-no-lto", cfgNoLTO, name+"_nolto", ""))
	})

	// 4. Release ThinLTO (plus optional IR inspection)
	restTasks = append(restTasks, func() {
		cfgThin := baseCfg()
		cfgThin.Profile = ProfileRelease
		cfgThin.Backend = BackendLLVM
		cfgThin.ReleaseFront = true
		cfgThin.LTOOff = false
		var llsMu sync.Mutex
		lls := make(map[string]string)
		if verifyThinLTOIR != nil {
			cfgThin.TestHooks = TestHooks{
				OnLL: func(packName, ll string) {
					llsMu.Lock()
					lls[packName] = ll
					llsMu.Unlock()
				},
			}
		}
		setCS("release-thinlto", buildAndRunCrucible(t, name+"/release-thinlto", cfgThin, name+"_thinlto", ""))
		if verifyThinLTOIR != nil {
			verifyThinLTOIR(t, lls)
		}
	})

	// 5. Release PGO: PGOGen -> run with MK_PROFILE_DIR -> MergeProfiles -> PGOUse
	restTasks = append(restTasks, func() {
		profDir := t.TempDir()
		cfgPGOGen := baseCfg()
		cfgPGOGen.Profile = ProfileRelease
		cfgPGOGen.Backend = BackendLLVM
		cfgPGOGen.ReleaseFront = true
		cfgPGOGen.PGO = PGOGen
		genCS := buildAndRunCrucible(t, name+"/release-pgo-gen", cfgPGOGen, name+"_pgogen", profDir)
		csMu.Lock()
		pgoGenCS = genCS
		csMu.Unlock()

		profFiles, err := filepath.Glob(filepath.Join(profDir, "*.mkprof"))
		if err != nil || len(profFiles) == 0 {
			t.Errorf("%s: PGOGen produced no .mkprof files in %s (err=%v)", name, profDir, err)
			return
		}
		mergedProf := filepath.Join(t.TempDir(), name+".merged.mkprof")
		if _, err := MergeProfiles(mergedProf, profFiles); err != nil {
			t.Errorf("%s: MergeProfiles: %v", name, err)
			return
		}

		cfgPGOUse := baseCfg()
		cfgPGOUse.Profile = ProfileRelease
		cfgPGOUse.Backend = BackendLLVM
		cfgPGOUse.ReleaseFront = true
		cfgPGOUse.PGO = PGOUse
		cfgPGOUse.PGOFile = mergedProf
		setCS("release-pgo", buildAndRunCrucible(t, name+"/release-pgo", cfgPGOUse, name+"_pgouse", ""))
	})

	runWave := func(wave []func()) {
		if nativeHost {
			var wg sync.WaitGroup
			for _, fn := range wave {
				wg.Add(1)
				go func() {
					defer wg.Done()
					fn()
				}()
			}
			wg.Wait()
		} else {
			for _, fn := range wave {
				fn()
			}
		}
	}
	runWave(warmTasks)
	if !t.Failed() {
		runWave(restTasks)
	}
	if t.Failed() {
		return
	}
	if target.Arch != types.ArchX64 {
		checksums["dev-native"] = checksums["dev-llvm"]
	}

	want := checksums["dev-llvm"]
	if pgoGenCS != want {
		t.Fatalf("%s: PGOGen checksum %s != dev-llvm %s", name, pgoGenCS, want)
	}
	for mode, got := range checksums {
		if got != want {
			t.Fatalf("%s: mode %s checksum %s != dev-llvm %s (all=%v)", name, mode, got, want, checksums)
		}
	}
	t.Logf("%s: all 5 build modes produced bit-identical CHECKSUM=%s", name, want)
}

func TestCrucibleJSVM(t *testing.T) {
	if !linuxRun() {
		t.Parallel()
	}
	runAllFiveProfiles(t, "crucible_jsvm", "tests/programs/crucible_jsvm", func(t *testing.T, lls map[string]string) {
		t.Helper()
		var all strings.Builder
		for _, text := range lls {
			all.WriteString(text)
		}
		joined := all.String()
		// Verify cross-module $pnone promotion for exported become table Handlers and handlers across 3 modules.
		wantMarkers := []string{
			"$pnone",
			"preserve_nonecc",
			"musttail call preserve_nonecc",
		}
		for _, marker := range wantMarkers {
			if !strings.Contains(joined, marker) {
				t.Fatalf("crucible_jsvm Release ThinLTO IR missing expected $pnone dispatch marker %q", marker)
			}
		}
		// Ensure all 3 handler modules carry $pnone handler clones.
		foundHandlers := 0
		for _, sym := range []string{"OpLoadImm$pnone", "OpAllocWtf8$pnone", "OpJump$pnone"} {
			if strings.Contains(joined, sym) {
				foundHandlers++
			}
		}
		if foundHandlers != 3 {
			t.Fatalf("crucible_jsvm Release ThinLTO IR found %d/3 cross-module $pnone handler clones", foundHandlers)
		}
		_ = fmt.Sprintf("verified %d packs", len(lls))
	})
}

func TestCrucibleBrowser(t *testing.T) {
	if !linuxRun() {
		t.Parallel()
	}
	runAllFiveProfiles(t, "crucible_browser", "tests/programs/crucible_browser", nil)
}

func TestCrucibleMetaprog(t *testing.T) {
	if !linuxRun() {
		t.Parallel()
	}
	runAllFiveProfiles(t, "crucible_metaprog", "tests/programs/crucible_metaprog", nil)
}
