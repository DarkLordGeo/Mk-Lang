// Why: ordering dependent builds must leave independent builds runnable.
// What: TestWorkspaceMemberJobs_BuildInputOrder exercises build scheduling.
// How: hold a producer while an independent member reaches placement, and
// check that only a consumer of the producer's output waits to start.

package driver

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"

	"mk/internal/source"
	"mk/internal/types"
)

func TestWorkspaceMemberJobs_BuildInputOrder(t *testing.T) {
	for _, tc := range []struct {
		name string
		jobs int
		want [3]bool
	}{
		{"independent", 4, [3]bool{true, true, false}},
		{"possible embedded input", 6, [3]bool{true, false, true}},
		{"reserve last worker", 4, [3]bool{true, false, false}},
		{"library search directory", 4, [3]bool{true, false, false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{
				"pkg.mk": "const Package = pkg.Package(\n    name: \"workspace\",\n    members: [\"producer\", \"next\", \"last\"],\n)\n",
			}
			members := []string{"producer", "next", "last"}
			for _, name := range members {
				files[name+"/pkg.mk"] = fmt.Sprintf("const Package = pkg.Package(\n    name: %q,\n    bins: [pkg.Bin(name: %q, root: \".\")],\n)\n", name, name)
				files[name+"/main.mk"] = "export Main(sys: &System): int {\n    return 0\n}\n"
			}
			ws := writeTree(t, files)
			roots := make([]string, len(members))
			for i, m := range members {
				roots[i] = filepath.Join(ws, m)
			}
			t.Setenv("LIB", "")
			cwd := t.TempDir()
			switch tc.name {
			case "possible embedded input", "reserve last worker":
				// build.File in next can read producer.exe in its package root.
				cwd = roots[1]
			case "library search directory":
				t.Setenv("LIB", filepath.ToSlash(cwd)+"/./")
			}
			t.Chdir(cwd)
			llvm := workspaceScheduleLLVMDir(t)
			synctest.Test(t, func(t *testing.T) {
				release, done := make(chan struct{}), make(chan struct{})
				var started [3]bool
				var finish []int
				go func() {
					source.Guard("schedule workspace builds", source.Span{}, func() {
						defer close(done)
						cfg := Config{Target: types.X86_64Windows, Jobs: tc.jobs, GenView: true, LLVMDir: llvm}
						RunWorkspaceMembers(cfg, roots, false, func(i int, _ Config, turn WorkspacePlacement) {
							started[i] = true
							if i == 0 {
								<-release
							}
							turn.wait()
						}, func(i int, fault string) {
							if fault != "" {
								t.Errorf("member %d: %s", i, fault)
							}
							finish = append(finish, i)
						})
					})
				}()
				synctest.Wait()
				if started != tc.want || len(finish) != 0 {
					t.Errorf("started %v, want %v, published %v", started, tc.want, finish)
				}
				close(release)
				<-done
				if !slices.Equal(finish, []int{0, 1, 2}) {
					t.Errorf("publication order = %v", finish)
				}
			})
		})
	}
}

func TestWorkspaceMemberJobs_DLLCopyWrites(t *testing.T) {
	dir := t.TempDir()
	target := types.X86_64Windows
	for _, kind := range []string{linkDynamic, linkLazy} {
		t.Run(kind, func(t *testing.T) {
			m := &Manifest{
				Bins:  []Bin{{Name: "app", Root: "."}},
				Links: []Link{{Kind: kind, Name: "payload.dll", Path: "ffi/source.DLL", Target: target.Name}},
			}
			got, ok := workspaceBuildIO(Config{Target: target}, dir, dir, m)
			if want := pathKey(filepath.Join(dir, "payload.dll")); !ok || !slices.Contains(got.writes.files, want) {
				t.Fatalf("%s DLL copy not in writes: %v", kind, got.writes.files)
			}
			m.Links[0].Name = "source.mk"
			if _, ok := workspaceBuildIO(Config{Target: target}, dir, dir, m); ok {
				t.Fatal("a DLL copy could change a later member's source listing")
			}
		})
	}
}

func TestWorkspaceMemberJobs_CViewWrites(t *testing.T) {
	root := t.TempDir()
	target := types.X86_64Windows
	m := &Manifest{CImports: []CImport{{Name: "api"}}}
	for _, all := range []bool{false, true} {
		t.Run(fmt.Sprintf("all targets %t", all), func(t *testing.T) {
			got, ok := workspaceBuildIO(Config{Target: target, AllTargets: all}, root, root, m)
			if !ok {
				t.Fatal("C view writes are not planned")
			}
			host := pathKey(filepath.Join(root, "gen", target.Name, "c", "api.mk"))
			other := pathKey(filepath.Join(root, "gen", types.X86_64Linux.Name, "c", "api.mk"))
			if !slices.Contains(got.early.files, host) || slices.Contains(got.early.files, other) != all {
				t.Errorf("C view writes = %v, want the host and only requested targets", got.early.files)
			}
		})
	}
}
