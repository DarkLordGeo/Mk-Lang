// Why: a dependency's C sources are unpacked into the cache directory, so
// they must be collected and cleaned with the rest of the cache, and a tree
// that lost or changed a file there must never be read as the dependency.
// What: TestCache_CDepsInStore and TestCache_CDepsRepaired.
// How: a fetched dependency checked under --no-cache, whose unpacked
// directory (depCDir) is looked for under the store, cleaned with
// Store.Clean, and damaged (a file changed, removed or added) before the
// next depCDir.

package driver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mk/internal/cache"
)

// cdepsSession is a checked --no-cache session of an app that uses the
// fetched dependency someone/toml 1.0.0 (its V returns 10), against cache.
func cdepsSession(t *testing.T, cacheDir string) *Session {
	t.Helper()
	emptyNetrc(t)
	gs := newGitServer(t)
	gs.tag("someone/toml", "1.0.0", tomlFiles("10"))
	ws := writeTree(t, map[string]string{
		"app/a.mk":   "import toml.src\n\nexport A(): int {\n    return src.V()\n}\n",
		"app/pkg.mk": depManifest("app", srcDep("toml", gs.source("someone/toml"), "1.0.0")),
	})
	cfg := sourceCfg(gs, cacheDir)
	cfg.Root, cfg.StdDir, cfg.NoCache = filepath.Join(ws, "app"), fakeStd(t), true
	s, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	clean(t, s.Check())
	if len(s.deps) != 1 || s.deps[0].osDir != "" {
		t.Fatalf("deps %+v; want one in memory", s.deps)
	}
	return s
}

// TestCache_CDepsInStore: the unpacked tree is under the store's root, so
// mk cache clean (Store.Clean) removes it with every entry, and the next
// use unpacks it again.
func TestCache_CDepsInStore(t *testing.T) {
	cacheDir := t.TempDir()
	s := cdepsSession(t, cacheDir)
	dir, d := s.depCDir(s.deps[0])
	if d != nil {
		t.Fatal(d.Message)
	}
	if root := cache.DirPath(cacheDir, "cdeps") + string(filepath.Separator); !strings.HasPrefix(dir, root) {
		t.Errorf("unpacked at %s, outside the store's %s", dir, root)
	}
	st, err := cache.Open(cacheDir, cache.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Clean(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "src", "toml.mk")); err == nil {
		t.Errorf("mk cache clean left %s", dir)
	}
	again, d := s.depCDir(s.deps[0])
	if d != nil {
		t.Fatal(d.Message)
	}
	if b, err := os.ReadFile(filepath.Join(again, "src", "toml.mk")); err != nil || string(b) != tomlFiles("10")["src/toml.mk"] {
		t.Errorf("after the clean %s holds %q, %v", again, b, err)
	}
}

// TestCache_CDepsRepaired: a tree a collection or an edit changed (a file
// changed, a file removed, the manifest removed, a file added) is unpacked
// again from the dependency's archive on its next use, never read as it
// is.
func TestCache_CDepsRepaired(t *testing.T) {
	want := tomlFiles("10")
	for _, tc := range []struct {
		name   string
		damage func(t *testing.T, dir string)
	}{
		{"file changed", func(t *testing.T, dir string) {
			writeFileAt(t, dir, "src/toml.mk", "export V(): int {\n    return 99\n}\n")
		}},
		{"file removed", func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, "src", "toml.mk")); err != nil {
				t.Fatal(err)
			}
		}},
		{"manifest removed", func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, "pkg.mk")); err != nil {
				t.Fatal(err)
			}
		}},
		{"file added", func(t *testing.T, dir string) {
			writeFileAt(t, dir, "src/extra.h", "#define SHADOW 1\n")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := cdepsSession(t, t.TempDir())
			dir, d := s.depCDir(s.deps[0])
			if d != nil {
				t.Fatal(d.Message)
			}
			tc.damage(t, dir)
			again, d := s.depCDir(s.deps[0])
			if d != nil {
				t.Fatalf("after the damage: %s", d.Message)
			}
			for rel, text := range want {
				if b, err := os.ReadFile(filepath.Join(again, filepath.FromSlash(rel))); err != nil || string(b) != text {
					t.Errorf("%s holds %q, %v; want %q", rel, b, err, text)
				}
			}
			if _, err := os.Stat(filepath.Join(again, "src", "extra.h")); err == nil {
				t.Error("a file the archive does not hold is in the tree")
			}
		})
	}
}
