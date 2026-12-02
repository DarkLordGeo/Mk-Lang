// Why: liveness runs a worklist and absTargeting indexes loans as they are
// added; both must give what the plain computations give, and cost less.
// What: roundLiveness (the reference: postorder rounds until none changes),
// TestLivenessWorklistEqualsRounds, TestLivenessWorklistCounts,
// TestAbsTargetingEqualsScan and TestLinearLocals.
// How: compares every reachable block's live-in and live-out with the
// reference's, and absTargeting with a scan of every loan, on the generated
// bodies, the solve shapes and large loop bodies, counting block visits and
// loans scanned.

package borrow

import (
	"slices"
	"testing"
)

// roundLiveness is the reference fixed point over lv's gen and kill sets:
// every reachable block in postorder, each round, until a round changes
// nothing. It returns live-in, live-out and the block visits.
func roundLiveness(c *checker, lv *liveness) (in, out []setID, visits int) {
	n := len(c.body.Blocks)
	in, out = make([]setID, n), make([]setID, n)
	for changed := true; changed; {
		changed = false
		for i := len(c.rpo) - 1; i >= 0; i-- {
			bb := c.rpo[i]
			visits++
			o := emptySet
			for _, s := range c.body.Successors(bb, nil) {
				o = c.sets.unite(o, in[s])
			}
			out[bb] = o
			if l := c.sets.unite(lv.gen[bb], c.sets.minus(o, lv.kill[bb])); l != in[bb] {
				in[bb], changed = l, true
			}
		}
	}
	return in, out, visits
}

// liveCompare fails unless m's liveness equals the reference's; it returns
// the worklist's and the reference's block visits.
func liveCompare(t *testing.T, k *kit, m *mb) (work, rounds int) {
	t.Helper()
	c := newChecker(m.b, k.env(m.sig))
	c.setup()
	c.order()
	lv := c.computeLiveness()
	in, out, visits := roundLiveness(c, lv)
	for _, b := range c.rpo {
		if lv.in[b] != in[b] || lv.out[b] != out[b] {
			t.Fatalf("block %d: in %v out %v, reference in %v out %v", b,
				c.sets.get(lv.in[b]), c.sets.get(lv.out[b]), c.sets.get(in[b]), c.sets.get(out[b]))
		}
	}
	return c.liveRuns, visits
}

// TestLivenessWorklistEqualsRounds: on the generated bodies, the solve
// shapes and loop-heavy bodies, every reachable block's live-in and
// live-out equal the rounds', and the worklist never visits more blocks.
func TestLivenessWorklistEqualsRounds(t *testing.T) {
	t.Parallel()
	var builds []func(k *kit) *mb
	for _, data := range scaleSeeds(t) {
		builds = append(builds, func(k *kit) *mb { return genBody(k, data) })
	}
	for _, sh := range solveShapes {
		builds = append(builds, sh.build)
	}
	builds = append(builds,
		func(k *kit) *mb { return unionNestedLoops(k, 12, 30) },
		func(k *kit) *mb { return unionDiamonds(k, 50, 20) })
	ran, w, r := 0, 0, 0
	for _, build := range builds {
		k := newKit(t)
		m := build(k)
		if m.b.Validate(k.mirEnv(m.sig)) != nil {
			continue
		}
		a, b := liveCompare(t, k, m)
		if a > b {
			t.Fatalf("%d block visits, reference %d", a, b)
		}
		ran, w, r = ran+1, w+a, r+b
	}
	if ran < 440 {
		t.Fatalf("only %d bodies", ran)
	}
	t.Logf("%d bodies: block visits %d, reference %d", ran, w, r)
}

// TestLivenessWorklistCounts: on nested loops, where a use deep inside
// travels out through every back edge one round at a time, the worklist
// visits at most the given fraction of the rounds' blocks; on a straight
// run of diamonds it visits each block once.
func TestLivenessWorklistCounts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		build func(k *kit) *mb
		max   float64
		once  bool
	}{
		{"nested loops", func(k *kit) *mb { return unionNestedLoops(k, 40, 200) }, 0.1, false},
		{"diamonds", func(k *kit) *mb { return unionDiamonds(k, 400, 300) }, 0.55, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := newKit(t)
			m := tc.build(k)
			m.validate(t)
			w, r := liveCompare(t, k, m)
			c := newChecker(m.b, k.env(m.sig))
			c.order()
			t.Logf("%d reachable blocks: block visits %d, reference %d", len(c.rpo), w, r)
			if float64(w) > tc.max*float64(r) {
				t.Fatalf("%d block visits, reference %d: above %.2f of it", w, r, tc.max)
			}
			if tc.once && w != len(c.rpo) {
				t.Fatalf("%d block visits for %d acyclic blocks", w, len(c.rpo))
			}
		})
	}
}

// TestAbsTargetingEqualsScan: after a check, for every root, absTargeting
// is the abstract loans of no place that target it, as a scan of every loan
// finds them; each loan was indexed once; a loan added afterwards is in its
// target's set at the next call, indexed alone, and other targets' sets
// stay.
func TestAbsTargetingEqualsScan(t *testing.T) {
	t.Parallel()
	var builds []func(k *kit) *mb
	for _, data := range genSeeds(400) {
		builds = append(builds, func(k *kit) *mb { return genBody(k, data) })
	}
	for _, sh := range solveShapes {
		builds = append(builds, sh.build)
	}
	ran, nonEmpty := 0, 0
	for _, build := range builds {
		k := newKit(t)
		m := build(k)
		if m.b.Validate(k.mirEnv(m.sig)) != nil {
			continue
		}
		ran++
		env := k.env(m.sig)
		env.InferBoundary = true
		c := newChecker(m.b, env)
		c.run()
		scan := func(t rootID) []uint32 {
			var xs []uint32
			for i := range c.loans {
				if lo := &c.loans[i]; lo.abstract && lo.place == noPath && lo.target == t {
					xs = append(xs, uint32(i))
				}
			}
			return xs
		}
		var abs rootID = noRoot
		for r := range c.roots {
			got, want := c.sets.get(c.absTargeting(rootID(r))), scan(rootID(r))
			if !slices.Equal(got, want) && (len(got) != 0 || len(want) != 0) {
				t.Fatalf("root %d: absTargeting %v, scan %v", r, got, want)
			}
			if len(want) != 0 {
				nonEmpty++
				abs = rootID(r)
			}
		}
		if c.absScans != len(c.loans) || c.absTargetsAt != len(c.loans) {
			t.Fatalf("%d loans indexed (at %d), %d loans", c.absScans, c.absTargetsAt, len(c.loans))
		}
		if abs == noRoot {
			continue
		}
		other := map[rootID]setID{}
		for r := range c.roots {
			other[rootID(r)] = c.absTargeting(rootID(r))
		}
		l := c.addLoan(loan{abstract: true, place: noPath, target: abs, base: noLoan})
		if got := c.sets.get(c.absTargeting(abs)); !slices.Contains(got, uint32(l)) || c.absScans != len(c.loans) {
			t.Fatalf("added loan %d: absTargeting %v, %d loans indexed of %d", l, got, c.absScans, len(c.loans))
		}
		for r, s := range other {
			if r != abs && c.absTargeting(r) != s {
				t.Fatalf("root %d's set changed when a loan targeting %d was added", r, abs)
			}
		}
	}
	if ran < 300 || nonEmpty == 0 {
		t.Fatalf("only %d bodies, %d non-empty sets", ran, nonEmpty)
	}
}

// TestLinearLocals: linearLocals is, ascending, every local whose root is
// linear, and no other root has the kinds tailCall judges (user, temporary,
// scope, loop holder), so the E0402 loops of joinPartly and tailCall,
// which walk the list, see every root of a linear type they judge.
func TestLinearLocals(t *testing.T) {
	t.Parallel()
	ran, linear := 0, 0
	for _, data := range genSeeds(400) {
		k := newKit(t)
		m := genBody(k, data)
		if m.b.Validate(k.mirEnv(m.sig)) != nil {
			continue
		}
		ran++
		c := newChecker(m.b, k.env(m.sig))
		c.run()
		var want []rootID
		for r := range c.roots {
			ri := &c.roots[r]
			if r >= len(m.b.Locals) {
				switch ri.kind {
				case rkUser, rkTemp, rkScope, rkHolder:
					t.Fatalf("root %d past the locals has kind %v", r, ri.kind)
				}
				continue
			}
			if ri.linear {
				want = append(want, rootID(r))
			}
		}
		if got := c.linearLocals(); !slices.Equal(got, want) {
			t.Fatalf("linearLocals %v, want %v", got, want)
		}
		linear += len(want)
	}
	if ran < 300 || linear == 0 {
		t.Fatalf("only %d bodies, %d linear locals", ran, linear)
	}
}
