// Why: a url dependency's C tree is unpacked under the store's cdeps Dir,
// once, and nowhere else in the cache directory.
// What: TestCache_CDepsFetchedOnce.
// How: an app over a fetched dependency with a C import is checked twice
// against one cache directory; the store's cdeps Dir then holds one tree
// with the dependency's header, and the cache directory has no cdeps of
// its own.

package driver

import (
	"os"
	"path/filepath"
	"testing"

	"mk/internal/cache"
)

// TestCache_CDepsFetchedOnce: two checks of an app whose url dependency has
// a C import unpack the dependency's tree once, under the store.
func TestCache_CDepsFetchedOnce(t *testing.T) {
	t.Parallel()
	tools := needTools(t)
	arch := tarGzOf(t, "cl-1", cDepFiles())
	srv, _ := archiveServer(t, map[string][]byte{"/cl-1.tar.gz": arch})
	app := writeTree(t, map[string]string{
		"pkg.mk":   grantRoot("app", `"`+srv.URL+"/cl-1.tar.gz"+`"`, urlDep("cl", srv.URL+"/cl-1.tar.gz", sha(arch))),
		"src/a.mk": "import cl.lib\n\nexport A(): i32 {\n    return lib.Add(1, 2)\n}\n",
	})
	cacheDir := t.TempDir()
	for i := 0; i < 2; i++ {
		clean(t, depCheck(t, app, Config{CacheDir: cacheDir, Tools: tools}))
	}
	root := cache.DirPath(cacheDir, cache.CDepsDir)
	ents, err := os.ReadDir(root)
	if err != nil || len(ents) != 1 {
		t.Fatalf("%s: %v, %v; want the archive unpacked once", root, ents, err)
	}
	if _, err := os.Stat(filepath.Join(root, ents[0].Name(), "csrc", "k.h")); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(cacheDir, cache.CDepsDir)); !os.IsNotExist(err) {
		t.Errorf("a cdeps directory outside the store: %v", err)
	}
}
