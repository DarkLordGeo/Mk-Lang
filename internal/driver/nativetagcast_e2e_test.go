// Why: tests/programs/nativetagcast matches negative variants of signed-tag
// enums and casts floats at or above 2^63 into a u64-tagged enum; the native
// x86-64 backend must print what the LLVM backend prints, and the corpus
// case that runs the program has no way to pick a backend.
//
// What: TestNativeTagCastProgramBothBackends builds the program with LLVM in
// dev, with the native backend, and with LLVM in release, and checks that
// each executable prints tests/programs/nativetagcast.out;
// runProgramOnBackends does that for any directory program under
// tests/programs.
//
// How: NewSession on the program's directory with a fresh cache per mode;
// runExe runs the result on the host for x86_64-windows, and for
// x86_64-linux only when MK_LINUX=1.

package driver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mk/internal/types"
)

func TestNativeTagCastProgramBothBackends(t *testing.T) {
	runProgramOnBackends(t, "nativetagcast")
}

// runProgramOnBackends builds tests/programs/<name> with LLVM in dev, with
// the native backend and with LLVM in release, runs each executable and
// compares its stdout with tests/programs/<name>.out.
func runProgramOnBackends(t *testing.T, name string) {
	tools := needTools(t)
	root, err := filepath.Abs(filepath.Join("..", "..", "tests", "programs", name))
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(root + ".out")
	if err != nil {
		t.Fatal(err)
	}
	wantOut := strings.ReplaceAll(string(want), "\r\n", "\n")
	modes := []struct {
		name    string
		profile types.Profile
		backend BackendMode
	}{
		{"Dev", types.Dev, BackendLLVM},
		{"Native", types.Dev, BackendNative},
		{"Release", types.Release, BackendLLVM},
	}
	for _, target := range []types.Target{types.X86_64Windows, types.X86_64Linux} {
		if target.OS == types.OSLinux && !linuxRun() {
			continue
		}
		for _, m := range modes {
			t.Run(target.Name+"/"+m.name, func(t *testing.T) {
				if target.OS == types.OSLinux && m.backend == BackendNative {
					wslGuard()
				}
				out := filepath.Join(t.TempDir(), name+exeSuffix(target))
				s, err := NewSession(Config{
					Root:     root,
					CacheDir: t.TempDir(),
					Target:   target,
					Profile:  m.profile,
					Backend:  m.backend,
					Tools:    tools,
				})
				if err != nil {
					t.Fatal(err)
				}
				res, paths, err := s.Build(out)
				if err != nil || len(res.Report.Diags) != 0 {
					t.Fatalf("build failed: err=%v\n%s", err, res.Report.Text(res.Sources))
				}
				stdout, stderr, code := runExe(t, target, paths[0], "")
				if code != 0 || stdout != wantOut {
					t.Fatalf("exit=%d stdout=%q stderr=%q; want exit 0 and stdout %q", code, stdout, stderr, wantOut)
				}
			})
		}
	}
}
