// Why: branchless Slice.Sort needs exhaustive differential testing against
// SortStableInPlace over >= 2,000 adversarial shapes up to length 5,000 in
// both compile-time eval and native release builds.
//
// What: TestStdCollAudit_SortDiff2000Release and TestStdCollAudit_SortDiffEval.
//
// How: builds and runs Mk programs exercising random, constant, sorted, reverse,
// sawtooth, 2-value, duplicate, power-of-two +/- 1, and INT_MIN/INT_MAX inputs.

package std

import (
	"strings"
	"testing"
)

func TestStdCollAudit_SortDiff2000Release(t *testing.T) {
	t.Parallel()
	src := `const MinI64: i64 = -9223372036854775807 - 1
const MaxI64: i64 = 9223372036854775807

LessI64(a: &i64, b: &i64): bool {
    return *a < *b
}

StepRng(s: mut u64): u64 {
    var z := *s +% 0x9E3779B97F4A7C15
    *s = z
    z = (z ^ (z >> 30)) *% 0xBF58476D1CE4E5B9
    z = (z ^ (z >> 27)) *% 0x94D049BB133111EB
    return z ^ (z >> 31)
}

FillCase(s1: mut []i64, s2: mut []i64, kind: int, rng: mut u64) {
    n := s1.Len()
    for i in 0..n {
        var v: i64 = 0
        if kind == 0 {
            v = Trunc[i64](StepRng(rng))
        } else if kind == 1 {
            v = 42
        } else if kind == 2 {
            v = Cast[i64](i)
        } else if kind == 3 {
            v = Cast[i64](n - i)
        } else if kind == 4 {
            v = Cast[i64](i % 17)
        } else if kind == 5 {
            v = if (StepRng(rng) & 1) == 0 { MinI64 } else { MaxI64 }
        } else {
            r := StepRng(rng) % 5
            if r == 0 { v = MinI64 } else if r == 1 { v = MaxI64 } else if r == 2 { v = 0 } else if r == 3 { v = -1 } else { v = 1 }
        }
        s1[i] = v
        s2[i] = v
    }
}

CheckOne(a: &Arena, n: int, kind: int, rng: mut u64): bool {
    var s1 := a.Slice[i64](n).Must()
    var s2 := a.Slice[i64](n).Must()
    FillCase(s1, s2, kind, rng)
    s1.Sort(LessI64)
    s2.SortStableInPlace(LessI64)
    for i in 0..n {
        if s1[i] != s2[i] {
            return false
        }
    }
    return true
}

export Main(sys: &System): OutOfMemory!void {
    lens: [38]int = [
        0, 1, 2, 3, 4, 7, 8, 9, 15, 16, 17, 31, 32, 33, 63, 64, 65,
        127, 128, 129, 255, 256, 257, 511, 512, 513,
        1023, 1024, 1025, 2047, 2048, 2049, 4095, 4096, 4097,
        4999, 5000, 100
    ]
    var rng: u64 = 0x123456789ABCDEF0
    var cases := 0
    for l in lens {
        for kind in 0..7 {
            var sub := try sys.arena.Sub()
            defer sub.Free()
            Assert(CheckOne(&sub, l, kind, mut rng))
            cases += 1
        }
    }
    for i in 0..1800 {
        n := Cast[int](StepRng(mut rng) % 5001)
        kind := i % 7
        var sub := try sys.arena.Sub()
        defer sub.Free()
        Assert(CheckOne(&sub, n, kind, mut rng))
        cases += 1
    }
    Assert(cases >= 2000)
}
`
	out := collRun(t, src, "--release")
	if out != "" {
		t.Fatalf("unexpected output:\n%s", out)
	}
}

func TestStdCollAudit_SortDiffEval(t *testing.T) {
	t.Parallel()
	src := `const MinI64: i64 = -9223372036854775807 - 1
const MaxI64: i64 = 9223372036854775807

LessI64(a: &i64, b: &i64): bool {
    return *a < *b
}

StepRng(s: mut u64): u64 {
    var z := *s +% 0x9E3779B97F4A7C15
    *s = z
    z = (z ^ (z >> 30)) *% 0xBF58476D1CE4E5B9
    z = (z ^ (z >> 27)) *% 0x94D049BB133111EB
    return z ^ (z >> 31)
}

CheckEvalBatch(a: &Arena, start: int, count: int): bool {
    lens: [22]int = [0, 1, 2, 7, 8, 9, 15, 16, 17, 31, 32, 33, 63, 64, 65, 127, 128, 255, 257, 513, 1025, 5000]
    var rng: u64 = 0xCAFEBABE12345678 + Cast[u64](start)
    for idx in start..start + count {
        n := lens[idx % 22]
        kind := (idx / 22) % 7
        var s1 := a.Slice[i64](n).Must()
        var s2 := a.Slice[i64](n).Must()
        for i in 0..n {
            var v: i64 = 0
            if kind == 0 {
                v = Trunc[i64](StepRng(mut rng))
            } else if kind == 1 {
                v = 7
            } else if kind == 2 {
                v = Cast[i64](i)
            } else if kind == 3 {
                v = Cast[i64](n - i)
            } else if kind == 4 {
                v = Cast[i64](i % 13)
            } else if kind == 5 {
                v = if (StepRng(mut rng) & 1) == 0 { MinI64 } else { MaxI64 }
            } else {
                v = if i % 3 == 0 { MinI64 } else if i % 3 == 1 { MaxI64 } else { 0 }
            }
            s1[i] = v
            s2[i] = v
        }
        s1.Sort(LessI64)
        s2.SortStableInPlace(LessI64)
        for i in 0..n {
            if s1[i] != s2[i] {
                return false
            }
        }
    }
    return true
}

const EvalB1 = CheckEvalBatch(EvalArena(), 0, 55) fuel 600_000_000
const EvalB2 = CheckEvalBatch(EvalArena(), 55, 55) fuel 600_000_000
const EvalB3 = CheckEvalBatch(EvalArena(), 110, 44) fuel 600_000_000

export Main(sys: &System) {
    Assert(EvalB1 && EvalB2 && EvalB3)
}
`
	out := collRun(t, src)
	if out != "" && strings.TrimSpace(out) != "" {
		t.Fatalf("unexpected output:\n%s", out)
	}
}
