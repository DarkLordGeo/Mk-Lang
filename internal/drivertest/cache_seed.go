// Why: warm/cold tests need fresh package caches with reusable std entries.
// What: StdSeedCheck, StdSeedBuild and SeededCache.
// How: seed by configuration, then copy the entries and their eviction
// marks into each independent cache.

package drivertest

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"mk/internal/driver"
	"mk/internal/toolchain"
)

var (
	stdSeedMu    sync.Mutex
	stdSeedCache = map[string]string{}
	stdSeedSeq   int
)

func stdSeedKey(kind string, cfgs ...driver.Config) (string, bool) {
	// Directory overrides can change in place. Do not remember a seed for
	// one, even when the directory came from the environment.
	if testSeedRoot == "" || os.Getenv("MK_STD") != "" || os.Getenv("MK_KITS") != "" ||
		os.Getenv("MK_COLLECTIONS") != "" || os.Getenv("MK_CACHE_VERIFY") == "1" {
		return "", false
	}
	var b strings.Builder
	b.WriteString(kind)
	for _, c := range cfgs {
		h := c.TestHooks
		if c.StdDir != "" || c.KitsDir != "" || len(c.Collections) != 0 ||
			c.ReadFile != nil || len(c.Overlay) != 0 || c.KeepSyntaxFor != nil ||
			c.Bin != "" || c.StdTests != "" || c.MaxDiags != 0 || c.Timings != nil ||
			c.CacheVerify || c.CacheBudget != 0 || len(c.ExtraObjects) != 0 ||
			c.PGOFile != "" || (c.PGO != driver.PGODefault && c.PGO != driver.PGOOff) ||
			h.OnStage != nil || h.WrapFS != nil || h.PanicIn != "" || h.UntypeConst != "" ||
			h.MaxFileSize != 0 || h.ICEAt != "" || h.CheckPastNames || h.CImportWhole ||
			h.OnLL != nil || h.OnPack != nil || h.LLDir != "" || h.PlaceObject != nil ||
			h.EmitMissObjects || h.StoreWritesDelay != 0 || h.SlowFunc != 0 || h.CacheNow != nil ||
			h.OnLink != nil || h.NoRunner || h.NoOverflowChecks || h.NoBoundsChecks ||
			h.HTTPClient != nil || h.SysViews != nil || h.SysViewWhole || h.HostSDK != nil ||
			h.OnVersionRun != nil || h.NoTrapForm {
			return "", false
		}
		// A build with unresolved tools depends on discovery and the current
		// files it finds. Reuse only when the caller supplies their identity.
		if c.LLVMDir != "" || (kind == "build" && c.Tools == nil) {
			return "", false
		}
		tools := ""
		if c.Tools != nil {
			tools = c.Tools.Identity().String()
		}
		target := c.Target
		if target.Name == "" {
			target = driver.HostTarget()
		}
		tune := c.Tune
		if tune.IsZero() {
			var err error
			tune, err = toolchain.Baked()
			if err != nil {
				return "", false // the session reports the invalid tuning
			}
		}
		fmt.Fprintf(&b, "\n%q %q %#v %d %q %d %d %#v %v", c.BuildID.String(), tools,
			target, c.Profile, c.CPU, c.Backend, c.PGO, tune, [...]bool{
				c.ReleaseFront, c.GenView, c.KeepSyntax, c.BrowseStd, c.LazyStd, c.AllTargets,
				c.LTOOff, c.Debug, c.Size, c.Symbols, c.FramePointers, c.Cover,
			})
	}
	return b.String(), true
}

// StdSeedCheck checks a one-module package with cfg, its Root and CacheDir
// replaced, into a new cache and returns that cache's directory. The cache
// holds std's check results for cfg's target, std, build ID and front-end
// mode and nothing of the package under test, so a SeededCache copy of it
// gives a test's cold side a warm std while the package itself is checked
// from nothing.
func StdSeedCheck(t *testing.T, cfg driver.Config) string {
	t.Helper()
	if key, ok := stdSeedKey("check", cfg); ok {
		stdSeedMu.Lock()
		if dir, hit := stdSeedCache[key]; hit {
			stdSeedMu.Unlock()
			return dir
		}
		stdSeedSeq++
		dir := filepath.Join(testSeedRoot, "chk-"+strconv.Itoa(stdSeedSeq))
		root := filepath.Join(testSeedRoot, "chk-src-"+strconv.Itoa(stdSeedSeq))
		stdSeedMu.Unlock()
		if err := os.MkdirAll(filepath.Join(root, "seed"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "pkg.mk"), []byte(Manifest(map[string]string{"name": `"seed"`})), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "seed", "seed.mk"), []byte("export SeedOne(): int {\n    return 1\n}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg.Root, cfg.CacheDir, cfg.NoCache = root, dir, false
		s, err := driver.NewSession(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if r := s.Check(); len(r.Report.Diags) > 0 {
			t.Fatalf("std seed check:\n%s", r.Report.Text(r.Sources))
		}
		stdSeedMu.Lock()
		stdSeedCache[key] = dir
		stdSeedMu.Unlock()
		return dir
	}
	cfg.Root = writeTree(t, map[string]string{"pkg.mk": Manifest(map[string]string{"name": `"seed"`}),
		"seed/seed.mk": "export SeedOne(): int {\n    return 1\n}\n"})
	cfg.CacheDir, cfg.NoCache = filepath.Join(t.TempDir(), "seed"), false
	s, err := driver.NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if r := s.Check(); len(r.Report.Diags) > 0 {
		t.Fatalf("std seed check:\n%s", r.Report.Text(r.Sources))
	}
	return cfg.CacheDir
}

// StdSeedBuild builds a program whose Main returns 0 with each of cfgs,
// their Root and CacheDir replaced, into one new cache and returns its
// directory: std's packs for each configuration, as StdSeedCheck holds
// std's check results. Shared build seeds require resolved Config.Tools.
func StdSeedBuild(t *testing.T, cfgs ...driver.Config) string {
	t.Helper()
	if key, ok := stdSeedKey("build", cfgs...); ok {
		stdSeedMu.Lock()
		if dir, hit := stdSeedCache[key]; hit {
			stdSeedMu.Unlock()
			return dir
		}
		stdSeedSeq++
		dir := filepath.Join(testSeedRoot, "bld-"+strconv.Itoa(stdSeedSeq))
		root := filepath.Join(testSeedRoot, "bld-src-"+strconv.Itoa(stdSeedSeq))
		stdSeedMu.Unlock()
		if err := os.MkdirAll(filepath.Join(root, "seed"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "pkg.mk"), []byte(Manifest(map[string]string{"name": `"seed"`, "bins": `[pkg.Bin(name: "seed", root: "seed", link_script: "", cpu: "", subsystem: "console")]`})), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "seed", "seed.mk"), []byte("export Main(sys: &System): int {\n    return 0\n}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		for i, cfg := range cfgs {
			cfg.Root, cfg.CacheDir, cfg.NoCache = root, dir, false
			s, err := driver.NewSession(cfg)
			if err != nil {
				t.Fatal(err)
			}
			r, _, err := s.Build(filepath.Join(t.TempDir(), "seed"+strconv.Itoa(i)+driver.ExeSuffix(cfg.Target)))
			if err != nil || len(r.Report.Diags) > 0 {
				t.Fatalf("std seed build: %v\n%s", err, r.Report.Text(r.Sources))
			}
		}
		stdSeedMu.Lock()
		stdSeedCache[key] = dir
		stdSeedMu.Unlock()
		return dir
	}
	root := writeTree(t, map[string]string{
		"pkg.mk":       Manifest(map[string]string{"name": `"seed"`, "bins": `[pkg.Bin(name: "seed", root: "seed", link_script: "", cpu: "", subsystem: "console")]`}),
		"seed/seed.mk": "export Main(sys: &System): int {\n    return 0\n}\n"})
	dir := filepath.Join(t.TempDir(), "seed")
	for i, cfg := range cfgs {
		cfg.Root, cfg.CacheDir, cfg.NoCache = root, dir, false
		s, err := driver.NewSession(cfg)
		if err != nil {
			t.Fatal(err)
		}
		r, _, err := s.Build(filepath.Join(t.TempDir(), "seed"+strconv.Itoa(i)+driver.ExeSuffix(cfg.Target)))
		if err != nil || len(r.Report.Diags) > 0 {
			t.Fatalf("std seed build: %v\n%s", err, r.Report.Text(r.Sources))
		}
	}
	return dir
}

// SeededCache copies the seed's entries and mtimes into a new cache. Cache
// hits update mtimes, so the copies keep eviction marks independent of the
// seed. Temporary directories and the GC lock are left out.
func SeededCache(t testing.TB, seed string) string {
	t.Helper()
	dst := filepath.Join(t.TempDir(), "cache")
	err := filepath.WalkDir(seed, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(seed, p)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		if d.IsDir() {
			if d.Name() == "tmp" && rel != "." {
				return filepath.SkipDir
			}
			return os.MkdirAll(to, 0o755)
		}
		if d.Name() == "gc.lock" {
			return nil
		}
		return copySeedEntry(p, to)
	})
	if err != nil {
		t.Fatalf("seeding a cache from %s: %v", seed, err)
	}
	return dst
}

func copySeedEntry(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fi.Mode().Perm())
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	closeErr := out.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Chtimes(dst, fi.ModTime(), fi.ModTime())
}
