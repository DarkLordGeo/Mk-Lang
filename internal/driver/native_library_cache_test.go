// Why: native and LLVM objects for the same MIR must not share a cache key.
// What: native library cache regressions for eligibility, selection and fallback.
// How: reuse an unchanged leaf across executable, hosted DLL and runtime-free
// DLL builds, then compare output bytes, pack keys and cache verification.

package driver

import (
	"bytes"
	"path/filepath"
	"testing"

	"mk/internal/codegen"
	"mk/internal/pgo"
	"mk/internal/toolchain"
	"mk/internal/types"
)

func nativeLibraryCachePkg(t *testing.T, kind string) string {
	t.Helper()
	const exe = `import leaf

export Main(sys: &System): int {
    return int(leaf.Value(0))
}
`
	const lib = `import leaf

export extern CacheLibraryAPI(x: i32): i32 {
    return leaf.Value(x)
}
`
	bin, main := `pkg.Bin(name: "cachemode", root: "app"`, exe
	switch kind {
	case "dll":
		bin, main = bin+`, kind: "dynamic"`, lib
	case "runtime-free-dll":
		bin, main = bin+`, kind: "dynamic", runtime: "none"`, lib
	}
	return writeTree(t, map[string]string{
		"pkg.mk": manifest(map[string]string{
			"name": `"cachemode"`,
			"bins": `[` + bin + `)]`,
		}),
		"app/main.mk": main,
		"leaf/value.mk": `export Value(x: i32): i32 {
    return x ^ 22
}
`,
	})
}

func nativeLibraryCacheLeaf(t *testing.T, r pkRun) PackEvent {
	t.Helper()
	for _, e := range r.events {
		if e.First == "leaf.Value" && e.HasPre {
			return e
		}
	}
	t.Fatal("build has no keyed leaf.Value pack")
	return PackEvent{}
}

func TestNativeLibraryCache_ExeToDLL(t *testing.T) {
	base := Config{Target: types.X86_64Windows, Tools: needTools(t), Backend: BackendNative, Jobs: 2}
	for _, row := range []struct {
		name, seedKind, seedOutput, warmKind, warmOutput string
		seedNative                                       bool
	}{
		{"exe-to-dll", "exe", "cachemode.exe", "runtime-free-dll", "cachemode.dll", true},
		{"dll-to-exe", "runtime-free-dll", "cachemode.dll", "exe", "cachemode.exe", false},
	} {
		t.Run(row.name, func(t *testing.T) {
			cfg := base
			cfg.CacheDir = t.TempDir()
			cfg.Root = nativeLibraryCachePkg(t, row.seedKind)
			seed := pkBuild(t, cfg, filepath.Join(t.TempDir(), row.seedOutput))
			if leaf := nativeLibraryCacheLeaf(t, seed); !leaf.Emitted || leaf.Native != row.seedNative {
				t.Fatalf("seed did not emit the leaf with the expected backend: %+v", leaf)
			}
			cfg.Root = nativeLibraryCachePkg(t, row.warmKind)
			warm := pkBuild(t, cfg, filepath.Join(t.TempDir(), row.warmOutput))
			uncached := cfg
			uncached.NoCache = true
			fresh := pkBuild(t, uncached, filepath.Join(t.TempDir(), row.warmOutput))
			if !bytes.Equal(warm.exe, fresh.exe) {
				t.Errorf("warm %s bytes differ from uncached output", row.warmOutput)
			}
			pkVerify(t, cfg, filepath.Join(t.TempDir(), row.warmOutput), fresh.exe)
		})
	}
}

func TestNativeLibraryCache_BackendSweep(t *testing.T) {
	base := Config{Target: types.X86_64Windows, Tools: needTools(t), CacheDir: t.TempDir(), Jobs: 2, ReleaseFront: true}
	for _, mode := range []struct {
		name, output string
	}{
		{"exe", "cachemode.exe"},
		{"dll", "cachemode.dll"},
		{"runtime-free-dll", "cachemode.dll"},
	} {
		root := nativeLibraryCachePkg(t, mode.name)
		for _, profile := range []types.Profile{types.Dev, types.Release} {
			t.Run(mode.name+"/"+profile.String(), func(t *testing.T) {
				cfg := base
				cfg.Root, cfg.Profile = root, profile
				build := func(cfg Config) pkRun {
					t.Helper()
					return pkBuild(t, cfg, filepath.Join(t.TempDir(), mode.output))
				}
				llvm := build(cfg)
				pkVerify(t, cfg, filepath.Join(t.TempDir(), mode.output), llvm.exe)
				cfg.Backend = BackendNative
				cold := build(cfg)
				warm := build(cfg)
				cfg.CacheVerify = true
				verify := build(cfg)
				if !bytes.Equal(warm.exe, cold.exe) || !bytes.Equal(warm.exe, verify.exe) {
					t.Error("warm result differs from the first or cache-verified build")
				}
				wantNative := mode.name == "exe" && profile == types.Dev
				if got := nativeLibraryCacheLeaf(t, verify); got.Native != wantNative {
					t.Fatalf("leaf was native = %v, want %v: %+v", got.Native, wantNative, got)
				}
				llvmPacks, warmPacks := map[string]PackEvent{}, map[string]PackEvent{}
				for _, e := range llvm.events {
					llvmPacks[e.Name] = e
				}
				for _, e := range warm.events {
					warmPacks[e.Name] = e
				}
				for _, e := range verify.events {
					if !e.HasPre {
						continue
					}
					prev, cached := llvmPacks[e.Name], warmPacks[e.Name]
					if !cached.HasPre || cached.Pre != e.Pre || cached.Obj != e.Obj || cached.Emitted {
						t.Errorf("unchanged pack %q missed: warm %+v, verify %+v", e.First, cached, e)
					}
					if !prev.HasPre || prev.Pre == e.Pre {
						t.Errorf("pack %q did not have separate backend prekeys: LLVM %+v, native mode %+v", e.First, prev, e)
					}
					if !e.Native && prev.Obj != e.Obj {
						t.Errorf("fallback pack %q has a different object key: LLVM %+v, fallback %+v", e.First, prev, e)
					}
				}
				if !wantNative && !bytes.Equal(llvm.exe, warm.exe) {
					t.Error("fallback output differs from explicit LLVM output")
				}
			})
		}
	}
}

func TestNativeLibraryCache_EligibilityKeys(t *testing.T) {
	w := newWorld(Config{Backend: BackendNative})
	w.front = &frontCache{}
	pk := preKeys{w: w, tools: &toolchain.Tools{}, world: newPackWorld(w)}
	// No members or imports can change the key along with the setting.
	unit := &codegen.Unit{Packs: [][]int{{}}}
	base := codegen.Config{Target: types.X86_64Linux, Profile: types.Dev, CPU: "x86-64-v2"}
	job := toolchain.CompileJob{Triple: base.Target.LLVMTriple, CPU: base.CPU}
	original, ok := pk.key(unit, 0, base, job)
	if !ok {
		t.Fatal("native dev pack has no prekey")
	}
	for _, row := range []struct {
		name   string
		edit   func(*codegen.Config)
		refuse bool
		same   bool
	}{
		{name: "arch", edit: func(c *codegen.Config) { c.Target = types.Aarch64Linux }},
		{name: "os", edit: func(c *codegen.Config) { c.Target = types.X86_64Macos }},
		{name: "profile", edit: func(c *codegen.Config) { c.Profile = types.Release }},
		{name: "debug", edit: func(c *codegen.Config) { c.Debug = true }, refuse: true},
		{name: "coverage", edit: func(c *codegen.Config) { c.Cover = true }},
		{name: "pgo-gen", edit: func(c *codegen.Config) { c.PGOGen = true }, refuse: true},
		{name: "pgo-use", edit: func(c *codegen.Config) { c.PGO = &pgo.Profile{} }, refuse: true},
		{name: "general-regs-only", edit: func(c *codegen.Config) { c.GeneralRegsOnly = true }},
		{name: "library", edit: func(c *codegen.Config) { c.Library = true }},
		{name: "trap-form", edit: func(c *codegen.Config) { c.TrapForm = true }},
		{name: "cpu", edit: func(c *codegen.Config) { c.CPU = "x86-64-v3" }},
		{name: "library-name", edit: func(c *codegen.Config) { c.LibName = "renamed" }, same: true},
	} {
		t.Run(row.name, func(t *testing.T) {
			cfg := base
			row.edit(&cfg)
			got, ok := pk.key(unit, 0, cfg, job)
			if row.refuse {
				if ok {
					t.Error("mode must bypass the pre-emission cache")
				}
				return
			}
			if !ok || (got == original) != row.same {
				t.Errorf("formed prekey %v, equals baseline %v, want a prekey with equality %v", ok, got == original, row.same)
			}
		})
	}
}
