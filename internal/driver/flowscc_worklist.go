// Why: an SCC's inferred summaries settle only after every member has seen
// its callees' latest summaries; rounds that recompute every member from
// the previous round's values cost members times rounds, and a ring of n
// members needs about n rounds.
//
// What: sccFixpoint, the Gauss-Seidel solver of one SCC's monotone system
// (each member recomputed from the latest values, and only when a member
// it read has changed), sccJacobi, which switches it to rounds for the
// equivalence tests, and sccEvals, the count of member evaluations.
//
// How: a dirty flag per member, swept in member order until none is set;
// each evaluation records the members it reads, and a member whose value
// changes marks dirty every member whose last evaluation read it. Every
// value only grows and the system is monotone, so the sweep ends at the
// fixpoint the rounds reach.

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
