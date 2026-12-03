// Why: an extra linker input passed with --object can direct the linker to
// another file (such as ELF .deplibs or Mach-O re-exports).
// What: workspace build ordering for extra objects with dependent libraries.
// How: cross-link on ELF and Mach-O targets with a barrier before the
// producer replaces the library named by the extra input.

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

func TestWorkspaceMemberJobs_MachOExtraObject(t *testing.T) {
	tools := needTools(t)
	for _, tc := range []struct {
		name   string
		target types.Target
		tbd    bool
	}{
		{"aarch64-macos/dylib", types.Aarch64Macos, false},
		{"x86_64-macos/tbd", types.X86_64Macos, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := writeTree(t, map[string]string{
				"pkg.mk": `const Package = pkg.Package(
    name: "workspace",
    members: ["producer", "consumer"],
)
`,
				"producer/pkg.mk": fmt.Sprintf(`const Package = pkg.Package(
    name: "producer",
    bins: [pkg.Bin(name: "producer", root: ".")],
    links: [pkg.Link(name: "libapi.dylib", kind: "dynamic", path: "lib/libapi.dylib", target: %q)],
    unsafe_modules: ["."],
)
`, tc.target.Name),
				"producer/main.mk": `extern Producer(): i32

export Main(sys: &System): int {
    unsafe "Producer takes no arguments and returns an integer" {
        return int(Producer())
    }
}
`,
				"consumer/pkg.mk": `const Package = pkg.Package(
    name: "consumer",
    bins: [pkg.Bin(name: "consumer", root: ".")],
    unsafe_modules: ["."],
)
`,
				"consumer/main.mk": `extern Api(): i32

export Main(sys: &System): int {
    unsafe "Api takes no arguments and returns an integer" {
        return int(Api())
    }
}
`,
			})
			roots := []string{filepath.Join(ws, "producer"), filepath.Join(ws, "consumer")}
			cwd := t.TempDir()
			t.Chdir(cwd)
			lib := filepath.Join(cwd, "libapi.dylib")
			producerLib := filepath.Join(roots[0], "lib", "libapi.dylib")
			machoDylib(t, tools, producerLib, tc.target, "@executable_path/libapi.dylib",
				"int Producer(void) { return 11; }\nint Api(void) { return 22; }\n")

			oldPath := filepath.Join(t.TempDir(), "libapi.dylib")
			machoDylib(t, tools, oldPath, tc.target, "@executable_path/libapi.dylib",
				"int Producer(void) { return 11; }\nint OldApi(void) { return 10; }\n")
			old, err := os.ReadFile(oldPath)
			if err != nil {
				t.Fatal(err)
			}

			extraDir := t.TempDir()
			var extra string
			if tc.tbd {
				extra = filepath.Join(extraDir, "libglue.tbd")
				stub := fmt.Sprintf(`--- !tapi-tbd
tbd-version:     4
targets:         [ x86_64-macos, arm64-macos ]
install-name:    '/usr/lib/libglue.dylib'
current-version: 1
reexported-libraries:
  - targets:         [ x86_64-macos, arm64-macos ]
    libraries:       [ '%s' ]
exports:
  - targets:         [ x86_64-macos, arm64-macos ]
    symbols:         [ _GlueUnused ]
...
`, filepath.ToSlash(lib))
				if err := os.WriteFile(extra, []byte(stub), 0o644); err != nil {
					t.Fatal(err)
				}
			} else {
				extra = filepath.Join(extraDir, "libglue.dylib")
				machoReexportExtraDylib(t, tools, extra, tc.target, filepath.ToSlash(lib))
			}

			cfg := Config{Root: roots[0], Target: tc.target, Tools: tools, Jobs: 1, Backend: BackendLLVM, NoCache: true}
			for _, jobs := range []int{1, 8} {
				t.Run(fmt.Sprintf("j%d", jobs), func(t *testing.T) {
					if err := os.WriteFile(lib, old, 0o644); err != nil {
						t.Fatal(err)
					}
					cfg := cfg
					cfg.Jobs = jobs
					cfg.ExtraObjects = []string{extra}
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
							source.Guard("schedule members with Mach-O extra objects", source.Span{}, func() {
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
							t.Error("consumer started before the producer replaced libapi.dylib")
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

func machoReexportExtraDylib(t *testing.T, tools *toolchain.Tools, out string, target types.Target, reexportPath string) {
	t.Helper()
	dir := t.TempDir()
	inner := filepath.Join(dir, "inner.dylib")
	machoDylib(t, tools, inner, target, reexportPath, "int Api(void) { return 22; }\n")
	obj := cObject(t, tools, dir, "glue", machoTriple(target), "int GlueUnused(void) { return 1; }\n")
	sys := filepath.Join(dir, "libSystem.tbd")
	if err := os.WriteFile(sys, []byte(toolchain.TBD(nil)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		t.Fatal(err)
	}
	cTool(t, tools, dir, "ld64.lld", "-dylib", "-arch", machoArch(target), "-platform_version", "macos", "11.0", "11.0",
		"-install_name", "/usr/lib/libglue.dylib", "-o", out, obj, sys, "-reexport_library", inner)
}
