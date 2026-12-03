// Why: a regular archive can ask the linker to read another member's output.
// What: workspace builds with ELF dependent-library directives.
// How: hold the producer before it replaces an old archive and check that
// the consumer starts only after the replacement, just as in a serial build.

package driver

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"

	"mk/internal/source"
	"mk/internal/toolchain"
	"mk/internal/types"
)

func TestWorkspaceMemberJobs_ELFDependentArchive(t *testing.T) {
	tools := needTools(t)
	for _, target := range []types.Target{types.X86_64Linux, types.Aarch64Linux} {
		t.Run(target.Name, func(t *testing.T) {
			const apiSource = "export extern %s(): i32 {\n    return %d\n}\n"
			ws := writeTree(t, map[string]string{
				"pkg.mk": `const Package = pkg.Package(
    name: "workspace",
    members: ["producer", "consumer"],
)
`,
				"producer/pkg.mk": `const Package = pkg.Package(
    name: "producer",
    bins: [pkg.Bin(name: "api", root: ".", kind: "static", runtime: "none")],
)
`,
				"producer/api.mk": fmt.Sprintf(apiSource, "OldApi", 11),
				"consumer/pkg.mk": fmt.Sprintf(`const Package = pkg.Package(
    name: "consumer",
    bins: [pkg.Bin(name: "consumer", root: ".")],
    links: [pkg.Link(name: "glue", kind: "static", path: "libglue.a", target: %q)],
    unsafe_modules: ["."],
)
`, target.Name),
				"consumer/main.mk": `extern Glue(): i32

export Main(sys: &System): int {
    unsafe "Glue takes no arguments and returns an integer" {
        return int(Glue())
    }
}
`,
			})
			roots := []string{filepath.Join(ws, "producer"), filepath.Join(ws, "consumer")}
			cwd := t.TempDir()
			t.Chdir(cwd)
			lib := filepath.Join(cwd, "libapi.a")
			src := fmt.Sprintf("#pragma comment(lib, %q)\nextern int Api(void);\nint Glue(void) { return Api(); }\n", filepath.ToSlash(lib))
			obj := cObject(t, tools, t.TempDir(), "glue", target.LLVMTriple, src)
			if err := toolchain.WriteArchive(filepath.Join(roots[1], "libglue.a"), []string{obj}); err != nil {
				t.Fatal(err)
			}

			cfg := Config{Root: roots[0], Target: target, Tools: tools, Jobs: 1, Backend: BackendLLVM, NoCache: true}
			if err := buildWorkspaceArchiveMember(cfg, WorkspacePlacement{}); err != nil {
				t.Fatalf("seed old archive: %v", err)
			}
			old, err := os.ReadFile(lib)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(roots[0], "api.mk"), fmt.Appendf(nil, apiSource, "Api", 22), 0o644); err != nil {
				t.Fatal(err)
			}

			for _, jobs := range []int{1, 8} {
				t.Run(fmt.Sprintf("j%d", jobs), func(t *testing.T) {
					if err := os.WriteFile(lib, old, 0o644); err != nil {
						t.Fatal(err)
					}
					cfg := cfg
					cfg.Jobs = jobs
					run := func(i int, member Config, placement WorkspacePlacement) {
						if err := buildWorkspaceArchiveMember(member, placement); err != nil {
							t.Errorf("%s: %v", filepath.Base(roots[i]), err)
						}
					}
					finish := func(i int, fault string) {
						if fault != "" {
							t.Errorf("%s: %s", filepath.Base(roots[i]), fault)
						}
					}
					if jobs == 1 {
						RunWorkspaceMembers(cfg, roots, false, run, finish)
						return
					}
					synctest.Test(t, func(t *testing.T) {
						release, done := make(chan struct{}), make(chan struct{})
						consumerStarted := make(chan struct{})
						go func() {
							source.Guard("schedule members with dependent archives", source.Span{}, func() {
								defer close(done)
								RunWorkspaceMembers(cfg, roots, false, func(i int, member Config, placement WorkspacePlacement) {
									if i == 0 {
										<-release
									} else {
										close(consumerStarted)
									}
									run(i, member, placement)
								}, finish)
							})
						}()
						synctest.Wait()
						select {
						case <-consumerStarted:
							t.Error("consumer started before the producer replaced libapi.a")
						default:
						}
						close(release)
						<-done
					})
				})
			}
		})
	}
}

func buildWorkspaceArchiveMember(cfg Config, placement WorkspacePlacement) error {
	s, err := NewSession(cfg)
	if err != nil {
		return err
	}
	r, paths, err := placement.Build(s, "")
	if err != nil {
		return err
	}
	if len(r.Report.Diags) != 0 || len(paths) != 1 {
		return fmt.Errorf("build outputs %v\n%s", paths, r.Report.Text(r.Sources))
	}
	return nil
}
