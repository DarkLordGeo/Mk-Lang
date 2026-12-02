// Why: compiler test seeds must warm the intended cache without sharing eviction state.
// What: release tuning, on-disk std and cache fork tests.
// How: inspect build and check traces and compare eviction with a fixed clock.

package drivertest

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"mk/internal/cache"
	"mk/internal/driver"
	"mk/internal/source"
	"mk/internal/types"
	"mk/std"
)

func TestStdSeedBuild_ReleaseTuning(t *testing.T) {
	t.Setenv("MK_STD", "")
	t.Setenv("MK_CACHE_VERIFY", "")
	cfg := driver.Config{Target: driver.HostTarget(), Profile: types.Release, Tools: NeedTools(t)}
	defaultSeed := StdSeedBuild(t, cfg)
	for _, tc := range []struct {
		name   string
		unroll int
	}{
		{"unroll 299", 299},
		{"LLVM default unroll", -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := cfg
			cfg.Tune.Unroll = tc.unroll
			seed := StdSeedBuild(t, cfg)
			if seed == defaultSeed {
				t.Errorf("tuning %+v reused the default seed", cfg.Tune)
			}
			assertWarmStdPacks(t, cfg, seed)
		})
	}
}

// assertWarmStdPacks builds a different program so a whole-bin hit cannot
// mask the absence of warmed std objects.
func assertWarmStdPacks(t *testing.T, cfg driver.Config, seed string) {
	t.Helper()
	cfg.Root = filepath.Join(writeTree(t, map[string]string{
		"main.mk": "export Main(sys: &System): int {\n    return 7\n}\n",
	}), "main.mk")
	cfg.CacheDir = SeededCache(t, seed)
	var mu sync.Mutex
	packs := map[string]string{}
	cfg.TestHooks.OnPack = func(ev driver.PackEvent) {
		mu.Lock()
		defer mu.Unlock()
		packs[ev.Name] = ev.First
	}
	s, err := driver.NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r, paths, err := s.Build(filepath.Join(t.TempDir(), "main"+driver.ExeSuffix(cfg.Target)))
	if err != nil || len(r.Report.Diags) != 0 || len(paths) != 1 {
		t.Fatalf("build: %v, paths %v\n%s", err, paths, r.Report.Text(r.Sources))
	}
	if !slices.ContainsFunc(r.Trace.PacksFromCache, func(p string) bool { return strings.HasPrefix(packs[p], "std.") }) ||
		!slices.ContainsFunc(r.Trace.PacksCompiled, func(p string) bool { return packs[p] == "main.Main" }) {
		t.Errorf("want cached std packs and a compiled main pack, got hits %v, compiled %v",
			r.Trace.PacksFromCache, r.Trace.PacksCompiled)
	}
}

func TestStdSeedCheck_DiskStdFromEnv(t *testing.T) {
	t.Setenv("MK_STD", "")
	t.Setenv("MK_CACHE_VERIFY", "")
	cfg := driver.Config{Target: driver.HostTarget(), LazyStd: true}
	embedded := StdSeedCheck(t, cfg)
	dir := t.TempDir()
	if err := os.CopyFS(dir, std.FS); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(dir, "core", "seed_fact.mk")
	if err := os.WriteFile(probe, []byte("export SeedFact(): int {\n    return 1\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MK_STD", dir)
	first := StdSeedCheck(t, cfg)
	if first == embedded {
		t.Error("MK_STD reused the embedded std seed")
	}
	assertWarmDiskStd(t, cfg, first)
	if err := os.WriteFile(probe, []byte("export SeedFact(): int {\n    return 2\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	assertWarmDiskStd(t, cfg, StdSeedCheck(t, cfg))
	t.Setenv("MK_STD", "")
	if seed := StdSeedCheck(t, cfg); seed != embedded {
		t.Errorf("unsetting MK_STD returned seed %q, want embedded %q", seed, embedded)
	}
}

func assertWarmDiskStd(t *testing.T, cfg driver.Config, seed string) {
	t.Helper()
	cfg.Root = filepath.Join(writeTree(t, map[string]string{
		"probe.mk": "export WithArena(a: &Arena) {\n    _ = a\n}\n",
	}), "probe.mk")
	cfg.CacheDir = SeededCache(t, seed)
	s, err := driver.NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r := s.Check()
	if len(r.Report.Diags) != 0 || !slices.Contains(r.Trace.ModulesFromCache, "std.core") {
		t.Errorf("want a clean check with cached disk std.core, got hits %v, resolved %v, not stored %v\n%s", r.Trace.ModulesFromCache, r.Trace.ModulesResolved, r.Trace.NotStored, r.Report.Text(r.Sources))
	}
}

func TestSeededCache_EvictionIsolation(t *testing.T) {
	now := time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC)
	old := now.Add(-24 * time.Hour)
	key := source.HashString("test.seed", "entry")
	opts := cache.Options{Now: func() time.Time { return now }}
	for _, tc := range []struct {
		name string
		read bool
	}{
		{"without fork hit", false},
		{"after fork hit", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			seed, err := cache.Open(dir, opts)
			if err != nil {
				t.Fatal(err)
			}
			if err := seed.Put(cache.KindIface, key, []byte("entry")); err != nil {
				t.Fatal(err)
			}
			object := filepath.Join(t.TempDir(), "obj")
			if err := os.WriteFile(object, []byte("object"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := seed.PutFile(cache.KindObj, key, object); err != nil {
				t.Fatal(err)
			}
			name := key.Trunc128().String()
			ifaceEntry := filepath.Join("v1", "iface", name[:2], name)
			objEntry := filepath.Join("v1", "obj", name[:2], name)
			entries := []string{ifaceEntry, objEntry, objEntry + ".sum"}
			for _, rel := range entries {
				if err := os.Chtimes(filepath.Join(dir, rel), old, old); err != nil {
					t.Fatal(err)
				}
			}
			forkDir := SeededCache(t, dir)
			fork, err := cache.Open(forkDir, opts)
			if err != nil {
				t.Fatal(err)
			}
			for _, rel := range entries {
				fi, err := os.Stat(filepath.Join(forkDir, rel))
				if err != nil {
					t.Fatal(err)
				}
				if !fi.ModTime().Equal(old) {
					t.Errorf("fork mtime for %s = %s, want %s", rel, fi.ModTime(), old)
				}
			}
			if tc.read {
				if b, hit, err := fork.Get(cache.KindIface, key); err != nil || !hit || string(b) != "entry" {
					t.Fatalf("fork.Get = %q, %v, %v", b, hit, err)
				}
				if path, hit, err := fork.FilePath(cache.KindObj, key); err != nil || !hit || path != filepath.Join(forkDir, objEntry) {
					t.Fatalf("fork.FilePath = %q, %v, %v", path, hit, err)
				}
			}
			if stats, err := seed.GC(0); err != nil || stats.Removed != 2 {
				t.Errorf("seed GC removed %d entries, err %v, want 2", stats.Removed, err)
			}
			want := int64(2)
			if tc.read {
				want = 0
			}
			if stats, err := fork.GC(0); err != nil || stats.Removed != want {
				t.Errorf("fork GC removed %d entries, err %v, want %d", stats.Removed, err, want)
			}
		})
	}
}
