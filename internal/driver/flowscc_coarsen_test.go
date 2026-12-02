// Why: a summary over the row budget is merged to one row per destination,
// which makes a member's next summary smaller than a fine one; the SCC
// solver must still settle where rounds settle, whatever the member order.
// What: TestSCCCoarsenedEqualsRounds (a two-member SCC whose store rows go
// over the budget, in both name orders, with callers reading fields that
// only the settled summary links to a loan: verdicts, and --json and every
// cache file equal to rounds') and TestSCCSolveExact (synthetic systems
// whose step may report itself non-monotone: values equal the rounds').
// How: the package is generated; sccJacobi switches the reference, so the
// package test does not run in parallel.

package driver

import (
	"bytes"
	"fmt"
	"math/bits"
	"slices"
	"strings"
	"testing"

	"mk/internal/types"
)

// coarsenSource is struct Big of fields g0..g(width-1), all &i32, and two
// private functions that call each other: first stores p into g(split)..
// g(width-2) and q into g(width-1), then calls second, which stores p into
// g0..g(split-1) and calls first with p twice. Use reads field read after
// writing y, which only big.g(width-1) was given a loan of.
func coarsenSource(first, second string, width, split, read int) string {
	var b strings.Builder
	b.WriteString("struct Big {\n")
	for i := range width {
		fmt.Fprintf(&b, "    g%d: &i32\n", i)
	}
	b.WriteString("}\n\n")
	fmt.Fprintf(&b, "%s(s: mut Big, p: &i32, q: &i32, n: i32) {\n    if n == 0 {\n        return\n    }\n", first)
	for i := split; i < width-1; i++ {
		fmt.Fprintf(&b, "    s.g%d = p\n", i)
	}
	fmt.Fprintf(&b, "    s.g%d = q\n    %s(s, p, n - 1)\n}\n\n", width-1, second)
	fmt.Fprintf(&b, "%s(s: mut Big, p: &i32, n: i32) {\n    if n == 0 {\n        return\n    }\n", second)
	for i := range split {
		fmt.Fprintf(&b, "    s.g%d = p\n", i)
	}
	fmt.Fprintf(&b, "    %s(s, p, p, n - 1)\n}\n\n", first)
	b.WriteString("Use() {\n    z: i32 = 0\n    x: i32 = 1\n    var y: i32 = 2\n    var big := Big(")
	for i := range width {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "g%d: &z", i)
	}
	fmt.Fprintf(&b, ")\n    %s(mut big, &x, &y, 5)\n    y = 3\n    _ = *big.g%d\n}\n", first, read)
	return b.String()
}

// TestSCCCoarsenedEqualsRounds: every field of big may hold y's loan once
// the summaries settle (q reaches g(width-1), and from there the coarse
// summary links it to every field), so each read is E0502 in Use; the
// solver and rounds give the same --json and cache files in both name
// orders, the sweep being redone by rounds. Under the budget (width 120)
// the summaries stay fine: only g(width-1) holds y's loan, and the sweep
// stands.
func TestSCCCoarsenedEqualsRounds(t *testing.T) {
	defer func() { sccJacobi = false }()
	type tc struct {
		width, split int
		reads        []int
		fallback     bool // the sweep is redone by rounds
		want         func(read, width int) []string
	}
	e0502 := func(int, int) []string { return []string{"E0502:Use"} }
	fine := func(read, width int) []string {
		if read == width-1 {
			return []string{"E0502:Use"}
		}
		return nil
	}
	for _, c := range []tc{
		{width: 300, split: 200, reads: []int{0, 150, 199, 200, 298, 299}, fallback: true, want: e0502},
		{width: 300, split: 100, reads: []int{0, 299}, fallback: true, want: e0502},
		{width: 120, split: 60, reads: []int{0, 60, 119}, want: fine},
	} {
		for _, names := range [][2]string{{"A", "B"}, {"B", "A"}} {
			for _, read := range c.reads {
				name := fmt.Sprintf("width %d split %d, %s calls %s, reads g%d", c.width, c.split, names[0], names[1], read)
				src := coarsenSource(names[0], names[1], c.width, c.split, read)
				root := writeTree(t, pkgFiles(map[string]string{"app/app.mk": src}))
				var out [2][]byte
				var files [2]map[string][]byte
				for way, jacobi := range []bool{false, true} {
					sccJacobi = jacobi
					dir := t.TempDir()
					before := sccFallbacks.Load()
					res := frontCheck(t, Config{Root: root, CacheDir: dir, Target: types.X86_64Windows})
					if fell := sccFallbacks.Load() > before; !jacobi && fell != c.fallback {
						t.Fatalf("%s: redone by rounds %v, want %v", name, fell, c.fallback)
					}
					if got, want := ringVerdicts(res), c.want(read, c.width); !slices.Equal(got, want) {
						t.Fatalf("%s, rounds %v: verdicts %q, want %q\n%s", name, jacobi, got, want, res.Report.Text(res.Sources))
					}
					out[way], files[way] = jsonOf(t, res), sccCacheFiles(t, dir)
				}
				if !bytes.Equal(out[0], out[1]) {
					t.Fatalf("%s: --json differs\nsolver: %s\nrounds: %s", name, out[0], out[1])
				}
				if len(files[0]) == 0 || len(files[0]) != len(files[1]) {
					t.Fatalf("%s: %d cache files, rounds %d", name, len(files[0]), len(files[1]))
				}
				for f, b := range files[0] {
					if !bytes.Equal(b, files[1][f]) {
						t.Fatalf("%s: cache file %s differs", name, f)
					}
				}
			}
		}
	}
}

// TestSCCSolveExact: member values are bitsets; a member whose next value
// has more than limit bits set reports a non-monotone step and adds only
// the lowest of them, less than its input gives, so the result depends on
// the visiting order; values only grow, as joined summaries do. On every
// system the values equal the rounds'; a sweep that stands makes no more
// evaluations than the rounds, and some systems are redone.
func TestSCCSolveExact(t *testing.T) {
	t.Parallel()
	solve := func(sys bitSystem, limit int, jacobi bool) ([]uint64, int, int) {
		n := len(sys.gen)
		var val, next []uint64
		reset := func() { val, next = make([]uint64, n), make([]uint64, n) }
		reset()
		evals, rounds := sccSolveExact(n, jacobi, func(i int, read func(int)) bool {
			v := sys.gen[i]
			for k, j := range sys.deps[i] {
				read(j)
				v |= bits.RotateLeft64(val[j], sys.rot[i][k])
			}
			if bits.OnesCount64(v) > limit {
				next[i] = val[i] | sys.gen[i] | v&-v
				return true
			}
			next[i] = val[i] | v
			return false
		}, func(i int) bool {
			changed := next[i] != val[i]
			val[i] = next[i]
			return changed
		}, reset)
		return val, evals, rounds
	}
	redone, differs := 0, 0
	for seed := range uint64(300) {
		sys := randomSystem(seed, 1+int(seed%30))
		for _, limit := range []int{1, 3, 8, 64} {
			gv, ge, gr := solve(sys, limit, false)
			jv, je, jr := solve(sys, limit, true)
			if jr != 0 {
				t.Fatalf("seed %d limit %d: rounds redone", seed, limit)
			}
			if !slices.Equal(gv, jv) {
				t.Fatalf("seed %d limit %d: values %x, rounds %x", seed, limit, gv, jv)
			}
			if gr == 0 && ge > je {
				t.Fatalf("seed %d limit %d: %d evaluations, rounds %d", seed, limit, ge, je)
			}
			if gr > 0 {
				redone++
				// The sweep alone, kept, would it have differed?
				sv, _ := solveBitsNonMonotone(sys, limit)
				if !slices.Equal(sv, jv) {
					differs++
				}
			}
		}
	}
	if redone == 0 || differs == 0 {
		t.Fatalf("%d systems redone, %d of them would differ: the test exercises nothing", redone, differs)
	}
	t.Logf("%d systems redone by rounds, %d of them where the sweep alone differs", redone, differs)
}

// solveBitsNonMonotone is TestSCCSolveExact's system solved by the sweep
// alone, its non-monotone steps kept.
func solveBitsNonMonotone(sys bitSystem, limit int) ([]uint64, int) {
	n := len(sys.gen)
	val, next := make([]uint64, n), make([]uint64, n)
	evals := sccSolve(n, false, func(i int, read func(int)) {
		v := sys.gen[i]
		for k, j := range sys.deps[i] {
			read(j)
			v |= bits.RotateLeft64(val[j], sys.rot[i][k])
		}
		if bits.OnesCount64(v) > limit {
			next[i] = val[i] | sys.gen[i] | v&-v
			return
		}
		next[i] = val[i] | v
	}, func(i int) bool {
		changed := next[i] != val[i]
		val[i] = next[i]
		return changed
	})
	return val, evals
}
