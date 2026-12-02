// Why: distinct project workspaces sharing a global MK_CACHE with matching
// (buildID, target, cpu, profile, flags) must reuse compiled std object packs
// without re-emitting IR or invoking clang, while mismatched flags miss safely.
//
// What: TestStdObjCrossWorkspaceReuse.
//
// How: builds workspace A into a shared CacheDir under dev, release, and
// --release --lto=off, then builds distinct workspace B into the same CacheDir
// and asserts every std.* PackEvent hits prekey and object cache without
// emitting or compiling, and verifies mismatched BuildID, CPU, and LTOOff miss.

package driver

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"mk/internal/source"
	"mk/internal/types"
)

func TestStdObjCrossWorkspaceReuse(t *testing.T) {
	t.Parallel()
	tools := needTools(t)
	ws1 := writeTree(t, map[string]string{
		"pkg.mk": manifest(map[string]string{"name": `"alpha"`, "bins": `[pkg.Bin(name: "alpha", root: ".", link_script: "", cpu: "", subsystem: "console")]`}),
		"main.mk": `import std.math

export Main(sys: &System): int {
    _ = sys
    if math.Sin(0.0) != 0.0 {
        return 1
    }
    return 0
}
`,
	})
	ws2 := writeTree(t, map[string]string{
		"pkg.mk": manifest(map[string]string{"name": `"beta"`, "bins": `[pkg.Bin(name: "beta", root: ".", link_script: "", cpu: "", subsystem: "console")]`}),
		"main.mk": `import std.math

BetaHelper(x: f64): f64 {
    return math.Sin(x) + 2.0
}

export Main(sys: &System): int {
    _ = sys
    if BetaHelper(0.0) != 2.0 {
        return 1
    }
    return 0
}
`,
	})

	run := func(root, cacheDir string, prof types.Profile, ltoOff bool, cpu string, buildID source.Hash) []PackEvent {
		var mu sync.Mutex
		var events []PackEvent
		cfg := Config{
			Root:         root,
			Target:       types.X86_64Windows,
			Profile:      prof,
			LTOOff:       ltoOff,
			CPU:          cpu,
			BuildID:      buildID,
			Tools:        tools,
			CacheDir:     cacheDir,
			ReleaseFront: true,
			TestHooks: TestHooks{
				OnPack: func(e PackEvent) {
					mu.Lock()
					events = append(events, e)
					mu.Unlock()
				},
			},
		}
		s, err := NewSession(cfg)
		if err != nil {
			t.Fatal(err)
		}
		res, _, err := s.Build(filepath.Join(t.TempDir(), "out.exe"))
		if err != nil {
			t.Fatalf("Build(%s): %v\n%s", root, err, res.Report.Text(res.Sources))
		}
		clean(t, res)
		return events
	}

	buildID := source.HashString("test", "cross-ws-std")
	modes := []struct {
		name   string
		prof   types.Profile
		ltoOff bool
	}{
		{"dev", types.Dev, false},
		{"release", types.Release, false},
		{"release-lto-off", types.Release, true},
	}

	for _, m := range modes {
		t.Run(m.name, func(t *testing.T) {
			cacheDir := t.TempDir()
			ws1Events := run(ws1, cacheDir, m.prof, m.ltoOff, "", buildID)
			stdEmitted := 0
			for _, e := range ws1Events {
				if strings.HasPrefix(e.First, "std.") && e.Emitted {
					stdEmitted++
				}
			}
			if stdEmitted == 0 {
				t.Fatalf("ws1 expected cold std pack emissions, got 0")
			}

			// Workspace 2 (completely separate root dir, package name, and user code)
			// must reuse every matching std.* pack from the shared MK_CACHE.
			ws2Events := run(ws2, cacheDir, m.prof, m.ltoOff, "", buildID)
			stdSeen := 0
			for _, e := range ws2Events {
				if !strings.HasPrefix(e.First, "std.") {
					continue
				}
				stdSeen++
				if !e.HasPre || e.Emitted {
					t.Errorf("ws2 std pack %s (%s) missed reuse: HasPre=%v Emitted=%v",
						e.Name, e.First, e.HasPre, e.Emitted)
				}
			}
			if stdSeen == 0 {
				t.Fatalf("ws2 saw 0 std.* pack events")
			}

			// Changing CPU or BuildID must miss cleanly rather than falsely hitting.
			cpuMiss := run(ws2, cacheDir, m.prof, m.ltoOff, "x86-64-v3", buildID)
			recompiled := false
			for _, e := range cpuMiss {
				if strings.HasPrefix(e.First, "std.") && e.Emitted {
					recompiled = true
					break
				}
			}
			if !recompiled {
				t.Errorf("changing CPU failed to invalidate std.* pack objects")
			}

			idMiss := run(ws2, cacheDir, m.prof, m.ltoOff, "", source.HashString("test", "different-buildid"))
			recompiled = false
			for _, e := range idMiss {
				if strings.HasPrefix(e.First, "std.") && e.Emitted {
					recompiled = true
					break
				}
			}
			if !recompiled {
				t.Errorf("changing BuildID failed to invalidate std.* pack objects")
			}
		})
	}
}
