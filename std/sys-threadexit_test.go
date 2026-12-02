// Why: a thread std starts holds OS resources (a Windows thread handle; a
// Linux stack mapping and alternate signal stack; a macOS alternate signal
// stack) that must be given back when its entry returns, or a process that
// starts and ends threads grows without bound.
// What: TestSysThreadExit_WindowsBlocks and TestSysThreadExit_LinuxBlocks,
// the "ThreadExit" blocks of std/sys/windows/tests_threadexit.mk and
// std/sys/linux/tests_threadexit.mk, and TestSysThreadExit_Targets, which
// checks std (its test files included) for every target.
// How: the Windows blocks run natively on a Windows host in dev, release
// and the native backend; the Linux blocks run through wsl.exe in dev and
// release, only with MK_LINUX=1, under tools/wsl-lock.ps1, go test -p 1;
// the target check runs mk check on an empty program with the std copy.

package std

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSysThreadExit_WindowsBlocks(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows blocks")
	}
	root, stdDir := missStd(t)
	for _, extra := range [][]string{nil, {"-release"}, {"--backend=native"}} {
		args := append([]string{"test", "--std=std.sys", "-run", "ThreadExit"}, extra...)
		out, status := mkCmd(t, root, stdDir, args...)
		if strings.Contains(out, "no usable LLVM") {
			t.Skipf("needs the LLVM toolchain: %s", out)
		}
		if status != 0 || !strings.Contains(out, "\n3 passed, 0 failed") {
			t.Errorf("mk %s: status %d, want 3 passed\n%s", strings.Join(args, " "), status, out)
		}
	}
}

func TestSysThreadExit_LinuxBlocks(t *testing.T) {
	stdioNeedWSL(t)
	root, stdDir := missStd(t)
	for _, release := range []bool{false, true} {
		args := []string{"test", "--std=std.sys", "--target", "x86_64-linux", "-run", "ThreadExit"}
		if release {
			args = append(args, "-release")
		}
		out, status := mkCmd(t, root, stdDir, args...)
		if strings.Contains(out, "no usable LLVM") {
			t.Skipf("needs the LLVM toolchain: %s", out)
		}
		if status != 0 || !strings.Contains(out, "\n4 passed, 0 failed") {
			t.Errorf("mk %s: status %d, want 4 passed\n%s", strings.Join(args, " "), status, out)
		}
	}
}

func TestSysThreadExit_Targets(t *testing.T) {
	root, stdDir := missStd(t)
	src := "export Main(sys: &System) {\n}\n"
	if err := os.WriteFile(filepath.Join(root, "main.mk"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tg := range []string{"x86_64-linux", "aarch64-linux", "aarch64-macos", "x86_64-windows"} {
		out, status := mkCmd(t, root, stdDir, "check", "--target", tg, "main.mk")
		if status != 0 {
			t.Errorf("mk check --target %s: status %d\n%s", tg, status, out)
		}
	}
}
