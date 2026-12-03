// Why: driver tests need seeds that warm the configured compiler cache.
// What: TestStdSeedKey_InputIsolation.
// How: vary one input at a time and check key separation or refusal to reuse.

package driver

import (
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mk/internal/source"
	"mk/internal/toolchain"
	"mk/internal/types"
)

func TestStdSeedKey_InputIsolation(t *testing.T) {
	for _, name := range []string{"MK_STD", "MK_KITS", "MK_COLLECTIONS", "MK_CACHE_VERIFY"} {
		t.Setenv(name, "")
	}
	dir := t.TempDir()
	base := Config{
		Target: HostTarget(),
		Tools:  &toolchain.Tools{Clang: filepath.Join(dir, "clang")},
		Tune:   toolchain.Tuning{Unroll: 299},
	}
	keyFor := func(t *testing.T, kind string, cfgs ...Config) string {
		t.Helper()
		key, ok := stdSeedKey(kind, cfgs...)
		if !ok || key == "" {
			t.Fatalf("%s seed should have a reusable key", kind)
		}
		return key
	}
	wantUnshared := func(t *testing.T, kind string, cfgs ...Config) {
		t.Helper()
		if key, ok := stdSeedKey(kind, cfgs...); ok || key != "" {
			t.Errorf("%s seed was reusable, want an unshared seed", kind)
		}
	}
	checkKey := keyFor(t, "check", base)
	buildKey := keyFor(t, "build", base)

	t.Run("no seed root", func(t *testing.T) {
		root := testSeedRoot
		t.Cleanup(func() { testSeedRoot = root })
		testSeedRoot = ""
		wantUnshared(t, "check", base)
		wantUnshared(t, "build", base)
	})
	for _, tc := range []struct{ name, value string }{
		{"MK_STD", dir},
		{"MK_KITS", dir},
		{"MK_COLLECTIONS", "fixture=" + dir},
		{"MK_CACHE_VERIFY", "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.name, tc.value)
			wantUnshared(t, "check", base)
			wantUnshared(t, "build", base)
		})
	}
	t.Run("verification off", func(t *testing.T) {
		t.Setenv("MK_CACHE_VERIFY", "0")
		if got := keyFor(t, "check", base); got != checkKey {
			t.Error("MK_CACHE_VERIFY=0 changed the seed key")
		}
	})

	for _, tc := range []struct {
		name   string
		change func(*Config)
	}{
		{"StdDir", func(c *Config) { c.StdDir = dir }},
		{"KitsDir", func(c *Config) { c.KitsDir = dir }},
		{"Collections", func(c *Config) { c.Collections = map[string]string{"fixture": dir} }},
		{"ReadFile", func(c *Config) { c.ReadFile = os.ReadFile }},
		{"Overlay", func(c *Config) { c.Overlay = map[string][]byte{"seed.mk": nil} }},
		{"KeepSyntaxFor", func(c *Config) { c.KeepSyntaxFor = func(string) bool { return true } }},
		{"Bin", func(c *Config) { c.Bin = "seed" }},
		{"StdTests", func(c *Config) { c.StdTests = "std.core" }},
		{"MaxDiags", func(c *Config) { c.MaxDiags = 1 }},
		{"Timings", func(c *Config) { c.Timings = io.Discard }},
		{"CacheVerify", func(c *Config) { c.CacheVerify = true }},
		{"CacheBudget", func(c *Config) { c.CacheBudget = 1024 }},
		{"ExtraObjects", func(c *Config) { c.ExtraObjects = []string{filepath.Join(dir, "extra.o")} }},
		{"PGOFile", func(c *Config) { c.PGOFile = filepath.Join(dir, "seed.mkprof") }},
		{"PGOGen", func(c *Config) { c.PGO = PGOGen }},
		{"PGOUse", func(c *Config) { c.PGO = PGOUse }},
		{"LLVMDir", func(c *Config) { c.LLVMDir = dir }},
		{"OnStage", func(c *Config) { c.TestHooks.OnStage = func(string, Stage, bool) {} }},
		{"WrapFS", func(c *Config) { c.TestHooks.WrapFS = func(f fs.FS) fs.FS { return f } }},
		{"PanicIn", func(c *Config) { c.TestHooks.PanicIn = "seed" }},
		{"UntypeConst", func(c *Config) { c.TestHooks.UntypeConst = "seed.Value" }},
		{"MaxFileSize", func(c *Config) { c.TestHooks.MaxFileSize = 1 }},
		{"ICEAt", func(c *Config) { c.TestHooks.ICEAt = "read" }},
		{"CheckPastNames", func(c *Config) { c.TestHooks.CheckPastNames = true }},
		{"CImportWhole", func(c *Config) { c.TestHooks.CImportWhole = true }},
		{"OnLL", func(c *Config) { c.TestHooks.OnLL = func(string, string) {} }},
		{"OnPack", func(c *Config) { c.TestHooks.OnPack = func(PackEvent) {} }},
		{"LLDir", func(c *Config) { c.TestHooks.LLDir = dir }},
		{"PlaceObject", func(c *Config) { c.TestHooks.PlaceObject = func(string, string) error { return nil } }},
		{"EmitMissObjects", func(c *Config) { c.TestHooks.EmitMissObjects = true }},
		{"StoreWritesDelay", func(c *Config) { c.TestHooks.StoreWritesDelay = time.Nanosecond }},
		{"SlowFunc", func(c *Config) { c.TestHooks.SlowFunc = time.Nanosecond }},
		{"CacheNow", func(c *Config) { c.TestHooks.CacheNow = func() time.Time { return time.Time{} } }},
		{"OnLink", func(c *Config) { c.TestHooks.OnLink = func(toolchain.LinkJob) {} }},
		{"NoRunner", func(c *Config) { c.TestHooks.NoRunner = true }},
		{"NoOverflowChecks", func(c *Config) { c.TestHooks.NoOverflowChecks = true }},
		{"NoBoundsChecks", func(c *Config) { c.TestHooks.NoBoundsChecks = true }},
		{"HTTPClient", func(c *Config) { c.TestHooks.HTTPClient = &http.Client{} }},
		{"SysViews", func(c *Config) { c.TestHooks.SysViews = func(string, string) ([]byte, bool) { return nil, false } }},
		{"SysViewWhole", func(c *Config) { c.TestHooks.SysViewWhole = true }},
		{"HostSDK", func(c *Config) { c.TestHooks.HostSDK = func(string) ([]string, string) { return nil, "" } }},
		{"OnVersionRun", func(c *Config) { c.TestHooks.OnVersionRun = func(string) {} }},
		{"NoTrapForm", func(c *Config) { c.TestHooks.NoTrapForm = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.change(&cfg)
			wantUnshared(t, "check", cfg)
			wantUnshared(t, "build", cfg)
		})
	}

	for _, tc := range []struct {
		name   string
		change func(*Config)
	}{
		{"BuildID", func(c *Config) { c.BuildID = source.HashString("test", "seed") }},
		{"tool identity", func(c *Config) { c.Tools = &toolchain.Tools{Clang: filepath.Join(dir, "other-clang")} }},
		{"Target.Name", func(c *Config) { c.Target.Name += "-other" }},
		{"Target.Arch", func(c *Config) { c.Target.Arch++ }},
		{"Target.OS", func(c *Config) { c.Target.OS++ }},
		{"Target.PointerBytes", func(c *Config) { c.Target.PointerBytes++ }},
		{"Target.LLVMTriple", func(c *Config) { c.Target.LLVMTriple += "-other" }},
		{"Target.Built", func(c *Config) { c.Target.Built = !c.Target.Built }},
		{"Target.VectorBits", func(c *Config) { c.Target.VectorBits *= 2 }},
		{"Profile", func(c *Config) { c.Profile = types.Release }},
		{"CPU", func(c *Config) { c.CPU = "general-regs-only" }},
		{"Backend", func(c *Config) { c.Backend = BackendNative }},
		{"PGOOff", func(c *Config) { c.PGO = PGOOff }},
		{"ReleaseFront", func(c *Config) { c.ReleaseFront = true }},
		{"GenView", func(c *Config) { c.GenView = true }},
		{"KeepSyntax", func(c *Config) { c.KeepSyntax = true }},
		{"BrowseStd", func(c *Config) { c.BrowseStd = true }},
		{"LazyStd", func(c *Config) { c.LazyStd = true }},
		{"AllTargets", func(c *Config) { c.AllTargets = true }},
		{"LTOOff", func(c *Config) { c.LTOOff = true }},
		{"Debug", func(c *Config) { c.Debug = true }},
		{"Size", func(c *Config) { c.Size = true }},
		{"Symbols", func(c *Config) { c.Symbols = true }},
		{"FramePointers", func(c *Config) { c.FramePointers = true }},
		{"Cover", func(c *Config) { c.Cover = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.change(&cfg)
			if keyFor(t, "check", cfg) == checkKey {
				t.Error("check seed key did not change")
			}
			if keyFor(t, "build", cfg) == buildKey {
				t.Error("build seed key did not change")
			}
		})
	}

	t.Run("targets", func(t *testing.T) {
		seen := map[string]string{}
		for _, target := range types.AllTargets() {
			cfg := base
			cfg.Target = target
			key := keyFor(t, "check", cfg)
			if prev, ok := seen[key]; ok {
				t.Errorf("%s and %s share a seed key", target.Name, prev)
			}
			seen[key] = target.Name
		}
	})
	t.Run("release tuning", func(t *testing.T) {
		release := base
		release.Profile = types.Release
		key := keyFor(t, "build", release)
		for _, tc := range []struct {
			name   string
			change func(*toolchain.Tuning)
		}{
			{"Unroll", func(t *toolchain.Tuning) { t.Unroll = toolchain.UnrollLLVM }},
			{"NoLoopVec", func(t *toolchain.Tuning) { t.NoLoopVec = true }},
			{"NoSLP", func(t *toolchain.Tuning) { t.NoSLP = true }},
			{"ExtraVec", func(t *toolchain.Tuning) { t.ExtraVec = true }},
			{"Interleave", func(t *toolchain.Tuning) { t.Interleave = 2 }},
			{"FatLTO", func(t *toolchain.Tuning) { t.FatLTO = true }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				cfg := release
				tc.change(&cfg.Tune)
				if keyFor(t, "build", cfg) == key {
					t.Error("release seed key did not change")
				}
			})
		}
	})
	t.Run("default tuning", func(t *testing.T) {
		cfg := base
		cfg.Tune = toolchain.Tuning{}
		tune, err := toolchain.Baked()
		if err != nil {
			wantUnshared(t, "check", cfg)
			wantUnshared(t, "build", cfg)
			return
		}
		explicit := cfg
		explicit.Tune = tune
		for _, kind := range []string{"check", "build"} {
			if keyFor(t, kind, cfg) != keyFor(t, kind, explicit) {
				t.Errorf("%s default and baked tuning have different keys", kind)
			}
		}
	})
	t.Run("default target", func(t *testing.T) {
		cfg := base
		cfg.Target = types.Target{}
		if keyFor(t, "check", cfg) != checkKey {
			t.Error("default and host targets have different keys")
		}
	})
	t.Run("equivalent tools", func(t *testing.T) {
		cfg := base
		tools := *base.Tools
		cfg.Tools = &tools
		if keyFor(t, "build", cfg) != buildKey {
			t.Error("equivalent toolchains have different keys")
		}
	})
	t.Run("unresolved tools", func(t *testing.T) {
		cfg := base
		cfg.Tools = nil
		if keyFor(t, "check", cfg) == checkKey {
			t.Error("tool discovery and resolved tools share a check seed key")
		}
		wantUnshared(t, "build", cfg)
	})
	t.Run("seed kind", func(t *testing.T) {
		if checkKey == buildKey {
			t.Error("check and build share a key")
		}
	})
	t.Run("multiple configs", func(t *testing.T) {
		second := base
		second.Profile = types.Release
		key := keyFor(t, "build", base, second)
		if key == buildKey {
			t.Error("adding a second configuration did not change the build seed key")
		}
		if keyFor(t, "build", second, base) == key {
			t.Error("reordering configurations did not change the build seed key")
		}
		second.Tune.NoSLP = true
		if keyFor(t, "build", base, second) == key {
			t.Error("changing the second configuration did not change the build seed key")
		}
		second.Tools = nil
		wantUnshared(t, "build", base, second)
	})
}
