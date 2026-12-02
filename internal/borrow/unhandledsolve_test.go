// Why: the E0802 pass keeps sparse block entries and runs only the blocks
// whose entry changed; it must reach the entries that dense every-block
// rounds reach, and cost what the changes are, not blocks times locals.
// What: denseUnionSolve, the reference (a dense reference array per block
// entry, every reached block run each round until none changes);
// TestUnionSolveEqualsDense; TestUnionSolveCounts; TestUnionSummaryOnly.
// How: compares every block's entry (reached, unread bits, every local's
// reference set) of both solvers on generated bodies and on large ones,
// and counts block runs and stored reference entries of each.

package borrow

import (
	"slices"
	"testing"

	"mk/internal/mir"
)

// denseEntry is a block entry of the reference: refs has a set per local.
type denseEntry struct {
	unread unionBits
	refs   []setID
}

// denseUnionSolve is the reference fixpoint: every reached block runs in
// each reverse-postorder round until a round changes nothing. It returns
// the entries and the number of block runs.
func denseUnionSolve(c *checker, f *unionFlow) ([]denseEntry, int) {
	b := c.body
	entry := make([]denseEntry, len(b.Blocks))
	entry[mir.EntryBlock] = denseEntry{make(unionBits, (f.n+63)/64), make([]setID, len(b.Locals))}
	s := newUnionState(len(b.Locals))
	runs := 0
	var succ []mir.BlockID
	for changed := true; changed; {
		changed = false
		for _, bi := range c.rpo {
			e := &entry[bi]
			if e.unread == nil {
				continue
			}
			sparse := unionEntry{unread: e.unread}
			for l, v := range e.refs {
				if v != emptySet {
					sparse.refs = append(sparse.refs, unionRef{mir.LocalID(l), v})
				}
			}
			s.load(&sparse)
			blk := &b.Blocks[bi]
			for i := range blk.Stmts {
				c.unionStmt(f, &blk.Stmts[i], s, false)
			}
			c.unionTerm(f, &blk.Term, s, false)
			runs++
			succ = b.Successors(bi, succ[:0])
			for _, sb := range succ {
				se := &entry[sb]
				if se.unread == nil {
					se.unread = slices.Clone(s.unread)
					se.refs = slices.Clone(s.refs)
					changed = true
					continue
				}
				for w, word := range s.unread {
					if m := se.unread[w] | word; m != se.unread[w] {
						se.unread[w], changed = m, true
					}
				}
				for l, refs := range s.refs {
					if m := c.sets.meet(se.refs[l], refs); m != se.refs[l] {
						se.refs[l], changed = m, true
					}
				}
			}
		}
	}
	return entry, runs
}

// unionCompare solves m both ways and fails on any entry that differs; it
// returns the block runs and stored reference entries of each, and the
// number of tracked bindings.
func unionCompare(t *testing.T, k *kit, m *mb) (sparseRuns, denseRuns, sparseRefs, denseRefs, bindings int) {
	t.Helper()
	c := newChecker(m.b, k.env(m.sig))
	c.run()
	f := c.unionTables()
	if f == nil {
		return
	}
	c.unionRuns = 0
	sparse := c.solveUnions(f)
	sparseRuns = c.unionRuns
	dense, denseRuns := denseUnionSolve(c, f)
	for bi := range dense {
		d, s := &dense[bi], &sparse[bi]
		if (d.unread == nil) != (s.unread == nil) {
			t.Fatalf("block %d: reached %v, reference %v", bi, s.unread != nil, d.unread != nil)
		}
		if d.unread == nil {
			continue
		}
		if !slices.Equal(d.unread, s.unread) {
			t.Fatalf("block %d: unread %v, reference %v", bi, s.unread, d.unread)
		}
		want := make([]setID, len(d.refs))
		for _, r := range s.refs {
			want[r.local] = r.set
			if r.set == emptySet {
				t.Fatalf("block %d: stored an empty set for local %d", bi, r.local)
			}
		}
		if !slices.Equal(d.refs, want) {
			t.Fatalf("block %d: refs %v, reference %v", bi, want, d.refs)
		}
		if !slices.IsSortedFunc(s.refs, func(a, b unionRef) int { return int(a.local) - int(b.local) }) {
			t.Fatalf("block %d: refs not by local: %v", bi, s.refs)
		}
		sparseRefs += len(s.refs)
		denseRefs += len(d.refs)
	}
	return sparseRuns, denseRuns, sparseRefs, denseRefs, f.n
}

// TestUnionSolveEqualsDense: on 600 generated bodies every block entry of
// the sparse worklist solver equals the dense every-block reference's,
// and it never runs more blocks.
func TestUnionSolveEqualsDense(t *testing.T) {
	t.Parallel()
	var sr, dr, bodies, refs int
	genUnionSeeds(t, 600, func(_ uint64, k *kit, m *mb) {
		s, d, n, _, b := unionCompare(t, k, m)
		if b == 0 {
			t.Fatal("a generated body tracks no binding")
		}
		if s > d {
			t.Fatalf("%d block runs, reference %d", s, d)
		}
		sr, dr, refs = sr+s, dr+d, refs+n
		bodies++
	})
	if refs == 0 {
		t.Fatal("no block entry holds a reference set")
	}
	t.Logf("%d bodies: %d block runs, reference %d; %d stored reference entries", bodies, sr, dr, refs)
}

// TestUnionSolveCounts: on large bodies the solver runs each block of an
// acyclic body once, and of a loop-heavy body far fewer times than dense
// rounds, and stores a small fraction of blocks times locals.
func TestUnionSolveCounts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                  string
		build                 func(k *kit) *mb
		acyclic               bool
		maxRunRatio, maxStore float64 // sparse/dense
	}{
		{"straight diamonds", func(k *kit) *mb { return unionDiamonds(k, 400, 300) }, true, 0.6, 0.05},
		{"nested loops", func(k *kit) *mb { return unionNestedLoops(k, 40, 200) }, false, 0.1, 0.05},
		{"generated, large", func(k *kit) *mb { return unionLarge(k, 7, 120, 40, 6000, 6) }, false, 0.7, 0.05},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := newKit(t)
			m := tc.build(k)
			m.validate(t)
			s, d, sn, dn, b := unionCompare(t, k, m)
			c := newChecker(m.b, k.env(m.sig))
			c.order()
			blocks := len(c.rpo)
			t.Logf("%d blocks, %d locals, %d bindings: block runs %d, reference %d; stored reference entries %d, reference %d",
				blocks, len(m.b.Locals), b, s, d, sn, dn)
			if tc.acyclic && s != blocks {
				t.Fatalf("acyclic: %d block runs for %d blocks", s, blocks)
			}
			if float64(s) > tc.maxRunRatio*float64(d) {
				t.Fatalf("%d block runs, reference %d: above %.2f of it", s, d, tc.maxRunRatio)
			}
			if float64(sn) > tc.maxStore*float64(dn) {
				t.Fatalf("%d stored reference entries, reference %d: above %.2f of it", sn, dn, tc.maxStore)
			}
		})
	}
}

// TestUnionSummaryOnly: the summary-only run, which records no
// diagnostics, does not run the E0802 pass; the reporting run does.
func TestUnionSummaryOnly(t *testing.T) {
	t.Parallel()
	k := newKit(t)
	m := unionDiamonds(k, 20, 10)
	m.validate(t)
	env := k.env(m.sig)
	env.InferBoundary, env.CollectSummaryOnly = true, true
	c := newChecker(m.b, env)
	if r := c.run(); len(r.Diags) != 0 || c.unionRuns != 0 {
		t.Fatalf("summary-only: %d diagnostics, %d block runs of the E0802 pass", len(r.Diags), c.unionRuns)
	}
	c = newChecker(m.b, k.env(m.sig))
	if r := c.run(); len(r.Diags) == 0 || c.unionRuns == 0 {
		t.Fatalf("reporting run: %d diagnostics, %d block runs of the E0802 pass", len(r.Diags), c.unionRuns)
	}
}

// unionDiamonds is n diamonds in a row over bindings error-union locals,
// one arm assigning one, the other reading another and borrowing the
// first.
func unionDiamonds(k *kit, n, bindings int) *mb {
	g := newUgen(k, 1, bindings, 4, 0, 0)
	m := g.m
	for i := range n {
		c, o := g.unions[i%bindings], g.unions[(i*7+3)%bindings]
		yes, no, join := m.block(), m.block(), m.block()
		m.branch(cp(m.local(2)), yes, no)
		m.at(yes)
		m.set(c, use(cp(m.local(1))))
		m.jump(join)
		m.at(no)
		t := m.temp(g.u)
		m.set(t, use(cp(m.local(o))))
		m.end(t)
		m.set(g.refs[i%len(g.refs)], ref(m.local(c)))
		m.jump(join)
		m.at(join)
	}
	return g.finish()
}

// unionNestedLoops is depth nested loops over bindings error-union locals,
// all read before the outermost; the innermost body assigns two thirds of
// them, reads the rest and borrows some, so new unread bits and reference
// sets travel out through every back edge.
func unionNestedLoops(k *kit, depth, bindings int) *mb {
	g := newUgen(k, 2, bindings, 4, 0, 0)
	m := g.m
	for _, c := range g.unions {
		t := m.temp(g.u)
		m.set(t, use(cp(m.local(c))))
		m.end(t)
	}
	var heads, exits []mir.BlockID
	for range depth {
		head, body, exit := m.block(), m.block(), m.block()
		m.jump(head)
		m.at(head)
		m.branch(cp(m.local(2)), body, exit)
		m.at(body)
		heads, exits = append(heads, head), append(exits, exit)
	}
	for i, c := range g.unions {
		switch i % 3 {
		case 0:
			t := m.temp(g.u)
			m.set(t, use(cp(m.local(c))))
			m.end(t)
		case 1:
			m.set(c, use(cp(m.local(1))))
			m.set(g.refs[i%len(g.refs)], ref(m.local(c)))
		default:
			m.set(c, use(cp(m.local(1))))
		}
	}
	// The innermost body loops; each loop's exit goes on to its enclosing
	// loop's head, and the outermost's leaves.
	m.jump(heads[depth-1])
	for i := depth - 1; i >= 1; i-- {
		m.at(exits[i])
		m.jump(heads[i-1])
	}
	m.at(exits[0])
	return g.finish()
}

// unionLarge is a generated body that keeps adding top-level shapes until
// its statement budget is spent.
func unionLarge(k *kit, seed uint64, nUnions, nRefs, stmts, depth int) *mb {
	g := newUgen(k, seed, nUnions, nRefs, stmts, depth)
	for g.stmts > 0 {
		g.seq(0)
	}
	return g.finish()
}
