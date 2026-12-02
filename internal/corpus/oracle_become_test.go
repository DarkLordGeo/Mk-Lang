// Why: the native backend lowers `become` itself, as a jump that replaces
// the frame; the oracle's generated programs reach only a few tail-call
// shapes, so the ways a tail call can pass its arguments and return its
// result need programs written for them, compared on all four sides.
//
// What: TestOracle_Become and becomePrograms.
//
// How: each program is a module whose Run(k) folds its chains' results.
// It runs, alone, on the evaluator, LLVM dev, LLVM release and
// --backend=native (shapeRunSides), on three run seeds; every side must
// build and run it and every call must give one value on all four. Its
// native builds for the host and x86_64-linux (built, not run) must emit
// every pack of its module natively, so the native side's value is the
// native backend's; for x86_64-linux a program that names a reason (sysv)
// must have a pack that falls back for it and for nothing else. The chains
// run 2,000 to 3,000 steps: the evaluator's tagged run keeps a frame per
// become, within its 1 MiB frame limit. Chains too deep for a frame per
// step are internal/driver's TestNativeBackendBecome.

package corpus

import (
	"fmt"
	"strings"
	"testing"

	"mk/internal/driver"
)

// becomePrograms are the programs TestOracle_Become runs, by name.
var becomePrograms = []struct {
	name string
	// sysv is the reason the native backend gives for leaving a pack of the
	// program to LLVM on a System V target, "" for none: it leaves a function
	// whose become passes on a byval copy (a struct over 16 bytes) to LLVM.
	sysv string
	text string
}{
	// A function becoming itself, and two becoming each other.
	{"self-mutual", "", `Down(n: i64, acc: i64): i64 {
    if n <= 0 {
        return acc
    }
    become Down(n - 1, acc *% 31 +% n)
}

Ev(n: i64, acc: i64): i64 {
    if n <= 0 {
        return acc
    }
    become Od(n - 1, acc +% n *% 3)
}

Od(n: i64, acc: i64): i64 {
    if n <= 0 {
        return acc +% 1
    }
    become Ev(n - 1, acc *% 7 -% n)
}

export Run(k: i64): i64 {
    n := 2000 + (k & 1023)
    var h: i64 = Down(n, k)
    h = h *% 31 +% Ev(n, k >> 7)
    return h
}
`},
	// Twelve parameters, the last eight past Win64's four argument
	// registers, integers and floats rotated through their positions, an
	// 8-byte struct by value; by name, through a const table of fn values
	// and through a local fn value.
	{"stack-args", "", `struct Pt {
    x: i32
    y: i32
}

const ManyT: [2]fn(i64, f64, i64, f64, i64, f64, i64, f64, i64, f64, Pt, i64): i64 = [Many, ManyB]

Fold(a: i64, b: f64, c: i64, d: f64, e: i64, f: f64, g: i64, h: f64, i: i64, j: f64, p: Pt): i64 {
    fl := b + d * 3.0 + f * 5.0 + h * 7.0 + j * 11.0
    return a +% c *% 3 +% e *% 5 +% g *% 7 +% i *% 11 +% Cast[i64](fl) +% i64(p.x) *% 13 +% i64(p.y)
}

Many(a: i64, b: f64, c: i64, d: f64, e: i64, f: f64, g: i64, h: f64, i: i64, j: f64, p: Pt, n: i64): i64 {
    if n <= 0 {
        return Fold(a, b, c, d, e, f, g, h, i, j, p)
    }
    if n % 3 == 0 {
        become ManyT[int(n & 1)](c, d, e, f, g, h, i, j, a +% n, b + 0.5, Pt(x: p.y, y: p.x +% 1), n - 1)
    }
    become Many(c, d, e, f, g, h, i, j, a -% n, b + 0.25, Pt(x: p.y +% 2, y: p.x), n - 1)
}

ManyB(a: i64, b: f64, c: i64, d: f64, e: i64, f: f64, g: i64, h: f64, i: i64, j: f64, p: Pt, n: i64): i64 {
    if n <= 0 {
        return Fold(a, b, c, d, e, f, g, h, i, j, p) *% 3
    }
    next := Many
    become next(i, j, g, h, e, f, c, d, a, b, Pt(x: p.x -% 1, y: p.y), n - 1)
}

export Run(k: i64): i64 {
    n := 2000 + (k & 511)
    var h: i64 = Many(k, 0.5, k >> 3, 1.5, 3, 2.5, k & 255, 3.5, 5, 4.5, Pt(x: Trunc[i32](k), y: 9), n)
    h = h *% 31 +% ManyB(1, 0.25, 2, 0.75, 3, 1.25, 4, 1.75, 5, 2.25, Pt(x: 7, y: Trunc[i32](k >> 5)), n >> 1)
    return h
}
`},
	// Aggregates passed on by pointer (on Win64: 16 and 24 bytes) and in a
	// register (8 bytes), a result returned through the hidden pointer, and a
	// parameter whose counter changes through a shared reference before it
	// is passed on.
	{"aggregates", "tail-call byval split", `import std.atomic

struct Big {
    a: i64
    b: i64
    c: i64
}

struct Pair {
    a: i64
    b: i64
}

struct Pt {
    x: i32
    y: i32
}

struct Tally {
    hits: atomic.AtomicInt
    base: i64
}

Carry(b: Big, q: Pair, p: Pt, n: i64): Big {
    if n <= 0 {
        return Big(a: b.a +% q.a, b: b.b +% q.b +% i64(p.x), c: b.c +% i64(p.y))
    }
    become Carry(b, q, Pt(x: p.x +% 1, y: p.y -% 2), n - 1)
}

Back(q: Pair, n: i64, acc: i64): Pair {
    if n <= 0 {
        return Pair(a: q.a +% acc, b: q.b -% acc)
    }
    become Forth(q, n - 1, acc *% 3 +% q.a)
}

Forth(q: Pair, n: i64, acc: i64): Pair {
    if n <= 0 {
        return Pair(a: q.b, b: q.a +% acc)
    }
    become Back(q, n - 1, acc +% q.b)
}

Tick(t: Tally, n: i64): i64 {
    _ = t.hits.Add(1)
    if n <= 0 {
        return t.hits.Load() *% 1000 +% t.base
    }
    become Tick(t, n - 1)
}

export Run(k: i64): i64 {
    n := 2000 + (k & 1023)
    r := Carry(Big(a: k, b: k >> 3, c: 7), Pair(a: k *% 5, b: 11), Pt(x: Trunc[i32](k), y: 3), n)
    var h: i64 = r.a *% 31 +% r.b *% 7 +% r.c
    s := Back(Pair(a: k & 65535, b: 17), n, 1)
    h = h *% 31 +% s.a *% 3 +% s.b
    t := Tally(hits: atomic.AtomicInt.New(k & 7), base: k >> 9)
    h = h *% 31 +% Tick(t, 1000)
    return h
}
`},
	// A tail call into std by name, generic and not, from a chain; calls
	// into std from its frames; an error set in the result.
	{"std-errors", "", `import std.math

error Odd(at: i64)

Gcd(a: u64, b: u64): u64 {
    if b == 0 {
        return a
    }
    if a < 1000000 {
        become math.Gcd(a, b)
    }
    become Gcd(b, a % b)
}

Top(a: i64, b: i64): i64 {
    become math.Max[i64](a, b)
}

Roots(n: i64, acc: f64): f64 {
    if n <= 0 {
        return acc
    }
    become Roots(n - 1, acc + math.Sqrt(Cast[f64](n & 1023)))
}

Walk(n: i64, acc: i64): Odd!i64 {
    if n <= 0 {
        if acc & 1 == 1 {
            fail Odd(at: acc)
        }
        return acc
    }
    become Walk(n - 1, acc +% math.Max[i64](n & 15, 3))
}

export Run(k: i64): i64 {
    m := Cast[u64](k & 1023) + 1
    g := Gcd(2310 * 13000039 * m, 2310 * 16999711) +% Gcd(30030090090, 39269332410)
    var h: i64 = Cast[i64](g) *% 31 +% Top(k, k >> 1)
    h = h *% 31 +% Cast[i64](Roots(2000 + (k & 255), 0.0))
    w := match Walk(2000 + (k & 3), k & 255) {
        ok(v) { v }
        err(Odd(at)) { 0 -% at }
    }
    return h *% 31 +% w
}
`},
}

// TestOracle_Become: every program of becomePrograms, alone, gives one
// value per call on the evaluator, LLVM dev, LLVM release and the native
// backend, which emits every pack of the program's module itself, but for
// the System V packs its sysv names.
func TestOracle_Become(t *testing.T) {
	t.Parallel()
	s := soundSess(t)
	needLLVM(t)
	target := driver.HostTarget().Name
	for i, bp := range becomePrograms {
		t.Run(bp.name, func(t *testing.T) {
			t.Parallel()
			p := SoundProgram{Version: GenVersion, Profile: ProfileOracle, Seed: 0xbec0 + uint64(i), Text: bp.text, Entry: "Run",
				Params: []string{"k"}, Lines: strings.Count(bp.text, "\n")}
			seeds := [][]uint64{RunSeeds(p.Seed, 3)}
			outs := shapeRunSides(t, s, p, seeds, target)
			for _, side := range OracleSides {
				if f := outs[side].failed; f != "" {
					t.Fatalf("%s side: %s\n%s", side, f, numbered(p.Text))
				}
			}
			for j, k := range seeds[0] {
				cmp := []OracleOutcome{{Side: SideEval, Val: outs[SideEval].vals[j]}}
				for _, side := range OracleCompiled {
					n := outs[side].run
					cmp = append(cmp, OracleOutcome{Side: side, Trapped: !n.Got[0][j], Val: n.Vals[0][j]})
				}
				if pres, _, out := DiffOwner(cmp); out != nil {
					t.Errorf("k %#x: %s (%v)", k, pres, cmp)
					continue
				}
				t.Logf("k %#x: %d on all four sides", k, cmp[0].Val)
			}
			for ti, nt := range shapeNativeTargets() {
				packs := shapeNativePacks(t, fmt.Sprintf("nat%d", ti), []OracleShapeProgram{{SoundProgram: p}}, nt)
				if len(packs[0]) == 0 {
					t.Fatalf("%s: no pack of the program's module in the native build", nt)
				}
				allowed, fell := "", false
				if nt != "x86_64-windows" {
					allowed = bp.sysv
				}
				for _, e := range packs[0] {
					switch {
					case e.Native:
					case allowed != "" && e.FallbackReason == allowed:
						fell = true
					default:
						t.Errorf("%s: pack %s (%s) fell back to LLVM: %s", nt, e.Name, e.First, e.FallbackReason)
					}
				}
				if allowed != "" && !fell {
					t.Errorf("%s: no pack fell back for %q: the native backend emits the program whole now, so drop its sysv", nt, allowed)
				}
			}
		})
	}
}
