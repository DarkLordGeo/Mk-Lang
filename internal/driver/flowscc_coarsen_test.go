// Why: a summary over the row budget is merged to one row per destination,
// which makes a member's next summary smaller than a fine one; the SCC
// solver must still settle where rounds settle, whatever the member order.
// What: TestSCCCoarsenedEqualsRounds (SCCs of two and three members whose
// store or return rows go over the budget, in several name orders, with
// callers whose verdicts depend on the settled summaries: verdicts, and
// --json and every cache file equal to rounds') and TestSCCSolveExact
// (synthetic systems whose step may report itself non-monotone: values
// equal the rounds').
// How: the packages are generated; sccJacobi switches the reference, so the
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

// storeMember is one private function of a store ring: it stores p into
// g(lo)..g(hi-1) and, when q is set, takes a q and stores it into the last
// field, then calls the next member.
type storeMember struct {
	name   string
	lo, hi int
	q      bool
}

// bigStruct is struct Big of fields g0..g(width-1), all &i32.
func bigStruct(b *strings.Builder, width int) {
	b.WriteString("struct Big {\n")
	for i := range width {
		fmt.Fprintf(b, "    g%d: &i32\n", i)
	}
	b.WriteString("}\n\n")
}

// storeRing is Big and the members, each calling the next (the last calls
// the first) with p in place of q, and a caller UseG<r> per read r: it
// passes &x as p and &y as q to the first member, writes y and reads
// big.g<r>.
func storeRing(width int, ms []storeMember, reads []int) string {
	var b strings.Builder
	bigStruct(&b, width)
	for i, m := range ms {
		next := ms[(i+1)%len(ms)]
		qp, qa := "", ""
		if m.q {
			qp = ", q: &i32"
		}
		if next.q {
			qa = ", p"
		}
		fmt.Fprintf(&b, "%s(s: mut Big, p: &i32%s, n: i32) {\n    if n == 0 {\n        return\n    }\n", m.name, qp)
		for f := m.lo; f < m.hi; f++ {
			fmt.Fprintf(&b, "    s.g%d = p\n", f)
		}
		if m.q {
			fmt.Fprintf(&b, "    s.g%d = q\n", width-1)
		}
		fmt.Fprintf(&b, "    %s(s, p%s, n - 1)\n}\n\n", next.name, qa)
	}
	for _, r := range reads {
		fmt.Fprintf(&b, "UseG%d() {\n    z: i32 = 0\n    x: i32 = 1\n    var y: i32 = 2\n    var big := Big(", r)
		for i := range width {
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "g%d: &z", i)
		}
		fmt.Fprintf(&b, ")\n    %s(mut big, &x, &y, 5)\n    y = 3\n    _ = *big.g%d\n}\n\n", ms[0].name, r)
	}
	return b.String()
}

// returnRing is Big and two members that return it: first builds it from
// p, with q in the last field, at the end of the recursion, else returns
// second's result, which returns first's with p and q swapped. UseG<r>
// writes y while the result's g<r> is still read.
func returnRing(first, second string, width int, reads []int) string {
	var b strings.Builder
	bigStruct(&b, width)
	fmt.Fprintf(&b, "%s(p: &i32, q: &i32, n: i32): Big {\n    if n == 0 {\n        return Big(", first)
	for i := range width - 1 {
		fmt.Fprintf(&b, "g%d: p, ", i)
	}
	fmt.Fprintf(&b, "g%d: q)\n    }\n    return %s(p, q, n - 1)\n}\n\n", width-1, second)
	fmt.Fprintf(&b, "%s(p: &i32, q: &i32, n: i32): Big {\n    return %s(q, p, n)\n}\n\n", second, first)
	for _, r := range reads {
		fmt.Fprintf(&b, "UseG%d() {\n    x: i32 = 1\n    var y: i32 = 2\n    r := %s(&x, &y, 5)\n    y = 3\n    _ = *r.g%d\n}\n\n", r, first, r)
	}
	return b.String()
}

// uses is "E0502:UseG<r>" for each r, sorted as ringVerdicts sorts.
func uses(reads ...int) []string {
	var out []string
	for _, r := range reads {
		out = append(out, fmt.Sprintf("E0502:UseG%d", r))
	}
	slices.Sort(out)
	return out
}

// TestSCCCoarsenedEqualsRounds: where a member's summary goes over the
// budget, the coarse write row links y's loan (q, stored into the last
// field) to every field of big, so every read conflicts with writing y;
// under the budget only the last field holds it. In every name order the
// solver and rounds give the same verdicts, --json and cache files, the
// sweep being redone by rounds exactly when a summary went over.
func TestSCCCoarsenedEqualsRounds(t *testing.T) {
	defer func() { sccJacobi = false }()
	two := func(a, b string, width, split int) []storeMember {
		return []storeMember{{name: a, lo: split, hi: width - 1, q: true}, {name: b, lo: 0, hi: split}}
	}
	three := func(a, b, c string) []storeMember {
		return []storeMember{{name: a, lo: 200, hi: 299, q: true}, {name: b, lo: 100, hi: 200}, {name: c, lo: 0, hi: 100}}
	}
	// Only the second member is over the budget on its own; it stores p,
	// never q, and the first stays under it.
	lone := func(a, b string) []storeMember {
		return []storeMember{{name: a, lo: 280, hi: 299, q: true}, {name: b, lo: 0, hi: 270}}
	}
	all := []int{0, 150, 199, 200, 298, 299}
	type pkg struct {
		name     string
		src      string
		fallback bool // the sweep is redone by rounds
		want     []string
	}
	var pkgs []pkg
	for _, n := range [][2]string{{"A", "B"}, {"B", "A"}} {
		pkgs = append(pkgs,
			pkg{fmt.Sprintf("two, split 200, %s first", n[0]), storeRing(300, two(n[0], n[1], 300, 200), all), true, uses(all...)},
			pkg{fmt.Sprintf("two, split 100, %s first", n[0]), storeRing(300, two(n[0], n[1], 300, 100), []int{0, 299}), true, uses(0, 299)},
			pkg{fmt.Sprintf("two, width 120, %s first", n[0]), storeRing(120, two(n[0], n[1], 120, 60), []int{0, 60, 119}), false, uses(119)},
			pkg{fmt.Sprintf("one over alone, %s first", n[0]), storeRing(300, lone(n[0], n[1]), []int{0, 280, 299}), true, uses(299)},
			pkg{fmt.Sprintf("returned, %s first", n[0]), returnRing(n[0], n[1], 300, []int{0, 299}), true, uses(0, 299)},
		)
	}
	for _, n := range [][3]string{{"A", "B", "C"}, {"C", "B", "A"}, {"B", "C", "A"}, {"C", "A", "B"}} {
		pkgs = append(pkgs, pkg{fmt.Sprintf("three, %s first", strings.Join(n[:], " ")), storeRing(300, three(n[0], n[1], n[2]), []int{0, 100, 299}), true, uses(0, 100, 299)})
	}
	dirs := [2]string{t.TempDir(), t.TempDir()}
	for _, p := range pkgs {
		root := writeTree(t, pkgFiles(map[string]string{"app/app.mk": p.src}))
		var out [2][]byte
		for way, jacobi := range []bool{false, true} {
			sccJacobi = jacobi
			before := sccFallbacks.Load()
			res := frontCheck(t, Config{Root: root, CacheDir: dirs[way], Target: types.X86_64Windows})
			if fell := sccFallbacks.Load() > before; !jacobi && fell != p.fallback {
				t.Fatalf("%s: redone by rounds %v, want %v", p.name, fell, p.fallback)
			}
			if got := ringVerdicts(res); !slices.Equal(got, p.want) {
				t.Fatalf("%s, rounds %v: verdicts %q, want %q\n%.3000s", p.name, jacobi, got, p.want, res.Report.Text(res.Sources))
			}
			out[way] = jsonOf(t, res)
		}
		if !bytes.Equal(out[0], out[1]) {
			t.Fatalf("%s: --json differs\nsolver: %s\nrounds: %s", p.name, out[0], out[1])
		}
	}
	files := [2]map[string][]byte{sccCacheFiles(t, dirs[0]), sccCacheFiles(t, dirs[1])}
	if len(files[0]) == 0 || len(files[0]) != len(files[1]) {
		t.Fatalf("%d cache files, rounds %d", len(files[0]), len(files[1]))
	}
	for f, b := range files[0] {
		if !bytes.Equal(b, files[1][f]) {
			t.Fatalf("cache file %s differs", f)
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
