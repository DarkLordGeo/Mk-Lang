// Why: parallel workspace builds must not multiply the caller's -j budget.
// What: tests for the workspace scheduler and its clang work.
// How: hold workers at barriers to count live budget slots, and observe
// completed real compiler children in independent cold member sessions.

package driver

import (
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"mk/internal/source"
	"mk/internal/toolchain"
	"mk/internal/types"
)

func TestWorkspaceMemberJobs_Budget(t *testing.T) {
	for _, tc := range []struct {
		name              string
		jobs, members     int
		workers, jobsEach int
		serial            bool
	}{
		{"one job", 1, 3, 1, 1, false},
		{"fewer than four jobs", 3, 3, 1, 3, false},
		{"worker bound", 8, 5, 4, 2, false},
		{"member bound", 8, 3, 3, 2, false},
		{"uneven share", 7, 2, 2, 3, false},
		{"one member", 8, 1, 1, 8, false},
		{"shared destination", 8, 3, 1, 8, true},
		{"default", 0, 1, 1, runtime.NumCPU(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				roots := []string{"third", "first", "second", "fourth", "fifth"}[:tc.members]
				gates := make([]chan struct{}, len(roots))
				for i := range gates {
					gates[i] = make(chan struct{})
				}
				started := make([]int, len(roots))
				var finished []int
				parent := Config{Jobs: tc.jobs, ExtraObjects: []string{"relative.obj"}}
				done := make(chan struct{})
				go func() {
					defer close(done)
					RunWorkspaceMembers(parent, roots, tc.serial, func(i int, cfg Config, _ WorkspacePlacement) {
						started[i] = cfg.Jobs
						if cfg.Root != roots[i] || cfg.ExtraObjects[0] != "relative.obj" {
							t.Errorf("member %d got root %q and objects %v", i, cfg.Root, cfg.ExtraObjects)
						}
						cfg.ExtraObjects[0] = cfg.Root
						<-gates[i]
						if i == 1 {
							panic("member fault")
						}
					}, func(i int, fault string) {
						finished = append(finished, i)
						if i == 1 && !strings.Contains(fault, "member fault") || i != 1 && fault != "" {
							t.Errorf("member %d fault = %q", i, fault)
						}
					})
				}()
				synctest.Wait()
				want := make([]int, len(roots))
				for i := range tc.workers {
					want[i] = tc.jobsEach
				}
				if !slices.Equal(started, want) {
					t.Errorf("first wave jobs = %v, want %v", started, want)
				}
				if tc.workers > 1 {
					// Let a later member finish first while the first is held.
					close(gates[1])
					synctest.Wait()
				}
				if len(finished) != 0 {
					t.Errorf("published before first member finished: %v", finished)
				}
				for i, gate := range gates {
					if i != 1 || tc.workers == 1 {
						close(gate)
					}
				}
				<-done
				var order []int
				for i := range roots {
					order = append(order, i)
					if started[i] != tc.jobsEach {
						t.Errorf("member %d got %d jobs, want %d", i, started[i], tc.jobsEach)
					}
				}
				if !slices.Equal(finished, order) || parent.ExtraObjects[0] != "relative.obj" {
					t.Errorf("finished %v, want %v, caller objects %v", finished, order, parent.ExtraObjects)
				}
			})
		})
	}
}

func TestWorkspaceMemberJobs_PlacementOrder(t *testing.T) {
	for _, exit := range []string{"no placement", "panic"} {
		t.Run(exit, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				placed := make(chan int, 3)
				done := make(chan struct{})
				skipped := make(chan struct{})
				go func() {
					defer close(done)
					RunWorkspaceMembers(Config{Jobs: 8}, []string{"first", "skip", "last"}, false, func(i int, _ Config, turn WorkspacePlacement) {
						if i == 1 {
							defer close(skipped)
							if exit == "panic" {
								panic("member fault")
							}
							return
						}
						turn.wait()
						placed <- i
						if i == 0 {
							<-release
						}
					}, func(i int, fault string) {
						want := i == 1 && exit == "panic"
						if (fault != "") != want {
							t.Errorf("member %d: unexpected fault %q", i, fault)
						}
					})
				}()
				synctest.Wait()
				select {
				case <-skipped:
				default:
					t.Error("the middle member did not finish while the first was held")
				}
				if len(placed) != 1 {
					t.Errorf("%d members placed before the first finished, want 1", len(placed))
				}
				close(release)
				<-done
				close(placed)
				var got []int
				for i := range placed {
					got = append(got, i)
				}
				if !slices.Equal(got, []int{0, 2}) {
					t.Errorf("placement order = %v, want [0 2]", got)
				}
			})
		})
	}
}

func TestWorkspaceMemberJobs_GeneratedInputOrder(t *testing.T) {
	ws := writeTree(t, map[string]string{
		"pkg.mk": `const Package = pkg.Package(
    name: "workspace",
    members: ["app/producer", "app", "independent"],
)
`,
		"app/producer/pkg.mk": "const Package = pkg.Package(\n    name: \"producer\",\n)\n",
		"app/producer/a/a.mk": "import g\n\ngen g.Make()\n",
		"app/producer/g/g.mk": `export Make(g: mut Gen) {
    g.Emit(quote {
        export const N: int = 1
    })
}
`,
		"app/pkg.mk":         "const Package = pkg.Package(\n    name: \"app\",\n)\n",
		"app/app.mk":         "import std.build\n\nconst Data: []u8 = build.File(\"producer/a/gen/x86_64-windows/gen.mk\")\n",
		"independent/pkg.mk": "const Package = pkg.Package(\n    name: \"independent\",\n)\n",
		"independent/lib.mk": "export const Number: int = 1\n",
	})
	roots := []string{filepath.Join(ws, "app", "producer"), filepath.Join(ws, "app"), filepath.Join(ws, "independent")}
	t.Chdir(t.TempDir())
	t.Setenv("LIB", "")
	t.Setenv("SystemRoot", t.TempDir())
	cfg := Config{Target: types.X86_64Windows, Jobs: 8, GenView: true, LLVMDir: t.TempDir()}
	synctest.Test(t, func(t *testing.T) {
		release, done := make(chan struct{}), make(chan struct{})
		var started [3]bool
		var finish []int
		go func() {
			source.Guard("schedule members with generated inputs", source.Span{}, func() {
				defer close(done)
				RunWorkspaceBuildMembers(cfg, roots, false, func(i int, _ Config, _ WorkspacePlacement) {
					started[i] = true
					if i == 0 {
						<-release
					}
				}, func(i int, fault string) {
					if fault != "" {
						t.Errorf("member %d: %s", i, fault)
					}
					finish = append(finish, i)
				})
			})
		}()
		synctest.Wait()
		if want := [3]bool{true, false, true}; started != want || len(finish) != 0 {
			t.Errorf("before producer finishes: started %v, want %v, published %v", started, want, finish)
		}
		close(release)
		<-done
		if !started[1] || !slices.Equal(finish, []int{0, 1, 2}) {
			t.Errorf("after producer finishes: started %v, published %v", started, finish)
		}
	})
}

func TestWorkspaceMemberJobs_Clang(t *testing.T) {
	tools := needTools(t)
	ws := writeTree(t, map[string]string{
		"pkg.mk":    "const Package = pkg.Package(\n    name: \"workspace\",\n    members: [\"c\", \"a\", \"b\"],\n)\n",
		"a/pkg.mk":  "const Package = pkg.Package(\n    name: \"a\",\n    bins: [pkg.Bin(name: \"a\", root: \".\")],\n)\n",
		"b/pkg.mk":  "const Package = pkg.Package(\n    name: \"b\",\n    bins: [pkg.Bin(name: \"b\", root: \".\")],\n)\n",
		"c/pkg.mk":  "const Package = pkg.Package(\n    name: \"c\",\n    bins: [pkg.Bin(name: \"c\", root: \".\")],\n)\n",
		"a/main.mk": processCountSource,
		"b/main.mk": processCountSource,
		"c/main.mk": processCountSource,
	})
	roots, err := WorkspaceMembers(Config{Root: ws, Target: types.X86_64Windows})
	if err != nil || len(roots) != 3 {
		t.Fatalf("workspace roots %v: %v", roots, err)
	}
	for _, tc := range []struct {
		name    string
		profile types.Profile
		backend BackendMode
	}{
		{"LLVM dev", types.Dev, BackendLLVM},
		{"COFF release", types.Release, BackendLLVM},
		{"native fallback", types.Dev, BackendNative},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			cfg := Config{Tools: tools, Target: types.X86_64Windows, Jobs: 8, Profile: tc.profile, Backend: tc.backend, NoCache: true}
			RunWorkspaceBuildMembers(cfg, roots, false, func(i int, cfg Config, turn WorkspacePlacement) {
				var compiles, thin atomic.Int64
				cfg.TestHooks.OnProcess = func(tool, class string) {
					if tool != toolchain.NameClang {
						return
					}
					switch class {
					case "compile":
						compiles.Add(1)
					case "thin-backend":
						thin.Add(1)
					}
				}
				s, err := NewSession(cfg)
				if err != nil {
					t.Error(err)
					return
				}
				r, paths, err := turn.Build(s, "")
				if err != nil || len(r.Report.Diags) != 0 || len(paths) != 1 {
					t.Errorf("member %s: build outputs %v, error %v\n%s", cfg.Root, paths, err, r.Report.Text(r.Sources))
					return
				}
				t.Logf("member %s: -j %d, compile=%d thin-backend=%d", filepath.Base(cfg.Root), cfg.Jobs, compiles.Load(), thin.Load())
				if cfg.Jobs != 2 || compiles.Load() == 0 || tc.profile == types.Release && thin.Load() == 0 {
					t.Errorf("member %s did not compile with its share of the budget", cfg.Root)
				}
			}, func(i int, fault string) {
				if fault != "" {
					t.Errorf("member %d: %s", i, fault)
				}
			})
		})
	}
}
