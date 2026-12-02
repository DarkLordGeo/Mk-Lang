// Why: the epoll and kqueue reapers peek at a descriptor's both-direction
// wait list without its lock while other threads edit the list under it;
// a plain access on either side is a data race.
// What: TestSysPoll_ListWordsAtomic, a text check on any host, and
// TestSysPoll_LinuxReadyBoth, std/runtime/tests_ready_both.mk's blocks on
// x86_64-linux under io_uring and epoll.
// How: the text check wants every list word of poll_epoll.mk, poll.mk and
// poll_ops.mk reached through ListGet and ListPut (atomic words), never
// Get64 or Put64; the blocks run through wsl.exe only with MK_LINUX=1,
// under tools/wsl-lock.ps1, go test -p 1.

package std

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// plainListWord is a plain read or write of a descriptor record's wait
// list word: at a list offset variable or a DHead constant.
var plainListWord = regexp.MustCompile(`\b(Get64|Put64)\(d, (off|headoff|DHead\w*)\b`)

func TestSysPoll_ListWordsAtomic(t *testing.T) {
	t.Parallel()
	for _, f := range []string{"sys/linux/poll_epoll.mk", "sys/macos/poll.mk", "sys/macos/poll_ops.mk"} {
		for i, line := range strings.Split(readText(t, f), "\n") {
			code := strings.TrimSpace(line)
			if strings.HasPrefix(code, "//") {
				continue
			}
			if plainListWord.MatchString(code) {
				t.Errorf("std/%s:%d reads or writes a wait list word plainly: %s", f, i+1, code)
			}
		}
	}
	for _, f := range []string{"sys/linux/poll_epoll.mk", "sys/macos/poll_ops.mk"} {
		src := readText(t, f)
		for _, want := range []string{"ListWord(d: *u8, off: int): *raw.Atomic[u64]", ".LoadOrd(0)", ".StoreOrd(v, 0)"} {
			if !strings.Contains(src, want) {
				t.Errorf("std/%s lacks %q", f, want)
			}
		}
	}
}

func TestSysPoll_LinuxReadyBoth(t *testing.T) {
	stdioNeedWSL(t)
	root, stdDir := missStd(t)
	t.Setenv("WSLENV", "MK_CARRIERS/u:MK_IO/u")
	for _, c := range []struct {
		release  bool
		carriers int
		io       string
	}{{false, 8, ""}, {false, 8, "epoll"}, {true, 16, "epoll"}, {true, 1, "epoll"}, {true, 16, ""}} {
		t.Setenv("MK_CARRIERS", fmt.Sprint(c.carriers))
		t.Setenv("MK_IO", c.io)
		args := []string{"test", "--std=std.runtime", "--target", "x86_64-linux", "-run", "Runtime Ready both directions"}
		if c.release {
			args = append(args, "-release")
		}
		out, status := mkCmd(t, root, stdDir, args...)
		if strings.Contains(out, "no usable LLVM") {
			t.Skipf("needs the LLVM toolchain: %s", out)
		}
		if status != 0 || !strings.Contains(out, "\n2 passed, 0 failed") {
			t.Errorf("mk %s, MK_CARRIERS=%d, MK_IO=%q: status %d\n%s", strings.Join(args, " "), c.carriers, c.io, status, out)
		}
	}
}
