// Why: gen dyn.OfShared(I) must safely share &T values across concurrent
// structured-concurrency tasks and reject mut self methods with E0903.
//
// What: TestStdDynAudit_SharedScopeMultiTask and TestStdDynAudit_SharedMutSelfE0903.
//
// How: runs a multi-task io.Scope workload dispatching through IDynShared over
// atomic-backed and immutable &T values, plus checks E0903 rejection.

package std

import (
	"strings"
	"testing"
)

func TestStdDynAudit_SharedScopeMultiTask(t *testing.T) {
	t.Parallel()
	src := `import std.atomic
import std.dyn

interface Worker {
    Measure(&self, io: Io, step: int): i64
}

gen dyn.OfShared(Worker)

struct FixedVal {
    weight: i64
}

impl Worker for FixedVal {
    Measure(&self, io: Io, step: int): i64 {
        io.Yield() else {}
        return self.weight * Cast[i64](step)
    }
}

struct SharedAcc {
    total: atomic.Atomic[i64]
}

impl Worker for SharedAcc {
    Measure(&self, io: Io, step: int): i64 {
        io.Yield() else {}
        return self.total.FetchAdd(Cast[i64](step), atomic.AcqRel)
    }
}

RunWorker(w: WorkerDynShared, io: Io, start: int, out: &atomic.Atomic[i64]) {
    var sum: i64 = 0
    for i in 0..50 {
        step := if start == 0 { 1 } else { start + i }
        sum += w.Measure(io, step)
    }
    _ = out.FetchAdd(sum, atomic.AcqRel)
}

export Main(sys: &System): WriteError!void {
    fv := FixedVal(weight: 3)
    sa := SharedAcc(total: atomic.Atomic[i64].New(0))
    d1 := WorkerDynShared.Of(&fv)
    d2 := WorkerDynShared.Of(&sa)
    total := atomic.Atomic[i64].New(0)
    scope s := sys.io.Scope() {
        for task in 0..4 {
            s.go RunWorker(d1, sys.io, task * 10 + 1, &total)
            s.go RunWorker(d2, sys.io, 0, &total)
        }
    }
    acc := sa.total.Load(atomic.Acquire)
    var want_fv: i64 = 0
    for task in 0..4 {
        for i in 0..50 {
            want_fv += 3 * Cast[i64](task * 10 + 1 + i)
        }
    }
    // 200 calls to SharedAcc.Measure return 0+1+...+199 = 19900; final total == 200
    Assert(acc == 200)
    Assert(total.Load(atomic.Acquire) == want_fv + 19900)
    var out := sys.Stdout()
    try Print(mut out, "ok {acc}\n", (acc))
}
`
	for _, flags := range [][]string{nil, {"--release"}} {
		name := "dev"
		if flags != nil {
			name = "release"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dynRun(t, src, 0, "ok 200\n", "", flags...)
		})
	}
}

func TestStdDynAudit_SharedMutSelfE0903(t *testing.T) {
	t.Parallel()
	src := `import std.dyn

interface BadShared {
    Touch(mut self, x: int): int
}

gen dyn.OfShared(BadShared)
`
	out, status := dynCheck(t, src)
	if status == 0 || !strings.Contains(out, "E0903") || !strings.Contains(out, "mut self") {
		t.Fatalf("expected E0903 for mut self in dyn.OfShared, status=%d\n%s", status, out)
	}
}
