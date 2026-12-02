// Why: solve runs again, after a growth of allocStored or of the flows, only
// the blocks that read what grew; that must settle every block entry where
// running every reached block settles it.
// What: checkMode (a check with a solve mode), solveCompare, sameSolve (mb.check's equivalence),
// TestSolveStaleEqualsAll, TestSolveStaleShapes and TestSolveStaleCounts.
// How: checks each body in the stale mode (the checker's) and the all mode
// (the reference) and compares the whole Result and every block entry by
// content, with one set per root (whole) and without, plain and with
// summary inference; the none mode (no block runs again) differs from all
// on the shapes of solvedeps_shapes_test.go, so they are bodies whose
// verdict the runs again decide.

package borrow

import (
	"reflect"
	"slices"
	"testing"

	"mk/internal/mir"
)

// checkMode is Check with solve mode mode, with one set per root when
// whole; it returns the result and the checker that made it.
func checkMode(m *mb, env *Env, mode solveMode, whole bool) (*Result, *checker) {
	c := newChecker(m.b, env)
	c.solveMode, c.whole = mode, whole
	res := c.run()
	if c.remnant && !whole {
		c = newChecker(m.b, env)
		c.solveMode, c.whole = mode, true
		res = c.run()
	}
	return res, c
}

// solveRun is one comparison's counts.
type solveRun struct {
	sensitive          bool // the none mode differs from all
	stale, all, reruns int  // solve block runs; blocks run again (stale)
}

// solveCompare checks m with env in the stale and all modes, whole or not,
// and fails on any difference.
func solveCompare(t testing.TB, m *mb, env func() *Env, whole bool) solveRun {
	t.Helper()
	ref, rc := checkMode(m, env(), solveAll, whole)
	got, gc := checkMode(m, env(), solveStale, whole)
	if !reflect.DeepEqual(got, ref) {
		t.Fatalf("whole=%v: results differ:\n%v\nreference:\n%v", whole, got.Diags, ref.Diags)
	}
	want := stateDump(rc)
	if d := stateDump(gc); d != want {
		t.Fatalf("whole=%v: block entries differ:\n%s\nreference:\n%s", whole, d, want)
	}
	none, nc := checkMode(m, env(), solveNone, whole)
	return solveRun{sensitive: !reflect.DeepEqual(none, ref) || stateDump(nc) != want,
		stale: gc.solveRuns, all: rc.solveRuns, reruns: gc.deps.reruns}
}

// solveEnvs are the environments a body is compared under: the plain check
// and the summary inference.
func solveEnvs(m *mb) []func() *Env {
	return []func() *Env{
		func() *Env { return m.k.env(m.sig) },
		func() *Env { e := m.k.env(m.sig); e.InferBoundary = true; return e },
	}
}

// sameSolve fails unless m checks to r, and the stale and the all modes
// give the same result and block entries.
func (m *mb) sameSolve(t testing.TB, r *Result) {
	t.Helper()
	ref, _ := checkMode(m, m.k.env(m.sig), solveAll, false)
	if !reflect.DeepEqual(r, ref) {
		t.Fatalf("result differs from the all mode's:\n%v\nreference:\n%v", r.Diags, ref.Diags)
	}
	solveCompare(t, m, func() *Env { return m.k.env(m.sig) }, false)
}

// TestSolveStaleEqualsAll: on the generated bodies, the long ones included,
// every block entry and the whole result of the stale mode equal the all
// mode's, plain and with summary inference, whole and not; stale never runs
// more blocks.
func TestSolveStaleEqualsAll(t *testing.T) {
	t.Parallel()
	checks, sr, ar := 0, 0, 0
	for _, data := range scaleSeeds(t) {
		k := newKit(t)
		m := genBody(k, data)
		if m.b.Validate(k.mirEnv(m.sig)) != nil {
			continue
		}
		for _, env := range solveEnvs(m) {
			for _, whole := range []bool{false, true} {
				r := solveCompare(t, m, env, whole)
				if r.stale > r.all {
					t.Fatalf("%d block runs, reference %d", r.stale, r.all)
				}
				checks++
				sr, ar = sr+r.stale, ar+r.all
			}
		}
	}
	if checks < 1600 {
		t.Fatalf("only %d checks", checks)
	}
	t.Logf("%d checks: block runs %d, reference %d", checks, sr, ar)
}

// TestSolveStaleShapes: on every shape the stale mode settles where the all
// mode does, in every environment, whole and not; the none mode settles
// elsewhere in the plain check (so the shape tests the runs again), and the
// stale mode runs fewer blocks than the all mode.
func TestSolveStaleShapes(t *testing.T) {
	t.Parallel()
	for _, sh := range solveShapes {
		t.Run(sh.name, func(t *testing.T) {
			k := newKit(t)
			m := sh.build(k)
			m.validate(t)
			for i, env := range solveEnvs(m) {
				for _, whole := range []bool{false, true} {
					r := solveCompare(t, m, env, whole)
					if i == 0 && !whole && !r.sensitive {
						t.Fatal("the none mode settles where the all mode does: the shape tests nothing")
					}
					if r.reruns == 0 || r.stale >= r.all {
						t.Fatalf("env %d whole=%v: %d blocks run again, %d block runs, reference %d", i, whole, r.reruns, r.stale, r.all)
					}
				}
			}
		})
	}
}

// TestSolveStaleCounts: on large shapes, 300 arenas each read then stored
// into with 20 plain blocks after it, 100 walked ones and 40 spawn rounds
// per clause kind (`*q into p`, `x into p`, declared and inferred),
// the stale mode runs at most the given fraction of the all mode's block
// runs; the counts are logged.
func TestSolveStaleCounts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		build func(k *kit) *mb
		max   float64
	}{
		{"arenas read", func(k *kit) *mb { return arenaReadThenStore(k, 300, 20, true) }, 0.6},
		{"arenas walked", func(k *kit) *mb { return arenaWalkThenStore(k, 100) }, 0.7},
		{"spawn rounds", func(k *kit) *mb { return spawnThenStore(k, 40, true, true) }, 0.85},
		{"inferred spawn rounds", func(k *kit) *mb { return spawnThenStoreBy(k, 40, true, true, true) }, 0.85},
		{"spawn into rounds", func(k *kit) *mb { return spawnIntoThenStore(k, 40, true, false) }, 0.85},
		{"inferred spawn into rounds", func(k *kit) *mb { return spawnIntoThenStore(k, 40, true, true) }, 0.85},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := newKit(t)
			m := tc.build(k)
			m.validate(t)
			r := solveCompare(t, m, func() *Env { return k.env(m.sig) }, false)
			t.Logf("%d blocks: solve block runs %d, reference %d; %d blocks run again", len(m.b.Blocks), r.stale, r.all, r.reruns)
			if float64(r.stale) > tc.max*float64(r.all) {
				t.Fatalf("%d block runs, reference %d: above %.2f of it", r.stale, r.all, tc.max)
			}
		})
	}
}

// TestSolveFlowWalkUsers: a flow walk taken from its cache reads no
// allocStored entry, so every block that applied a flow, the spawn and the
// cell's Put among them, is recorded as a walk user, and a growth of any
// allocator's contents marks each of them stale.
func TestSolveFlowWalkUsers(t *testing.T) {
	t.Parallel()
	k := newKit(t)
	m := spawnWalkThenStore(k, 2)
	m.validate(t)
	c := newChecker(m.b, k.env(m.sig))
	c.run()
	want := map[mir.BlockID]bool{}
	for b := range m.b.Blocks {
		if tm := &m.b.Blocks[b].Term; tm.Kind == mir.TermCall && tm.Callee.Kind == mir.CallDirect &&
			(tm.Callee.Fn.Item == k.item("Put") || tm.Callee.Fn.Item == k.item("FeedArena")) {
			want[mir.BlockID(b)] = true
		}
	}
	if len(want) != 4 {
		t.Fatalf("%d blocks spawn or put, want 4", len(want))
	}
	for b := range want {
		if !slices.Contains(c.deps.walk, b) {
			t.Fatalf("block %d applies a flow but is no walk user %v", b, c.deps.walk)
		}
	}
	for r := range c.roots {
		if !c.roots[r].allocator || c.roots[r].kind == rkAbstract {
			continue
		}
		clear(c.deps.stale)
		c.grewAlloc(rootID(r))
		for b := range want {
			if !c.deps.stale[b] {
				t.Fatalf("a growth of allocator root %d leaves walk user %d not stale", r, b)
			}
		}
	}
}
