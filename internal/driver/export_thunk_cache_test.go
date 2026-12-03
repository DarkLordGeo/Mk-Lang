// Why: a hosted library's export may need a C-entry thunk even when the
// identical export in a runtime-free library does not.
// What: TestExportThunkCache_RuntimeMode.
// How: build runtime-free, then verify a hosted build on the same cache.

package driver

import (
	"path/filepath"
	"testing"

	"mk/internal/types"
)

func TestExportThunkCache_RuntimeMode(t *testing.T) {
	const src = "export extern CacheExportAPI(): i32 {\n    return 22\n}\n"
	cache := t.TempDir()
	build := func(runtime string, verify bool) PackEvent {
		t.Helper()
		root := sansLibPkg(t, "api", "dynamic", runtime, src)
		r, paths, events := buildWithOpts(t, root, types.X86_64Windows, types.Dev, false, cache,
			t.TempDir()+string(filepath.Separator), verify)
		if len(r.Report.Diags) > 0 || len(paths) != 1 {
			t.Fatalf("runtime %q: build returned %v\n%s", runtime, paths, r.Report.Text(r.Sources))
		}
		for _, e := range events {
			if e.First == "main.CacheExportAPI" && e.HasPre {
				return e
			}
		}
		t.Fatalf("runtime %q: no keyed export pack in %v", runtime, events)
		return PackEvent{}
	}
	bare := build("none", false)
	hosted := build("", true)
	if bare.Pre == hosted.Pre || bare.Obj == hosted.Obj {
		t.Errorf("runtime-free and hosted export: same prekey %v, same object key %v, want both different",
			bare.Pre == hosted.Pre, bare.Obj == hosted.Obj)
	}
}
