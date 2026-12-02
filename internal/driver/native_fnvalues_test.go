// Why: a function value made in a pack one backend emits and called in a
// pack the other emits only works when both give the function the same
// calling convention, and only a --backend=native build mixes the two
// backends in one executable; the corpus runs its programs under the
// default backend only.
//
// What: TestNativeBackendFnValuesAcrossBackends.
//
// How: tests/programs/fnvalueabi, sectionconstabi and ioentryabi are built with
// --backend=native and run; each module's packs must go to the backend
// the program's comments name (lib and app natively, the others to LLVM
// for the named reason), and stdout must be the program's .out file.

package driver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeBackendFnValuesAcrossBackends(t *testing.T) {
	t.Parallel()
	needTools(t)
	cases := []struct {
		prog string
		// packs maps a module to "" (emitted natively) or the reason its
		// packs fall back to LLVM.
		packs map[string]string
	}{
		{"fnvalueabi", map[string]string{"lib": "", "app": "", "glue": "inline asm"}},
		// app's Count ends in a become, which the native backend lowers
		// itself (TestNativeBackendBecome), so app is emitted natively
		// too; tab's section const still goes to LLVM.
		{"sectionconstabi", map[string]string{"lib": "", "app": "", "tab": "custom section const"}},
		// Both of ioentryabi's modules are emitted natively, app's become
		// included; that both backends give lib.Kill the C ABI is
		// TestBackendsAgreeOnFunctionABI's check.
		{"ioentryabi", map[string]string{"lib": "", "app": ""}},
	}
	for _, c := range cases {
		t.Run(c.prog, func(t *testing.T) {
			want, err := os.ReadFile(filepath.Join("..", "..", "tests", "programs", c.prog+".out"))
			if err != nil {
				t.Fatal(err)
			}
			out, status, events := runDriverProgram(t, programCopy(t, c.prog), Config{NoCache: true, Backend: BackendNative})
			if status != 0 || out != string(want) {
				t.Errorf("exit %d, stdout %q; want exit 0 and %q", status, out, want)
			}
			seen := map[string]int{}
			for _, ev := range events {
				mod, _, _ := strings.Cut(ev.First, ".")
				reason, ok := c.packs[mod]
				if !ok {
					continue
				}
				seen[mod]++
				switch {
				case reason == "" && !ev.Native:
					t.Errorf("pack %s (first %s) fell back to LLVM (%q); want it emitted natively", ev.Name, ev.First, ev.FallbackReason)
				case reason != "" && (ev.Native || ev.FallbackReason != reason):
					t.Errorf("pack %s (first %s): native %v, fallback %q; want a fallback for %q", ev.Name, ev.First, ev.Native, ev.FallbackReason, reason)
				}
			}
			for mod := range c.packs {
				if seen[mod] == 0 {
					t.Errorf("no pack of module %s in the build", mod)
				}
			}
		})
	}
}

// programCopy copies tests/programs/<name> (a package directory or one
// .mk file) to a fresh directory and returns the copy's root, so a build
// writes nothing beside the program's sources.
func programCopy(t *testing.T, name string) string {
	t.Helper()
	src := filepath.Join("..", "..", "tests", "programs", name)
	dst := filepath.Join(t.TempDir(), name)
	if strings.HasSuffix(name, ".mk") {
		copyFileT(t, src, dst)
		return dst
	}
	copyDirAll(t, src, dst)
	return dst
}
