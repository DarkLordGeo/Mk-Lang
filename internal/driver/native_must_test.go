// Why: Must on an error panics with the error's name, which the runtime
// prints from the error code its panic hook receives. The native backend
// must hand the hook that code as LLVM's build does, so the process ends
// with the same report and status 101, never with a fault or a report
// that names no error.
//
// What: TestNativeMustPanic.
//
// How: mustProgram's argument picks a run that ends normally or one whose
// Must meets an error: a one-error set with a payload, a member of a
// three-error set whose value is wider than a str, a payload-free member,
// and an E!T value stored in a local. The program is built for the host
// (and for x86_64-linux under MK_LINUX=1) with each backend, in dev and in
// release (where the native backend hands every pack to LLVM); in each
// profile the native build's status, stdout and stderr must equal LLVM's,
// and every build must give mustWant's status, stdout and panic line.

package driver

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mk/internal/toolchain"
	"mk/internal/types"
)

const mustProgram = `error Odd(v: int)
error Big(v: int, limit: int)
error Neg

type CalcError = Odd | Big | Neg

Half(x: int): Odd!int {
    if x % 2 != 0 {
        fail Odd(v: x)
    }
    return x / 2
}

Check(x: int, limit: int): CalcError!int {
    if x < 0 {
        fail Neg
    }
    if x > limit {
        fail Big(v: x, limit: limit)
    }
    return x * 3
}

export Main(sys: &System): WriteError!void {
    mode := sys.args[1]
    var x := 4
    var limit := 100
    var y := 10
    if mode == "odd" {
        x = 5
    }
    if mode == "big" {
        limit = 1
    }
    if mode == "neg" {
        x = -2
    }
    if mode == "stored" {
        y = 1000
    }
    a := Half(x).Must()
    b := Check(x, limit).Must()
    var r: CalcError!int = Check(y, limit)
    c := r.Must()
    try sys.Print("{a} {b} {c}\n", (a, b, c))
}
`

// mustWant is, per argument of mustProgram, the status, stdout and first
// line of stderr every build must give.
var mustWant = []struct {
	mode   string
	status int
	stdout string
	panic  string
}{
	{"ok", 0, "2 12 30\n", ""},
	{"odd", 101, "", "panic: must: main.Odd at main.mk:41:10"},
	{"big", 101, "", "panic: must: main.Big at main.mk:42:10"},
	{"neg", 101, "", "panic: must: main.Neg at main.mk:42:10"},
	{"stored", 101, "", "panic: must: main.Big at main.mk:44:10"},
}

// TestNativeMustPanic: every Must that meets an error reports the error's
// name at the Must's position with status 101 from the native build, as
// from LLVM's, in dev and in release.
func TestNativeMustPanic(t *testing.T) {
	tools := needTools(t)
	src := filepath.Join(t.TempDir(), "main.mk")
	if err := os.WriteFile(src, []byte(mustProgram), 0o644); err != nil {
		t.Fatal(err)
	}
	targets := []types.Target{HostTarget()}
	if HostTarget().OS == types.OSWindows {
		targets = append(targets, types.X86_64Linux)
	}
	for _, target := range targets {
		t.Run(target.Name, func(t *testing.T) {
			if target.OS != HostTarget().OS && !linuxRun() {
				t.Skip(linuxOff)
			}
			for _, p := range []struct {
				name    string
				profile types.Profile
			}{{"dev", types.Dev}, {"release", types.Release}} {
				t.Run(p.name, func(t *testing.T) {
					mustRuns(t, tools, src, target, p.profile)
				})
			}
		})
	}
}

// mustRuns builds src for target and profile with each backend, the native
// build first so no pack of package main comes from LLVM's objects in the
// shared cache, and compares every run with LLVM's and with mustWant.
func mustRuns(t *testing.T, tools *toolchain.Tools, src string, target types.Target, profile types.Profile) {
	t.Helper()
	cache := t.TempDir()
	got := map[BackendMode][]string{}
	names := map[BackendMode]string{BackendNative: "native", BackendLLVM: "LLVM"}
	for _, be := range []BackendMode{BackendNative, BackendLLVM} {
		out := filepath.Join(t.TempDir(), "main"+exeSuffix(target))
		exe, _, events := bsBuild(t, Config{Root: src, Target: target, Profile: profile, Tools: tools, CacheDir: cache, Backend: be}, out)
		if be == BackendNative && profile == types.Dev {
			bsMainNative(t, events)
		}
		for _, w := range mustWant {
			o, e, code := runExe(t, target, exe, "", w.mode)
			e = strings.ReplaceAll(e, "\r", "")
			got[be] = append(got[be], fmt.Sprintf("%s: status %d\nstdout:\n%s\nstderr:\n%s", w.mode, code, o, e))
			first, _, _ := strings.Cut(e, "\n")
			if code != w.status || o != w.stdout || first != w.panic {
				t.Errorf("%s build, %s: status %d, stdout %q, stderr %q; want status %d, stdout %q and the panic line %q",
					names[be], w.mode, code, o, e, w.status, w.stdout, w.panic)
			}
		}
	}
	for i, w := range mustWant {
		if l, n := got[BackendLLVM][i], got[BackendNative][i]; l != n {
			t.Errorf("mode %s: native\n%s\nLLVM\n%s", w.mode, n, l)
		}
	}
}
