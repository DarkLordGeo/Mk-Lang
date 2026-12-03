// Why: MXCSR coverage must not depend on when a separate window thread runs.
// What: TestGpu_MxcsrTeardown checks the Windows presentation fixture.
// How: defers destruction on the std.window thread in a private std copy,
// then runs the MXCSR block with WARP and checks that presentation ran.

package std

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGpu_MxcsrTeardown(t *testing.T) {
	root := t.TempDir()
	stdDir := copyStd(t, root, nil)
	path := filepath.Join(stdDir, "window", "thread.mk")
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const destroy = "ProcessReqDestroy(addr: uint) {"
	if strings.Count(string(src), destroy) != 1 {
		t.Fatal("expected one Win32 destroy handler")
	}
	// Leave the request pending through process exit. This is the same
	// state the test would see if the window thread had not run it yet.
	src = []byte(strings.Replace(string(src), destroy, destroy+"\n    if addr != 0 {\n        return\n    }", 1))
	if err := os.WriteFile(path, src, 0o644); err != nil {
		t.Fatal(err)
	}
	out, status := mkCmdEnv(t, root, stdDir, []string{"MK_GPU_ADAPTER=warp"},
		"test", "--std=std.gpu", "-run", "device MXCSR", "-j", "2", "--timeout", "45s", "--show-output")
	if status != 0 || !strings.Contains(out, "1 passed, 0 failed") {
		t.Fatalf("MXCSR block (exit %d):\n%s", status, out)
	}
	if strings.Contains(out, "skip:") || strings.Contains(out, "present step skipped:") {
		t.Skipf("requires WARP and a Win32 presentation surface:\n%s", out)
	}
}
