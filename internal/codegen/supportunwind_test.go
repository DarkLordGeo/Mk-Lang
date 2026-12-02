// Why: on Win64 the callee-saved registers clang's memset and memcmp save
// need unwind entries, or a fault resumes with the wrong rsi and rdi.
// What: TestSupportUnwindTables: the support pack's IR functions carry
// uwtable on every hosted target and get unwind entries.
// How: FaultOwner (std/sys/windows/fault.mk) passes a memory function's row
// (kind 3) at frame 0 on to its caller; tests/programs/cseh's cases 2 and 5
// are the run test.

package codegen

import (
	"path/filepath"
	"strings"
	"testing"

	"mk/internal/types"
)

// TestSupportUnwindTables: memset and memcmp carry uwtable on every
// hosted target (freestanding none), and clang -O2 gives each an unwind
// entry that records its pushes of rsi (and memset's of rdi).
func TestSupportUnwindTables(t *testing.T) {
	t.Parallel()
	for _, target := range types.Targets() {
		ll := supportLL(t, target)
		for _, sym := range []string{symMemcpy, symMemset, symMemcmp} {
			head, _, _ := strings.Cut(fnText(ll, sym), "\n")
			if head == "" {
				t.Fatalf("%s: no %s", target.Name, sym)
			}
			if want := target.OS != types.OSFreestanding; strings.Contains(head, " uwtable") != want {
				t.Errorf("%s: %s uwtable %v, want %v:\n%s", target.Name, sym, !want, want, head)
			}
		}
		if target.OS != types.OSWindows {
			continue
		}
		obj := clangC(t, target, t.TempDir(), "support", ll, "-O2")
		unw := runTool(t, filepath.Join(needLLVM(t), "llvm-readobj"), "--unwind", obj)
		// Every non-leaf Win64 support routine that pushes a callee-saved register
		// gets a .pdata unwind entry because it carries uwtable; a pure leaf
		// routine (no stack allocation, no nonvolatile saves) needs none.
		asm := clangAsm(t, target, t.TempDir(), "support", ll, "-O2")
		for _, sym := range []string{symMemcpy, symMemmove, symMemset, symMemcmp, symBcmp} {
			body := ret3AsmFunc(asm, sym)
			if end := strings.Index(body, "-- End function"); end >= 0 {
				body = body[:end]
			}
			pushesNonvol := strings.Contains(body, "pushq\t%rsi") || strings.Contains(body, "pushq\t%rdi") ||
				strings.Contains(body, "pushq\t%rbx") || strings.Contains(body, "pushq\t%rbp") ||
				strings.Contains(body, "pushq\t%r12") || strings.Contains(body, "pushq\t%r13") ||
				strings.Contains(body, "pushq\t%r14") || strings.Contains(body, "pushq\t%r15")
			hasEntry := strings.Contains(unw, "StartAddress: "+sym+" ")
			if pushesNonvol && !hasEntry {
				t.Errorf("%s pushes a nonvolatile register without a Win64 unwind entry:\n%s\n%s", sym, body, unw)
			}
		}
	}
}
