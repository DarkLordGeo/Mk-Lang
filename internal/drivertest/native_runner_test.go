// Why: WSL is gated independently of the required host test leaves.
// What: runner opt-in and per-launch guard checks.
// How: use an empty PATH for discovery and a Go test child for execution.

package drivertest

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"mk/internal/types"
)

func TestRunner_DisabledLinuxWithNoWSL(t *testing.T) {
	if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
		t.Skip("requires an x86_64 Windows host")
	}
	const probe = "MK_DRIVERTEST_RUNNER_TARGET"
	if name := os.Getenv(probe); name != "" {
		t.Setenv("PATH", t.TempDir())
		t.Setenv("NoDefaultCurrentDirectoryInExePath", "1")
		if p, err := exec.LookPath("wsl.exe"); err == nil {
			t.Fatalf("test must hide WSL, still found %q", p)
		}
		target, ok := types.TargetByName(name)
		if !ok {
			t.Fatalf("unknown test target %q", name)
		}
		if prefix := Runner(t, target); len(prefix) != 0 {
			t.Fatalf("unexpected runner %q", prefix)
		}
		return
	}
	for _, tc := range []struct {
		name, target, gate, message string
		exit                        int
	}{
		{"disabled", "x86_64-linux", "", LinuxOff, 0},
		{"disabled under gate", "x86_64-linux", "1", LinuxOff, 0},
		{"unavailable under gate", "aarch64-linux", "1", "MK_GATE=1, not run: no runner", 1},
		{"native under gate", "x86_64-windows", "1", "--- PASS: TestRunner_", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := harnessChild(t, "TestRunner_DisabledLinuxWithNoWSL", probe+"="+tc.target, "MK_GATE="+tc.gate)
			out, err := cmd.CombinedOutput()
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != tc.exit || !strings.Contains(string(out), tc.message) {
				t.Fatalf("child: %v\n%s\nwant exit %d and %q", err, out, tc.exit, tc.message)
			}
		})
	}
}

func TestRunExe_RechecksWSLGuard(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	prefix := []string{exe, "-test.run=^$"}
	for _, tc := range []struct {
		name, permit, wantPanic string
	}{
		{"lock removed", "MK_WSL_LOCKED", "outside the WSL lock"},
		{"waiver removed", "MK_WSL_UNLOCKED_OK", "outside the WSL lock"},
		{"opt-in removed", "MK_LINUX", "started without MK_LINUX=1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := map[string]string{"MK_LINUX": "1", tc.permit: "1"}
			if tc.permit == "MK_LINUX" {
				env["MK_WSL_LOCKED"] = "1"
			}
			getenv := func(key string) string { return env[key] }
			// A previous successful launch must not authorize another one.
			if out, stderr, code := runExe(t, prefix, getenv, "fixture", ""); code != 0 {
				t.Fatalf("fake runner exit %d\n%s\n%s", code, out, stderr)
			}
			delete(env, tc.permit)
			defer func() {
				got, _ := recover().(string)
				if !strings.Contains(got, tc.wantPanic) {
					t.Errorf("guard panic = %q, want %q", got, tc.wantPanic)
				}
			}()
			runExe(t, prefix, getenv, "fixture", "")
		})
	}
}
