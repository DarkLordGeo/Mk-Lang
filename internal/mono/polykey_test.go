// Why: two instances may share one compiled body only when every callee
// their bodies name is the same instance class; a callee keyed by const
// value arguments or by an inherited cpu feature set must be found by that
// full key, or instances that call different callees share a body and run
// the wrong code.
//
// What: TestPolyCalleeKeys, table-driven over source worlds: callees with
// const value parameters (literal and forwarded), callees reached from a
// cpu "avx2" caller, fn values, and positive controls where sharing is sound;
// TestPolyBodilessCalleeArgs for a bodiless generic callee.
//
// How: collects each world without Debug (so polymorphization runs) and
// compares, by instance name, which instances share a body.

package mono

import (
	"slices"
	"strings"
	"testing"

	"mk/internal/types"
)

// polyLeafSrc declares the callees the cases call: Pick tells &i32 from
// every other argument (an if-is test: never shareable itself), Same
// ignores its &V's pointee (shareable).
const polyLeafSrc = `Pick[U: Plain](x: U, const n: int): int {
    if U is &i32 {
        return n
    }
    return n + 100
}

PickK[U: Plain](x: U): int {
    if U is &i32 {
        return 1
    }
    return 2
}

Same[V](x: &V, const n: int): int {
    return n
}

SameK[V](x: &V): int {
    return 7
}
`

// shareRep is, per instance (by name), the List index of the body it runs:
// its own, or its ShareOf canonical's.
func shareRep(in *Instances) map[string]int {
	out := map[string]int{}
	for i := range in.List {
		inst := &in.List[i]
		rep := i
		if inst.ShareOf > 0 {
			rep = inst.ShareOf - 1
		}
		out[inst.Name] = rep
	}
	return out
}

// TestPolyCalleeKeys: per case, the instances listed in apart each run their
// own body (no two of them share), and those in together all run one body.
// Every instance named must exist.
func TestPolyCalleeKeys(t *testing.T) {
	for _, tc := range []struct {
		name     string
		src      string
		apart    []string
		together []string
	}{
		{
			// Pick[&i32, 5] and Pick[&i64, 5] return different values; the
			// callee key carries the const argument 5.
			name: "const value callee, literal argument",
			src: `Outer[T](x: &T): int {
    return Pick(x, 5)
}

Root(): int {
    a := i32(1)
    b := i64(2)
    return Outer(&a) + Outer(&b)
}
`,
			apart: []string{"m.Outer[i32]", "m.Outer[i64]"},
		},
		{
			// The const argument is the caller's own const parameter.
			name: "const value callee, forwarded const parameter",
			src: `Outer[T, const N: int](x: &T): int {
    return Pick(x, N)
}

Root(): int {
    a := i32(1)
    b := i64(2)
    return Outer[i32, 3](&a) + Outer[i64, 3](&b) + Outer[i32, 4](&a)
}
`,
			apart: []string{"m.Outer[i32, 3]", "m.Outer[i64, 3]", "m.Outer[i32, 4]"},
		},
		{
			// Two calls, one per const argument: the second differs.
			name: "const value callee, two calls",
			src: `Outer[T](x: &T): int {
    return Pick(x, 5) + Pick(x, 6)
}

Root(): int {
    a := i32(1)
    b := i64(2)
    c := bool(true)
    return Outer(&a) + Outer(&b) + Outer(&c)
}
`,
			apart: []string{"m.Outer[i32]", "m.Outer[i64]", "m.Outer[bool]"},
		},
		{
			// Same[i32, 5] and Same[i64, 5] share, so their callers may too.
			name: "const value callee, shareable",
			src: `Outer[T](x: &T): int {
    return Same(x, 5)
}

Root(): int {
    a := i32(1)
    b := i64(2)
    return Outer(&a) + Outer(&b)
}
`,
			together: []string{"m.Outer[i32]", "m.Outer[i64]"},
		},
		{
			// From an avx2 caller, PickK's instances carry the inherited set
			// in their key; the baseline instances of Outer stay apart too.
			name: "cpu callee",
			src: `Outer[T](x: &T): int {
    return PickK(x)
}

Fast(): int cpu "avx2" {
    a := i32(1)
    b := i64(2)
    return Outer(&a) + Outer(&b)
}

Base(): int {
    a := i32(1)
    b := i64(2)
    return Outer(&a) + Outer(&b)
}
`,
			apart: []string{"m.Outer[i32]", "m.Outer[i64]", "m.Outer[i32] @cpu(avx,avx2)", "m.Outer[i64] @cpu(avx,avx2)"},
		},
		{
			// The inherited set flows through two generic levels.
			name: "cpu callee, two levels",
			src: `Mid[T](x: &T): int {
    return PickK(x)
}

Outer[T](x: &T): int {
    return Mid(x)
}

Fast(): int cpu "avx2" {
    a := i32(1)
    b := i64(2)
    return Outer(&a) + Outer(&b)
}
`,
			apart: []string{"m.Mid[i32] @cpu(avx,avx2)", "m.Mid[i64] @cpu(avx,avx2)"},
		},
		{
			// Only an avx2 caller: no baseline PickK instance to find instead.
			name: "cpu callee, no baseline caller",
			src: `Outer[T](x: &T): int {
    return PickK(x)
}

Fast(): int cpu "avx2" {
    a := i32(1)
    b := i64(2)
    c := bool(true)
    return Outer(&a) + Outer(&b) + Outer(&c)
}
`,
			apart: []string{"m.Outer[i32] @cpu(avx,avx2)", "m.Outer[i64] @cpu(avx,avx2)", "m.Outer[bool] @cpu(avx,avx2)"},
		},
		{
			// A cpu callee with a const value parameter: both key parts.
			name: "cpu and const value callee",
			src: `Outer[T](x: &T): int {
    return Pick(x, 5)
}

Fast(): int cpu "avx2" {
    a := i32(1)
    b := i64(2)
    return Outer(&a) + Outer(&b)
}
`,
			apart: []string{"m.Outer[i32] @cpu(avx,avx2)", "m.Outer[i64] @cpu(avx,avx2)"},
		},
		{
			// SameK's avx2 instances share, so Outer's avx2 instances may;
			// never with the baseline ones.
			name: "cpu callee, shareable",
			src: `Outer[T](x: &T): int {
    return SameK(x)
}

Fast(): int cpu "avx2" {
    a := i32(1)
    b := i64(2)
    return Outer(&a) + Outer(&b)
}
`,
			together: []string{"m.Outer[i32] @cpu(avx,avx2)", "m.Outer[i64] @cpu(avx,avx2)"},
		},
		{
			// A fn value keeps the baseline instance even in an avx2 body.
			name: "fn value from a cpu caller",
			src: `Outer[T](x: &T): int {
    f := PickK[&T]
    return f(x)
}

Fast(): int cpu "avx2" {
    a := i32(1)
    b := i64(2)
    return Outer(&a) + Outer(&b)
}
`,
			apart: []string{"m.Outer[i32] @cpu(avx,avx2)", "m.Outer[i64] @cpu(avx,avx2)"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sw := newSrcWorld(t, polyLeafSrc+"\n"+tc.src)
			in, ds := sw.collect(t, Options{Target: types.X86_64Windows}, sw.limitRoots()...)
			if len(ds) != 0 {
				t.Fatalf("diagnostics: %v %s", ds[0].Code, ds[0].Message)
			}
			rep := shareRep(in)
			var names []string
			for n := range rep {
				names = append(names, n)
			}
			slices.Sort(names)
			all := strings.Join(names, ", ")
			bodies := map[int]string{}
			for _, n := range tc.apart {
				r, ok := rep[n]
				if !ok {
					t.Fatalf("no instance %s among %s", n, all)
				}
				if o, dup := bodies[r]; dup {
					t.Errorf("%s and %s share one body", o, n)
				}
				bodies[r] = n
			}
			for _, n := range tc.together {
				r, ok := rep[n]
				if !ok {
					t.Fatalf("no instance %s among %s", n, all)
				}
				if r != rep[tc.together[0]] {
					t.Errorf("%s runs body %d, %s runs body %d: want one shared body", n, r, tc.together[0], rep[tc.together[0]])
				}
			}
			// An avx2 instance never shares with a baseline one.
			for n, r := range rep {
				for m, s := range rep {
					if r == s && strings.Contains(n, cpuOpen) != strings.Contains(m, cpuOpen) {
						t.Errorf("%s and %s share one body across feature sets", n, m)
					}
				}
			}
		})
	}
}

// TestPolyBodilessCalleeArgs: a call of a bodiless generic (an intrinsic, no
// instance body) keeps its exact type arguments in the body hash, so callers
// that pass it &i32 and &i64 do not share.
func TestPolyBodilessCalleeArgs(t *testing.T) {
	sw := newSrcWorldAt(t, "std.p", true, `Probe[U: Plain](x: U): int

Outer[T](x: &T): int {
    return Probe(x)
}

Root(): int {
    a := i32(1)
    b := i64(2)
    return Outer(&a) + Outer(&b)
}
`)
	in, ds := sw.collect(t, Options{Target: types.X86_64Windows}, sw.limitRoots()...)
	if len(ds) != 0 {
		t.Fatalf("diagnostics: %v %s", ds[0].Code, ds[0].Message)
	}
	rep := shareRep(in)
	a, okA := rep["std.p.Outer[i32]"]
	b, okB := rep["std.p.Outer[i64]"]
	if !okA || !okB {
		t.Fatalf("instances %v", rep)
	}
	if a == b {
		t.Errorf("std.p.Outer[i32] and std.p.Outer[i64] share one body")
	}
}
