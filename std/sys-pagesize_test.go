// Why: Linux kernels run with 4, 16 or 64 KiB pages, and a mapping, guard
// page or stack layout computed with a fixed 4 KiB page fails (an
// unaligned MAP_FIXED, a guard that guards nothing) on the larger ones.
// What: TestSysPage_NoFixedPage, a text check of std/sys/linux on any host,
// and TestSysPage_LinuxBlocks, std/sys/linux/tests_pagesize.mk's blocks on
// x86_64-linux.
// How: the text check finds no 4 KiB literal in the files that lay out
// pages and checks PageSize reads the kernel's AT_PAGESZ; the blocks run
// through wsl.exe in dev and release, only with MK_LINUX=1, under
// tools/wsl-lock.ps1, go test -p 1.

package std

import (
	"regexp"
	"strings"
	"testing"
)

// pageLiteral is a 4 KiB page written as a number: the size, its mask, or
// two pages.
var pageLiteral = regexp.MustCompile(`\b(4095|4096|8192)\b`)

func TestSysPage_NoFixedPage(t *testing.T) {
	t.Parallel()
	for _, f := range []string{"mem.mk", "thread.mk", "join.mk", "pthread.mk"} {
		for i, line := range strings.Split(readText(t, "sys/linux/"+f), "\n") {
			code := strings.TrimSpace(line)
			if strings.HasPrefix(code, "//") {
				continue
			}
			if pageLiteral.MatchString(code) {
				t.Errorf("std/sys/linux/%s:%d lays out pages with a fixed 4 KiB page: %s", f, i+1, code)
			}
		}
	}
	sys := readText(t, "sys/linux/sys.mk")
	if regexp.MustCompile(`export PageSize\(\): int \{\s*return \d+\s*\}`).MatchString(sys) {
		t.Error("std/sys/linux/sys.mk: PageSize returns a constant, not the kernel's AT_PAGESZ")
	}
	for _, want := range []string{"/proc/self/auxv", "const AtPagesz: u64 = 6", "PageProbe()"} {
		if !strings.Contains(sys, want) {
			t.Errorf("std/sys/linux/sys.mk lacks %q: PageSize must read AT_PAGESZ, with the mprotect probe as fallback", want)
		}
	}
	if strings.Contains(readText(t, "sys/linux/proc.mk"), "(n + 4095) / 4096 * 4096") {
		t.Error("std/sys/linux/proc.mk: PageRound rounds to 4 KiB, not to PageSize")
	}
}

func TestSysPage_LinuxBlocks(t *testing.T) {
	stdioNeedWSL(t)
	root, stdDir := missStd(t)
	for _, release := range []bool{false, true} {
		args := []string{"test", "--std=std.sys", "--target", "x86_64-linux", "-run", "PageSize"}
		if release {
			args = append(args, "-release")
		}
		out, status := mkCmd(t, root, stdDir, args...)
		if strings.Contains(out, "no usable LLVM") {
			t.Skipf("needs the LLVM toolchain: %s", out)
		}
		if status != 0 || !strings.Contains(out, "\n5 passed, 0 failed") {
			t.Errorf("mk %s: status %d, want 5 passed\n%s", strings.Join(args, " "), status, out)
		}
	}
}
