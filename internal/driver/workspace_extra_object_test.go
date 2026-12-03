// Why: an object passed with --object can direct the ELF linker to another input.
// What: workspace build ordering for extra objects with dependent libraries.
// How: cross-link on both ELF architectures with a barrier before the
// producer replaces the archive named by an extra object's .deplibs.

package driver

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"

	"mk/internal/source"
	"mk/internal/types"
)

func TestWorkspaceMemberJobs_ELFExtraObject(t *testing.T) {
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
				"consumer/pkg.mk": `const Package = pkg.Package(
    name: "consumer",
    bins: [pkg.Bin(name: "consumer", root: ".")],
    unsafe_modules: ["."],
)
`,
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
					cfg.ExtraObjects = []string{obj}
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
							source.Guard("schedule members with ELF extra objects", source.Span{}, func() {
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
