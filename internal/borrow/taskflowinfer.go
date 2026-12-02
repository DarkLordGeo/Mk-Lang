// Why: a private function whose flows are inferred declares no `*q into p`
// or `x into p` clause; its stores live in its boundary summary's Writes,
// which a synchronous call applies through applyBoundaryWrites. Spawned as a
// task, or reached by a call that passes a scope, such a callee stores while
// the parent runs on, so its stores must be recorded as task flows exactly
// as declared clauses are: applied once at the spawn, a later send into a
// channel the task reads would never reach the place it writes.
//
// What: noteBoundaryTaskFlows, the task flows of a callee's inferred
// boundary writes.
//
// How: each write W(p, path) <- origins becomes one flow per origin of a
// parameter: H(x) is a direct flow `x into p`, B(q, *) a flow `*q into p`
// and B(q, path) the same flow with B(q) narrowed along path (flowBehind).
// Static and global origins carry only static loans, which no task can
// outlive, so they record nothing. The flows are keyed by their position
// among the boundary's writes, in a key range of their own, so a call that
// is reached again grows the flows it recorded.

package borrow

import (
	"slices"

	"mk/internal/mir"
	"mk/internal/types"
)

// boundaryFlowKey is the first siteKey index of the flows recorded from a
// boundary summary's writes; the declared clauses use the indices below it.
const boundaryFlowKey = 1 << 28

// noteBoundaryTaskFlows records the task flows of fv's boundary writes at
// call t, as noteTaskFlows does for declared clauses, and returns touched
// with the flows it recorded or grew appended.
func (c *checker) noteBoundaryTaskFlows(ctx *stmtCtx, t *mir.Terminator, fv *flowView, entryH []setID,
	scope rootID, sp types.ParamIndex, helper bool, touched []int) []int {
	bs := fv.boundary
	if bs == nil {
		return touched
	}
	args := c.body.Args[t.Args.Start:t.Args.End()]
	var callee *types.Signature
	if c.env.Callee != nil {
		if t.Callee.Kind == mir.CallDirect {
			callee = c.env.Callee(t.Callee.Fn.Item)
		} else if item := c.indirectCalleeItem(t); item != types.NoItem {
			callee = c.env.Callee(item)
		}
	}
	n := uint32(0)
	for _, wd := range bs.Writes {
		into := wd.Param
		if into == types.NoParam || into == sp || int(into) > len(entryH) {
			continue
		}
		p := entryH[into-1]
		record := func(id uint32) {
			k := siteKey{ctx.b, boundaryFlowKey + n}
			n++
			if p == emptySet || id < types.NumFixedOrigins {
				return
			}
			orig := bs.Origin(id)
			from := orig.Param
			if from == types.NoParam || int(from) > len(entryH) {
				return
			}
			direct := orig.Kind == types.OriginHeld
			if !direct && !c.storesLoans(t, fv, from) {
				return
			}
			q := entryH[from-1]
			if q == emptySet {
				return
			}
			if c.taskFlowAt == nil {
				c.taskFlowAt = map[siteKey]int{}
			}
			j, ok := c.taskFlowAt[k]
			if !ok {
				f := taskFlow{scope: scope, helper: helper, at: ctx.span, b: ctx.b, from: from, into: into,
					direct: direct, callee: callee}
				if !direct {
					f.alloc = !c.allocReferent(args[from-1])
					if orig.Kind == types.OriginBehindPath {
						f.path = slices.Clone(orig.Path)
					}
				}
				j = len(c.taskFlows)
				c.taskFlowAt[k] = j
				c.taskFlows = append(c.taskFlows, f)
			}
			f := &c.taskFlows[j]
			if nq, np := c.sets.unite(f.q, q), c.sets.unite(f.p, p); nq != f.q || np != f.p {
				f.q, f.p = nq, np
				c.taskFlowGrew = true
			}
			touched = append(touched, j)
		}
		wd.Shared.ForEach(record)
		wd.Exclusive.ForEach(record)
	}
	return touched
}
