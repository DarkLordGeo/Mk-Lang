// Why: clipboard contention is an OS condition, not a failed round trip.
// What: TestWindow_ClipboardContention checks the clipboard block's verdict.
// How: warms the test image, then keeps the real clipboard open on the
// calling OS thread until the child has reported that it could not open it.

package std

import (
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func TestWindow_ClipboardContention(t *testing.T) {
	for _, name := range []string{"clipboard round-trips", "clipboard read calls the caller's allocator"} {
		t.Run(name, func(t *testing.T) {
			checkClipboardContention(t, name)
		})
	}
}

func checkClipboardContention(t *testing.T, name string) {
	t.Helper()
	root := t.TempDir()
	args := []string{"test", "--std=std.window", "-run", name, "-j", "2", "--timeout", "30s", "--show-output"}
	out, status := mkCmd(t, root, "", args...)
	if status != 0 || !strings.Contains(out, "1 passed, 0 failed") {
		t.Fatalf("warm clipboard block (exit %d):\n%s", status, out)
	}
	if strings.Contains(out, "skip:") {
		t.Logf("uncontended path did not run:\n%s", out)
	}
	user32 := syscall.NewLazyDLL("user32.dll")
	open := user32.NewProc("OpenClipboard")
	close := user32.NewProc("CloseClipboard")
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	ok, _, err := open.Call(0)
	if ok == 0 {
		if err == syscall.ERROR_ACCESS_DENIED {
			t.Skip("could not acquire the clipboard to hold it open")
		}
		t.Fatalf("OpenClipboard: %v", err)
	}
	defer func() {
		if ok, _, err := close.Call(); ok == 0 {
			t.Errorf("CloseClipboard: %v", err)
		}
	}()
	out, status = mkCmd(t, root, "", args...)
	if status != 0 || !strings.Contains(out, "skip: Windows clipboard is open in another thread") {
		t.Fatalf("held clipboard block (exit %d):\n%s", status, out)
	}
}
