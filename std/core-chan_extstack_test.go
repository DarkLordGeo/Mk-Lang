// Why: a task on an external stack that takes a channel's lock without an
// Io must park as a task does; spinning there never ends at one carrier.
// What: TestCoreChan_ExtStackBlocks and TestCoreChan_LinuxExtStackBlocks,
// std/runtime/tests_chan_extstack.mk's blocks on each backend.
// How: mk test --std=std.runtime over the blocks with a short timeout, so a
// spin that never ends fails instead of hanging: on this host in dev,
// release and the native backend at 1 and 8 carriers; on x86_64-linux in
// dev and release, under io_uring and epoll, only with MK_LINUX=1, under
// tools/wsl-lock.ps1, go test -p 1.

package std

import (
	"fmt"
	"strings"
	"testing"
)

const chanExtStackRun = "Chan lock taken "

// chanExtStackWant is the count line of a run of the five blocks.
const chanExtStackWant = "\n5 passed, 0 failed"

func TestCoreChan_ExtStackBlocks(t *testing.T) {
	root, stdDir := missStd(t)
	for _, flags := range [][]string{nil, {"-release"}, {"--backend=native"}} {
		for _, n := range []int{1, 8} {
			t.Run(fmt.Sprintf("%s/carriers=%d", strings.Join(flags, ""), n), func(t *testing.T) {
				t.Setenv("MK_CARRIERS", fmt.Sprint(n))
				args := append([]string{"test", "--std=std.runtime", "-run", chanExtStackRun, "-timeout", "120s"}, flags...)
				out, status := mkCmd(t, root, stdDir, args...)
				if strings.Contains(out, "no usable LLVM") {
					t.Skipf("needs the LLVM toolchain: %s", out)
				}
				if status != 0 || !strings.Contains(out, chanExtStackWant) {
					t.Errorf("mk %s: status %d, want 5 passed\n%s", strings.Join(args, " "), status, out)
				}
			})
		}
	}
}

func TestCoreChan_LinuxExtStackBlocks(t *testing.T) {
	stdioNeedWSL(t)
	root, stdDir := missStd(t)
	t.Setenv("WSLENV", "MK_CARRIERS/u:MK_IO/u")
	for _, c := range []struct {
		release  bool
		carriers int
		io       string
	}{{false, 1, ""}, {true, 1, ""}, {true, 1, "epoll"}, {true, 8, ""}} {
		t.Setenv("MK_CARRIERS", fmt.Sprint(c.carriers))
		t.Setenv("MK_IO", c.io)
		args := []string{"test", "--std=std.runtime", "--target", "x86_64-linux", "-run", chanExtStackRun, "-timeout", "120s"}
		if c.release {
			args = append(args, "-release")
		}
		out, status := mkCmd(t, root, stdDir, args...)
		if strings.Contains(out, "no usable LLVM") {
			t.Skipf("needs the LLVM toolchain: %s", out)
		}
		if status != 0 || !strings.Contains(out, chanExtStackWant) {
			t.Errorf("mk %s, MK_CARRIERS=%d, MK_IO=%q: status %d\n%s", strings.Join(args, " "), c.carriers, c.io, status, out)
		}
	}
}
