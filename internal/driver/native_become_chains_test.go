// Why: the native backend lowers `become` itself, as a jump that replaces
// the frame, so a program whose tail calls it emits must behave as LLVM's
// build of the program does in every way the program can observe: chains
// of 10,000,000 steps in constant stack, arguments in registers and on the
// stack, aggregates passed on by pointer, results in memory, fn values,
// becomes that cross into LLVM's code and back, the stack alignment and
// callee-saved registers the callers rely on, calls into std, and panics
// with their backtraces.
//
// What: TestNativeBackendBecome, with nbWant and nbPacks.
//
// How: testdata/nativebecome is built for x86_64-windows (its keep.Keep
// calls with Win64's convention) by LLVM and with --backend=native, both
// dev. The native build must emit every pack of chains and app itself and
// leave probe's and keep's, which hold inline asm, to LLVM. Each build runs
// each mode of Main; the native run's status, stdout and stderr must be
// LLVM's, and both must be nbWant.

package driver

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"mk/internal/types"
)

// nbWant is, per mode of testdata/nativebecome's Main, the run's status,
// stdout and stderr. In "ok", count is the sum of n % 7 over 1..10,000,000
// and keep twice that over 1..1,000,000; carry is 1 + 40, 2 + 50 +
// 10,000,000 and 3 - 20,000,000; tick is 5, plus the 1,001 frames' adds,
// plus 6 * 7; gcd is 2310; the stack pointers Count and
// Ping saw never moved (else they print -1), Even saw no misaligned frame
// (the last three digits), and keep's callee-saved registers came back
// unchanged (0). The panics report Leaf's line and the frames that are
// left: becomes leave none.
var nbWant = []string{
	"ok: status 0\nstdout:\ncount 29999997\neven 5000000000\nping 380537\nmany 2663832229\ncarry 41 10000052 -19999997\ntick 1048\ngcd 2310\n" +
		"talk 10000000 0\ntalk 7500000 2500000\ntalk 5000000 4999999\ntalk 2500000 7500000\ntalk 0 10000000\ntalk 10000000\nkeep 5999996 0\n\nstderr:\n",
	"panic: status 101\nstdout:\n\nstderr:\npanic: bounds at chains/chains.mk:186:12\nbacktrace:\n  Leaf (chains/chains.mk)\n  Main (app/main.mk)\n",
	"cross: status 101\nstdout:\n\nstderr:\npanic: bounds at chains/chains.mk:186:12\nbacktrace:\n  Leaf (chains/chains.mk)\n  Through (keep/keep.mk)\n  Main (app/main.mk)\n",
}

// TestNativeBackendBecome: testdata/nativebecome's runs from the native
// build are LLVM's, and both are nbWant.
func TestNativeBackendBecome(t *testing.T) {
	t.Parallel()
	tools := needTools(t)
	if HostTarget().OS != types.OSWindows {
		t.Skip("testdata/nativebecome's keep.Keep calls with Win64's convention")
	}
	root := filepath.Join(t.TempDir(), "nativebecome")
	copyDirAll(t, filepath.Join("testdata", "nativebecome"), root)
	modes := []string{"ok", "panic", "cross"}
	got := map[BackendMode][]string{}
	for _, be := range []BackendMode{BackendLLVM, BackendNative} {
		out := filepath.Join(t.TempDir(), "nativebecome"+exeSuffix(types.X86_64Windows))
		exe, target, events := bsBuild(t, Config{Root: root, Target: types.X86_64Windows, Tools: tools, NoCache: true, Backend: be}, out)
		if be == BackendNative {
			nbPacks(t, events)
		}
		for _, m := range modes {
			o, e, code := runExe(t, target, exe, "", m)
			got[be] = append(got[be], fmt.Sprintf("%s: status %d\nstdout:\n%s\nstderr:\n%s", m, code, o, strings.ReplaceAll(e, "\r", "")))
		}
	}
	for i := range modes {
		l, n := got[BackendLLVM][i], got[BackendNative][i]
		if n != l {
			t.Errorf("native\n%s\nLLVM\n%s", n, l)
		}
		if l != nbWant[i] {
			t.Errorf("LLVM\n%s\nwant\n%s", l, nbWant[i])
		}
	}
}

// nbPacks fails t unless the native build emitted every pack of chains and
// app natively and left every pack of probe and keep to LLVM for their
// inline asm, with a pack of each module.
func nbPacks(t *testing.T, events []PackEvent) {
	t.Helper()
	want := map[string]string{"chains": "", "app": "", "probe": "inline asm", "keep": "inline asm"}
	seen := map[string]int{}
	for _, ev := range events {
		mod, _, _ := strings.Cut(ev.First, ".")
		reason, ok := want[mod]
		if !ok {
			continue
		}
		seen[mod]++
		if ev.Native != (reason == "") || ev.FallbackReason != reason {
			t.Errorf("pack %s (first %s): native %v, fallback %q; want fallback %q", ev.Name, ev.First, ev.Native, ev.FallbackReason, reason)
		}
	}
	for mod := range want {
		if seen[mod] == 0 {
			t.Errorf("no pack of module %s in the native build", mod)
		}
	}
}
