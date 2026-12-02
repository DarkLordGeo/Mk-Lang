// Why: an SCC's inferred summaries settle only after every member has seen
// its callees' latest summaries; rounds that recompute every member from
// the previous round's values cost members times rounds, and a ring of n
// members needs about n rounds.
//
// What: sccFixpoint, the Gauss-Seidel solver of one SCC's monotone system
// (each member recomputed from the latest values, and only when a member
// it read has changed); sccFixpointExact, the same for a system whose step
// may report itself non-monotone, settling where rounds settle; sccJacobi,
// which switches both to rounds for the equivalence tests; sccEvals and
// sccFallbacks, the counts of member evaluations and of sweeps redone by
// rounds.
//
// How: a dirty flag per member, swept in member order until none is set;
// each evaluation records the members it reads, and a member whose value
// changes marks dirty every member whose last evaluation read it. While
// every step is monotone, the sweep's last evaluation of each member read
// the settled values, so the sweep ends at the least fixpoint, which the
// rounds reach too: their values stay below it, so none of their steps is
// non-monotone either. When a step reported itself non-monotone (a
// summary merged over its row budget is smaller than a finer input would
// give, and which members merge depends on the visiting order),
// sccFixpointExact restores the start values and solves by rounds.

package driver

import (
	"slices"
	"sync/atomic"
)

// sccJacobi makes sccFixpoint run rounds: every member evaluated from the
// previous round's values, all committed together, until a round changes
// nothing. Tests only: the reference of TestSCCGaussSeidelEqualsJacobi.
var sccJacobi bool

// sccEvals counts the member evaluations of every sccFixpoint (tests read
// it).
var sccEvals atomic.Int64

// sccFixpoint solves one SCC of n members. eval(i, read) computes member
// i's next value from the current values, calling read(j) for every member
// j whose value it consults; commit(i) installs that value and reports
// whether it changed. It returns the number of evaluations.
func sccFixpoint(n int, eval func(i int, read func(j int)), commit func(i int) bool) int {
	evals := sccSolve(n, sccJacobi, eval, commit)
	sccEvals.Add(int64(evals))
	return evals
}

// sccFallbacks counts the sccFixpointExact sweeps redone by rounds (tests
// read it).
var sccFallbacks atomic.Int64

// sccFixpointExact is sccFixpoint for a system whose step may be
// non-monotone: eval reports true when the value it computed is not
// above what a smaller input would give. When an evaluation of the sweep
// did, reset restores every member's start value and the system is solved
// again by rounds, so the result is the rounds' exactly. It returns the
// number of evaluations.
func sccFixpointExact(n int, eval func(i int, read func(j int)) bool, commit func(i int) bool, reset func()) int {
	evals, rounds := sccSolveExact(n, sccJacobi, eval, commit, reset)
	sccEvals.Add(int64(evals))
	if rounds > 0 {
		sccFallbacks.Add(1)
	}
	return evals
}

// sccSolveExact is sccFixpointExact, by rounds when jacobi is set. It
// returns the evaluations and, of them, those of the rounds redone after a
// non-monotone step (0 when the sweep stood).
func sccSolveExact(n int, jacobi bool, eval func(i int, read func(j int)) bool, commit func(i int) bool, reset func()) (int, int) {
	nonMonotone := false
	step := func(i int, read func(j int)) {
		if eval(i, read) {
			nonMonotone = true
		}
	}
	evals := sccSolve(n, jacobi, step, commit)
	if jacobi || !nonMonotone {
		return evals, 0
	}
	reset()
	rounds := sccSolve(n, true, step, commit)
	return evals + rounds, rounds
}

// sccSolve is sccFixpoint, by rounds when jacobi is set.
func sccSolve(n int, jacobi bool, eval func(i int, read func(j int)), commit func(i int) bool) int {
	evals := 0
	if jacobi {
		for changed := true; changed; {
			changed = false
			for i := range n {
				eval(i, func(int) {})
				evals++
			}
			for i := range n {
				if commit(i) {
					changed = true
				}
			}
		}
		return evals
	}
	dirty := make([]bool, n)
	for i := range dirty {
		dirty[i] = true
	}
	reads := make([][]int, n)
	for pending := n; pending > 0; {
		for i := range n {
			if !dirty[i] {
				continue
			}
			dirty[i] = false
			pending--
			reads[i] = reads[i][:0]
			eval(i, func(j int) {
				if !slices.Contains(reads[i], j) {
					reads[i] = append(reads[i], j)
				}
			})
			evals++
			if !commit(i) {
				continue
			}
			for k := range n {
				if !dirty[k] && slices.Contains(reads[k], i) {
					dirty[k] = true
					pending++
				}
			}
		}
	}
	return evals
}
