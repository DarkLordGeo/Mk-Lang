// Why: the same extern caller can switch stacks in a lazy build and call
// directly in a task-free dynamic build.
// What: workspace and pack-key regressions for sharing a cache across them.
// How: build identical callers with independent DLL inputs, compare fresh
// and cached outputs, and inspect the callers' pre-emission keys.

package driver

import (
	"bytes"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mk/internal/types"
)

func lazyStackWorkspace(t *testing.T, cfg Config, withLeaf bool) []string {
	t.Helper()
	files := map[string]string{
		"pkg.mk": "const Package = pkg.Package(\n    name: \"stackcache\",\n    members: [\"lazy\", \"dynamic\"],\n)\n",
	}
	main := `extern CacheStackAPI(): i32

export Main(sys: &System): int {
    unsafe "CacheStackAPI takes no arguments" {
        return int(CacheStackAPI())
    }
}
`
	if withLeaf {
		main = "import leaf\n\n" + strings.Replace(main, "int(CacheStackAPI())", "int(CacheStackAPI()) + leaf.Offset()", 1)
	}
	for _, kind := range []string{"lazy", "dynamic"} {
		dll := kind + "stack.dll"
		files[kind+"/pkg.mk"] = strings.Replace(lazyManifest(linkLit(dll, kind, "ffi/"+dll, cfg.Target.Name)),
			`name: "ffi"`, `name: "`+kind+`"`, 1)
		files[kind+"/app/main.mk"] = main
		if withLeaf {
			files[kind+"/leaf/offset.mk"] = "export Offset(): int {\n    return 0\n}\n"
		}
	}
	cfg.Root = writeTree(t, files)
	for _, kind := range []string{"lazy", "dynamic"} {
		cDLL(t, cfg.Tools, filepath.Join(cfg.Root, kind, "ffi"), kind+"stack.dll",
			"__declspec(dllexport) int CacheStackAPI(void) { return 22; }")
	}
	members, err := WorkspaceMembers(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(members) != 2 || filepath.Base(members[0]) != "lazy" || filepath.Base(members[1]) != "dynamic" {
		t.Fatalf("workspace members %v, want lazy then dynamic", members)
	}
	return members
}

func TestLazyStackCache_WorkspaceWarm(t *testing.T) {
	needWindows(t)
	cfg := Config{Target: types.X86_64Windows, Tools: needTools(t)}
	members := lazyStackWorkspace(t, cfg, false)
	for _, variant := range []struct {
		name    string
		profile types.Profile
		backend BackendMode
	}{
		{"dev", types.Dev, BackendLLVM},
		{"release", types.Release, BackendLLVM},
		{"native", types.Dev, BackendNative},
	} {
		t.Run(variant.name, func(t *testing.T) {
			cfg := cfg
			cfg.CacheDir, cfg.Profile, cfg.Backend = t.TempDir(), variant.profile, variant.backend
			build := func(label string, jobs int, noCache bool) []byte {
				t.Helper()
				bin := t.TempDir()
				var consumer []byte
				for _, member := range members {
					cfg.Root, cfg.Jobs, cfg.NoCache = member, jobs, noCache
					exe := filepath.Join(bin, filepath.Base(member)+".exe")
					_, consumer, _ = incBuild(t, cfg, exe)
					if filepath.Base(member) == "dynamic" {
						out, errOut, code := runExe(t, cfg.Target, exe, "")
						if code != 22 {
							t.Fatalf("%s: consumer exit %d, want 22, stdout %q, stderr %q", label, code, out, errOut)
						}
					}
				}
				return consumer
			}
			fresh := build("no-cache", 1, true)
			for _, row := range []struct {
				label string
				jobs  int
			}{{"cold", 1}, {"warm serial", 1}, {"warm parallel", 8}} {
				if got := build(row.label, row.jobs, false); !bytes.Equal(got, fresh) {
					t.Errorf("%s: cached consumer differs from the uncached build", row.label)
				}
			}
		})
	}
}

func TestLazyStackCache_PackKeys(t *testing.T) {
	cfg := Config{Target: types.X86_64Windows, Tools: needTools(t), Jobs: 2, CacheDir: t.TempDir()}
	members := lazyStackWorkspace(t, cfg, true)
	pack := func(r pkRun, prefix string) PackEvent {
		t.Helper()
		for _, e := range r.events {
			if strings.HasPrefix(e.First, prefix) && e.HasPre {
				return e
			}
		}
		t.Fatalf("no keyed pack starting with %q: %v", prefix, r.events)
		return PackEvent{}
	}
	build := func(options Config, member int, label string) pkRun {
		t.Helper()
		options.Root = members[member]
		return pkBuild(t, options, filepath.Join(t.TempDir(), label+".exe"))
	}
	lazy := build(cfg, 0, "lazy")
	// Emit both flavors so a stale memo cannot hide the actual object key.
	force := cfg
	force.CacheDir = t.TempDir()
	force.TestHooks.EmitMissObjects = true
	dynamic := build(force, 1, "dynamic-fresh")
	l, d := pack(lazy, "app.Main"), pack(dynamic, "app.Main")
	if l.Obj == d.Obj || l.Pre == d.Pre {
		t.Fatalf("lazy and dynamic callers: same object key %v, same prekey %v, want both different", l.Obj == d.Obj, l.Pre == d.Pre)
	}
	warm := build(cfg, 1, "dynamic")
	before := pack(lazy, "leaf.Offset")
	after := pack(warm, "leaf.Offset")
	if before.Pre != after.Pre || before.Obj != after.Obj || after.Emitted {
		t.Errorf("unaffected leaf did not hit across link modes: lazy %+v, dynamic %+v", before, after)
	}
	if got := pack(warm, "app.Main"); got.Pre != d.Pre || got.Obj != d.Obj {
		t.Errorf("dynamic caller did not use its own keys: got %+v, want %+v", got, d)
	}
	pkWrite(t, members[1], map[string]string{"leaf/offset.mk": "export Offset(): int {\n    return 1\n}\n"})
	edit := build(cfg, 1, "edited")
	if got := pack(edit, "app.Main"); got.Pre != d.Pre || got.Obj != d.Obj || got.Emitted {
		t.Errorf("unrelated leaf edit missed the caller: got %+v, want keys %+v", got, d)
	}
	if leaf := pack(edit, "leaf.Offset"); !leaf.Emitted || !slices.Contains(edit.r.Trace.PacksCompiled, leaf.Name) {
		t.Errorf("edited leaf did not compile: %+v", leaf)
	}
	cfg.Root = members[1]
	pkVerify(t, cfg, filepath.Join(t.TempDir(), "verified.exe"), edit.exe)
}
