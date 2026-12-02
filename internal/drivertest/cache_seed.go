// Why: warm/cold tests need fresh package caches with reusable std entries.
// What: StdSeedCheck, StdSeedBuild and SeededCache.
// How: seed by configuration, then hard link or copy the entries into
// each independent cache.

package drivertest

import (
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"mk/internal/driver"
)

var (
	stdSeedMu    sync.Mutex
	stdSeedCache = map[string]string{}
	stdSeedSeq   int
)

func stdSeedKey(kind string, cfgs ...driver.Config) (string, bool) {
	if testSeedRoot == "" {
		return "", false
	}
	var b strings.Builder
	b.WriteString(kind)
	for _, c := range cfgs {
		if c.StdDir != "" || c.ReadFile != nil || len(c.Overlay) > 0 ||
			c.TestHooks.OnStage != nil || c.TestHooks.WrapFS != nil || c.TestHooks.PanicIn != "" ||
			c.TestHooks.UntypeConst != "" || c.TestHooks.MaxFileSize != 0 || c.TestHooks.ICEAt != "" ||
			c.TestHooks.CheckPastNames || c.TestHooks.CImportWhole || c.TestHooks.OnLL != nil ||
			c.TestHooks.OnPack != nil || c.TestHooks.LLDir != "" || c.TestHooks.PlaceObject != nil ||
			c.TestHooks.EmitMissObjects || c.TestHooks.StoreWritesDelay != 0 || c.TestHooks.SlowFunc != 0 ||
			c.TestHooks.CacheNow != nil || c.KitsDir != "" {
			return "", false
		}
		b.WriteByte('|')
		b.WriteString(c.BuildID.String())
		b.WriteByte(',')
		b.WriteString(c.Target.Name)
		b.WriteByte(',')
		b.WriteString(strconv.Itoa(int(c.Profile)))
		b.WriteByte(',')
		b.WriteString(c.CPU)
		b.WriteByte(',')
		b.WriteString(strconv.Itoa(int(c.Backend)))
		b.WriteByte(',')
		b.WriteString(strconv.FormatBool(c.ReleaseFront))
		b.WriteByte(',')
		b.WriteString(strconv.FormatBool(c.GenView))
		b.WriteByte(',')
		b.WriteString(strconv.FormatBool(c.KeepSyntax))
		b.WriteByte(',')
		b.WriteString(strconv.FormatBool(c.BrowseStd))
		b.WriteByte(',')
		b.WriteString(strconv.FormatBool(c.LazyStd))
		b.WriteByte(',')
		b.WriteString(strconv.FormatBool(c.LTOOff))
		b.WriteByte(',')
		b.WriteString(strconv.FormatBool(c.Debug))
		b.WriteByte(',')
		b.WriteString(strconv.FormatBool(c.Size))
		b.WriteByte(',')
		b.WriteString(strconv.FormatBool(c.Symbols))
		b.WriteByte(',')
		b.WriteString(strconv.FormatBool(c.FramePointers))
		b.WriteByte(',')
		b.WriteString(strconv.FormatBool(c.Cover))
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
// std's check results.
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

// SeededCache is a new cache directory holding the entries of seed, hard
// links where the file system allows them, else copies. The store never
// writes an entry in place (a write goes to tmp and is renamed in), and lld
// renames its ThinLTO cache files in too, so the links never carry a write
// back into seed. lld's prune timestamp, which it rewrites in place, is
// copied; seed's tmp directories and GC lock are left out.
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
		if d.Name() != "llvmcache.timestamp" && os.Link(p, to) == nil {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(to, b, 0o644)
	})
	if err != nil {
		t.Fatalf("seeding a cache from %s: %v", seed, err)
	}
	return dst
}
