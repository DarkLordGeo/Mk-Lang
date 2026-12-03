// Why: path aliases in LLVM and library discovery must not alter the
// dependencies expected by schedule-only fixtures.
// What: TestWorkspaceMemberJobs_DiscoveryIsolation reruns the fixtures.
// How: give the child a junction in each ambient discovery input in turn.

package driver

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func workspaceScheduleLLVMDir(t *testing.T) string {
	t.Helper()
	llvm := t.TempDir()
	t.Setenv("MK_LLVM", llvm)
	t.Setenv("SystemRoot", t.TempDir())
	// Pass the directory explicitly so discovery never consults PATH, the
	// installed defaults or a bundle while the fixture plans its schedule.
	return llvm
}

func TestWorkspaceMemberJobs_DiscoveryIsolation(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("requires a Windows directory junction")
	}
	real := t.TempDir()
	if err := os.Mkdir(filepath.Join(real, "System32"), 0o755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "junction")
	if out, err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", alias, real).CombinedOutput(); err != nil {
		t.Fatalf("create directory junction: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		if err := os.Remove(alias); err != nil {
			t.Errorf("remove junction: %v", err)
		}
	})
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"MK_LLVM", "PATH", "SystemRoot"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("MK_LLVM", "")
			t.Setenv(name, alias)
			cmd := exec.Command(exe, "-test.run", `^(TestWorkspaceMemberJobs_SlowFinish|TestWorkspaceMemberJobs_BuildInputOrder)$`, "-test.timeout=2m")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("scheduler fixtures with a junction in %s: %v\n%s", name, err, out)
			}
		})
	}
}
