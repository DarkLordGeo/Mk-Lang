// Why: under MK_CACHE_VERIFY=1 a cached tree that no longer hashes to its
// name is E0202 sum-mismatch wherever the build would read it, the version
// walk's manifest read included.
//
// What: TestManifestRead_VerifiedTreeMismatch: the version walk reads a
// version's pkg.mk from its cached tree, whose bytes were changed; offline,
// and online for a version visited but not chosen.
//
// How: a first build caches toml 1.0.0's tree and records its lines; the
// test removes the cached manifest copy (so the walk reads the tree), makes
// one file of the tree writable and changes it, and checks again with
// CacheVerify.

package driver

import (
	"os"
	"path/filepath"
	"testing"

	"mk/internal/fetch"
)

// tamperCachedTree changes one file of the cached tree pkg.sum records for
// src v1.0.0, and removes the version's cached manifest copy.
func tamperCachedTree(t *testing.T, app, cache, src string) {
	t.Helper()
	sum, err := readPkgSum(app)
	if err != nil {
		t.Fatal(err)
	}
	l, ok := sum.get(src, "1.0.0", false)
	if !ok {
		t.Fatalf("pkg.sum has no tree line for %s v1.0.0", src)
	}
	h, ok := fetch.ParseTreeHash(l.Hash)
	if !ok {
		t.Fatalf("tree line %q", l.Hash)
	}
	f := filepath.Join(pkgTreeDir(cache, h), "src", "toml.mk")
	if err := os.Chmod(f, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, []byte("export V(): int {\n    return 666\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, cid := sourceID(src, semver{Major: 1})
	if err := os.Remove(filepath.Join(cache, "pkg", "manifests", cid+"@v1.0.0.mk")); err != nil {
		t.Fatal(err)
	}
}

func TestManifestRead_VerifiedTreeMismatch(t *testing.T) {
	emptyNetrc(t)
	gs := newGitServer(t)
	gs.tag("someone/toml", "1.0.0", tomlFiles("10"))
	gs.tag("someone/toml", "1.1.0", tomlFiles("11"))
	src := gs.source("someone/toml")
	use := "import toml.src\n\nexport A(): int {\n    return src.V()\n}\n"
	for _, tc := range []struct {
		name    string
		offline bool
		// raise: a path package requires 1.1.0, so 1.0.0 is visited and
		// not chosen.
		raise bool
	}{
		{"offline chosen", true, false},
		{"online visited", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := writeTree(t, map[string]string{
				"app/pkg.mk":  depManifest("app", srcDep("toml", src, "1.0.0")),
				"app/a.mk":    use,
				"util/pkg.mk": depManifest("util", srcDep("t", src, "1.1.0")),
				"util/u.mk":   "import t.src\n\nexport U(): int {\n    return src.V()\n}\n",
			})
			app := filepath.Join(ws, "app")
			cache := t.TempDir()
			clean(t, depCheck(t, app, sourceCfg(gs, cache)))
			tamperCachedTree(t, app, cache, src)
			if tc.raise {
				writeFiles(t, ws, map[string]string{
					"app/pkg.mk": depManifest("app", srcDep("toml", src, "1.0.0"), pathDep("util", "../util")),
				})
			}
			cfg := sourceCfg(gs, cache)
			cfg.CacheVerify, cfg.Offline = true, tc.offline
			e0202(t, depCheck(t, app, cfg), fetch.ReasonSumMismatch, "pkg.mk:")
		})
	}
}
