// Why: upper-package tests need the driver harness to work on its own.
// What: checks for compiler fixtures, host execution, and cache ownership.
// How: small programs and private directories, with child test processes
// for behavior that depends on TestMain or ends a test.

package drivertest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mk/internal/driver"
	"mk/internal/toolchain"
	"mk/internal/types"
)

func TestMain(m *testing.M) {
	os.Exit(RunWithCache(m))
}

func TestCheckText_AcceptAndReject(t *testing.T) {
	for _, tc := range []struct{ name, text, code string }{
		{"accept", "export One(): int {\n    return 1\n}\n", ""},
		{"reject", "Same(x: int) {\n    assert x == x\n}\n", "E1223"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := CheckText(t, tc.text)
			var got []string
			for _, e := range r.Report.Diags {
				got = append(got, e.Diag.Code.String())
			}
			var want []string
			if tc.code != "" {
				want = []string{tc.code}
			}
			if !slices.Equal(got, want) {
				t.Fatalf("diagnostic codes = %v, want %v\n%s", got, want, r.Report.Text(r.Sources))
			}
		})
	}
}

func TestFixtures_ManifestAndPrelude(t *testing.T) {
	fields := driver.ManifestFields()
	wantFields := []string{"name", "bins", "deps", "c_sources", "c_imports", "asm_sources", "targets", "unsafe_modules", "links"}
	if !slices.Equal(fields, wantFields) {
		t.Fatalf("manifest fields = %v, want %v", fields, wantFields)
	}
	names := driver.PreludeNames()
	if len(names) == 0 {
		t.Fatal("no prelude names")
	}
	for _, tc := range []struct {
		name string
		list []string
		get  func() []string
	}{
		{"manifest fields", fields, driver.ManifestFields},
		{"prelude names", names, driver.PreludeNames},
	} {
		first := tc.list[0]
		tc.list[0] = ""
		got := tc.get()[0]
		tc.list[0] = first
		if got != first {
			t.Errorf("%s shares backing storage with callers", tc.name)
		}
	}

	for _, tc := range []struct {
		name string
		over map[string]string
	}{
		{name: "defaults"},
		{"overrides", map[string]string{"name": `"demo"`, "deps": `[pkg.Dep(name: "lib", path: "../lib")]`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines := strings.Split(strings.TrimSuffix(Manifest(tc.over), "\n"), "\n")
			if len(lines) != len(fields)+2 || lines[0] != "const Package = pkg.Package(" || lines[len(lines)-1] != ")" {
				t.Fatalf("unexpected manifest: %q", lines)
			}
			for i, field := range fields {
				val, ok := tc.over[field]
				if !ok {
					val = "[]"
					if field == "name" {
						val = `"p"`
					}
				}
				want := fmt.Sprintf("    %s: %s,", field, val)
				if lines[i+1] != want {
					t.Errorf("manifest line = %q, want %q", lines[i+1], want)
				}
			}
		})
	}

	prelude := FakePreludeText()
	lines := strings.Split(strings.TrimSuffix(prelude, "\n"), "\n")
	if len(lines) != len(names) {
		t.Fatalf("prelude declarations = %d, want %d", len(lines), len(names))
	}
	declTokens := strings.NewReplacer("[", " ", "(", " ")
	for i, name := range names {
		decl := strings.Fields(declTokens.Replace(lines[i]))
		if !strings.HasPrefix(lines[i], "export ") || len(decl) < 2 ||
			(decl[1] != name && (len(decl) < 3 || decl[2] != name)) {
			t.Errorf("prelude declaration for %s = %q", name, lines[i])
		}
	}
	for _, want := range []string{"export struct Path {}", "export struct Map[K, V] {}", "export error OutOfMemory",
		"export interface Eq {}", "export interface Slice[T] {}", "export Print(x: int)", "export enum Arch { A }"} {
		if !slices.Contains(lines, want) {
			t.Errorf("prelude is missing %q", want)
		}
	}
}

func TestExeSuffix_TargetOS(t *testing.T) {
	for _, target := range types.AllTargets() {
		t.Run(target.Name, func(t *testing.T) {
			want := ""
			if target.OS == types.OSWindows {
				want = ".exe"
			}
			if got := driver.ExeSuffix(target); got != want {
				t.Errorf("suffix = %q, want %q", got, want)
			}
		})
	}
}

func TestNativeHelpers_HostBuildAndRun(t *testing.T) {
	t.Setenv("MK_LINUX", "")
	target := driver.HostTarget()
	if prefix, ok := toolchain.Runner(target.LLVMTriple); !ok || len(prefix) != 0 {
		t.Skipf("no native runner for %s", target.Name)
	}
	NeedTools(t)
	src := filepath.Join(writeTree(t, map[string]string{"main.mk": `export Main(sys: &System): ReadError|WriteError!int {
    var buf: [16]u8 = [0; 16]
    var input := sys.Stdin()
    n := try input.ReadAll(mut buf[..])
    try sys.Print("args {n}\n", (n: sys.args.Len()))
    try sys.PrintErr("read {n} bytes\n", (n))
    return 7
}
`}), "main.mk")
	for _, prof := range []types.Profile{types.Dev, types.Release} {
		t.Run(prof.String(), func(t *testing.T) {
			dir := t.TempDir()
			exe := BuildProgram(t, src, target, prof, dir)
			if want := filepath.Join(dir, "main"+driver.ExeSuffix(target)); exe != want {
				t.Fatalf("executable path = %q, want %q", exe, want)
			}
			out, stderr, code := RunExe(t, target, exe, "input", "argument")
			if code != 7 || out != "args 2\n" || stderr != "read 5 bytes\n" {
				t.Errorf("exit = %d, stdout = %q, stderr = %q", code, out, stderr)
			}
		})
	}
}

func TestWSLGuard_OptInRequired(t *testing.T) {
	t.Setenv("MK_LINUX", "")
	// A lock alone must not allow WSL.
	t.Setenv("MK_WSL_LOCKED", "1")
	if LinuxRun() {
		t.Fatal("LinuxRun reports enabled without opt-in")
	}
	defer func() {
		want := "wsl.exe started without MK_LINUX=1; the leaf must skip with " + LinuxOff
		if got := recover(); got != want {
			t.Errorf("guard panic = %v, want %q", got, want)
		}
	}()
	WSLGuard()
}

func TestNotRun_GateEscalation(t *testing.T) {
	const probe = "MK_DRIVERTEST_NOTRUN_PROBE"
	if os.Getenv(probe) == "1" {
		NotRun(t, "missing %s", "tool")
		t.Fatal("NotRun returned")
	}
	for _, tc := range []struct {
		name, gate, message string
		code                int
	}{
		{"ordinary", "", "--- SKIP: TestNotRun_GateEscalation", 0},
		{"gate", "1", "MK_GATE=1, not run: missing tool", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := harnessChild(t, "TestNotRun_GateEscalation", probe+"=1", "MK_GATE="+tc.gate)
			out, err := cmd.CombinedOutput()
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != tc.code || !strings.Contains(string(out), tc.message) {
				t.Fatalf("child: %v\n%s\nwant exit %d and %q", err, out, tc.code, tc.message)
			}
		})
	}
}

func TestStdSeed_ReuseAndIsolation(t *testing.T) {
	t.Run("check", func(t *testing.T) {
		cfg := driver.Config{Target: driver.HostTarget(), LazyStd: true}
		seed := StdSeedCheck(t, cfg)
		if got := StdSeedCheck(t, cfg); got != seed {
			t.Errorf("check seed = %q, want reuse of %q", got, seed)
		}
		cfg.ReadFile = os.ReadFile
		if a, b := StdSeedCheck(t, cfg), StdSeedCheck(t, cfg); a == seed || b == seed || a == b {
			t.Errorf("custom reader reused a seed: %q, %q, base %q", a, b, seed)
		}
		cfg.ReadFile = nil
		cfg.CacheDir = SeededCache(t, seed)
		cfg.Root = filepath.Join(writeTree(t, map[string]string{"probe.mk": "export WithArena(a: &Arena) {\n    _ = a\n}\n"}), "probe.mk")
		s, err := driver.NewSession(cfg)
		if err != nil {
			t.Fatal(err)
		}
		r := s.Check()
		if len(r.Report.Diags) != 0 || !slices.Contains(r.Trace.ModulesFromCache, "std.core") || !slices.Contains(r.Trace.ModulesResolved, "main") {
			t.Fatalf("want a clean check with cached std.core and a fresh main, got cache hits %v, resolved %v\n%s",
				r.Trace.ModulesFromCache, r.Trace.ModulesResolved, r.Report.Text(r.Sources))
		}
	})
	t.Run("build", func(t *testing.T) {
		t.Setenv("MK_STD", "")
		t.Setenv("MK_CACHE_VERIFY", "")
		dev := driver.Config{Target: driver.HostTarget(), Tools: NeedTools(t)}
		release := dev
		release.Profile = types.Release
		seed := StdSeedBuild(t, dev, release)
		if got := StdSeedBuild(t, dev, release); got != seed {
			t.Errorf("build seed = %q, want reuse of %q", got, seed)
		}
		t.Run("reused", func(t *testing.T) {
			assertWarmStdPacks(t, dev, seed)
			assertWarmStdPacks(t, release, seed)
		})
		t.Run("fresh", func(t *testing.T) {
			dev.ReadFile = os.ReadFile
			fresh := StdSeedBuild(t, dev, release)
			if fresh == seed {
				t.Errorf("custom reader reused build seed %q", seed)
			}
			assertWarmStdPacks(t, dev, fresh)
			assertWarmStdPacks(t, release, fresh)
		})
	})
	t.Run("fork", func(t *testing.T) {
		seed := writeTree(t, map[string]string{
			"entries/data": "entry", "tmp/partial": "skip", "gc.lock": "skip", "lto/llvmcache.timestamp": "seed",
		})
		fork := SeededCache(t, seed)
		for _, name := range []string{"entries/data", "lto/llvmcache.timestamp"} {
			want, err := os.ReadFile(filepath.Join(seed, name))
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(fork, name))
			if err != nil || string(got) != string(want) {
				t.Errorf("%s = %q, %v, want %q", name, got, err, want)
			}
		}
		for _, name := range []string{"tmp", "gc.lock"} {
			if _, err := os.Stat(filepath.Join(fork, name)); !os.IsNotExist(err) {
				t.Errorf("%s in fork: stat error = %v, want not exist", name, err)
			}
		}
		if err := os.WriteFile(filepath.Join(fork, "lto", "llvmcache.timestamp"), []byte("fork"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(filepath.Join(seed, "lto", "llvmcache.timestamp")); err != nil || string(got) != "seed" {
			t.Errorf("seed timestamp after fork write = %q, %v", got, err)
		}
	})
}

func TestRunWithCache_OwnedDirectories(t *testing.T) {
	const probe = "MK_DRIVERTEST_CACHE_PROBE"
	if record := os.Getenv(probe); record != "" {
		cache := os.Getenv("MK_CACHE")
		for _, dir := range []string{cache, testSeedRoot} {
			if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
				t.Fatalf("cache or seed directory %q not usable: %v", dir, err)
			}
		}
		if err := os.WriteFile(record, []byte(cache+"\n"+testSeedRoot), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	supplied := writeTree(t, map[string]string{"sentinel": "keep"})
	parentCache := os.Getenv("MK_CACHE")
	for _, tc := range []struct{ name, cache string }{{"supplied", supplied}, {"temporary", ""}} {
		t.Run(tc.name, func(t *testing.T) {
			record := filepath.Join(t.TempDir(), "paths")
			cmd := harnessChild(t, "TestRunWithCache_OwnedDirectories", probe+"="+record, "MK_CACHE="+tc.cache)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("child: %v\n%s", err, out)
			}
			data, err := os.ReadFile(record)
			if err != nil {
				t.Fatal(err)
			}
			cache, seed, ok := strings.Cut(string(data), "\n")
			if !ok || cache == "" || seed == "" || cache == seed {
				t.Fatalf("child reported bad cache and seed paths: %q", data)
			}
			if _, err := os.Stat(seed); !os.IsNotExist(err) {
				t.Errorf("child seed %q was not cleaned up: %v", seed, err)
			}
			if tc.cache == "" {
				if _, err := os.Stat(cache); !os.IsNotExist(err) {
					t.Errorf("child cache %q was not cleaned up: %v", cache, err)
				}
				return
			}
			if cache != supplied {
				t.Errorf("child cache = %q, want supplied path %q", cache, supplied)
			}
			if got, err := os.ReadFile(filepath.Join(supplied, "sentinel")); err != nil || string(got) != "keep" {
				t.Errorf("supplied cache sentinel = %q, %v", got, err)
			}
		})
	}
	if got := os.Getenv("MK_CACHE"); got != parentCache {
		t.Errorf("parent MK_CACHE = %q, want %q", got, parentCache)
	}
}

func harnessChild(t *testing.T, test string, env ...string) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^"+test+"$", "-test.v")
	cmd.Env = append(cmd.Environ(), "MK_LINUX=")
	cmd.Env = append(cmd.Env, env...)
	return cmd
}
