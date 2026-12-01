// Why: end-to-end compilation and execution must verify that polymorphic body
// sharing emits fewer LLVM function definitions in non-debug builds, preserves
// TypeKey and `if T is` specialization semantics, and disables sharing under --debug.
//
// What: TestPolyE2E_NonDebugSharesAndDebugSplits.
//
// How: builds the same Mk program with Debug=false and Debug=true while
// recording emitted IR via TestHooks.OnLL, counts per-item LLVM function
// definitions, and runs the resulting executables.

package driver

import (
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"mk/internal/types"
)

func countDefinesContaining(lls []string, needle string) int {
	n := 0
	for _, ll := range lls {
		for _, line := range strings.Split(ll, "\n") {
			if strings.HasPrefix(line, "define ") && strings.Contains(line, needle) {
				n++
			}
		}
	}
	return n
}

func TestPolyE2E_NonDebugSharesAndDebugSplits(t *testing.T) {
	tools := needTools(t)
	src := `import std.dyn.erased

Phantom[T](x: int): int {
    return x + 7
}

KeepRef[T](p: &T): &T {
    return p
}

TypeID[T](): u64 {
    return erased.Key[T]()
}

MatchType[T](): int {
    if T is int {
        return 11
    }
    return 22
}

export Main(sys: &System): int {
    _ = sys
    a := Phantom[i8](1) + Phantom[i64](2) + Phantom[bool](3)
    x: i32 = 5
    y: u64 = 9
    z: bool = true
    px := KeepRef[i32](&x)
    py := KeepRef[u64](&y)
    pz := KeepRef[bool](&z)
    k1 := TypeID[i32]()
    k2 := TypeID[u64]()
    m1 := MatchType[int]()
    m2 := MatchType[bool]()
    if k1 == k2 || m1 != 11 || m2 != 22 || *px != 5 || *py != 9 || !*pz {
        return 1
    }
    return a - 27
}
`
	root := writeTree(t, map[string]string{
		"pkg.mk":  manifest(map[string]string{"bins": `[pkg.Bin(name: "app", root: ".", link_script: "", cpu: "", subsystem: "console")]`}),
		"main.mk": src,
	})

	runMode := func(debug bool, outExe string) []string {
		var mu sync.Mutex
		var lls []string
		cfg := Config{
			Root:         root,
			Target:       types.X86_64Windows,
			Profile:      types.Dev,
			Debug:        debug,
			Tools:        tools,
			CacheDir:     t.TempDir(),
			ReleaseFront: true,
			TestHooks: TestHooks{
				OnLL: func(_, ll string) {
					mu.Lock()
					lls = append(lls, ll)
					mu.Unlock()
				},
			},
		}
		s, err := NewSession(cfg)
		if err != nil {
			t.Fatal(err)
		}
		res, paths, berr := s.Build(outExe)
		if berr != nil {
			t.Fatalf("debug=%v Build err: %v\n%s", debug, berr, res.Report.Text(res.Sources))
		}
		clean(t, res)
		if len(paths) != 1 {
			t.Fatalf("debug=%v Build returned %d paths, want 1 (%v)", debug, len(paths), paths)
		}
		if err := exec.Command(paths[0]).Run(); err != nil {
			t.Fatalf("debug=%v executable failed: %v", debug, err)
		}
		return lls
	}

	nonDbgLL := runMode(false, filepath.Join(t.TempDir(), "app-nodbg.exe"))
	if got := countDefinesContaining(nonDbgLL, "Phantom"); got != 1 {
		t.Errorf("non-debug emitted %d Phantom definitions, want 1", got)
	}
	if got := countDefinesContaining(nonDbgLL, "KeepRef"); got != 1 {
		t.Errorf("non-debug emitted %d KeepRef definitions, want 1", got)
	}
	if got := countDefinesContaining(nonDbgLL, "TypeID"); got != 2 {
		t.Errorf("non-debug emitted %d TypeID definitions, want 2", got)
	}
	if got := countDefinesContaining(nonDbgLL, "MatchType"); got != 2 {
		t.Errorf("non-debug emitted %d MatchType definitions, want 2", got)
	}

	dbgLL := runMode(true, filepath.Join(t.TempDir(), "app-dbg.exe"))
	if got := countDefinesContaining(dbgLL, "Phantom"); got != 3 {
		t.Errorf("--debug emitted %d Phantom definitions, want 3", got)
	}
	if got := countDefinesContaining(dbgLL, "KeepRef"); got != 3 {
		t.Errorf("--debug emitted %d KeepRef definitions, want 3", got)
	}
}
