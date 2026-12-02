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
// parameter: H(x) is a direct flow `x into p`, and B(q, *) and B(q, path)
// are each a flow `*q into p`, which reads the whole of B(q) (flowBehind):
// what q's referent holds along path is part of it.
// Static and global origins carry only static loans, which no task can
// outlive, so they record nothing. A flow is keyed by its block, its write's
// index and its origin (boundaryFlowAt), so a call that is reached again
// grows the flows it recorded.

package borrow

import (
	"mk/internal/mir"
	"mk/internal/types"
)

// boundaryFlowSite names one flow of a boundary write: the call's block,
// the write's index in Writes and the origin it stores.
type boundaryFlowSite struct {
	b      mir.BlockID
	write  int
	origin uint32
}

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
	for wi, wd := range bs.Writes {
		into := wd.Param
		if into == types.NoParam || into == sp || int(into) > len(entryH) {
			continue
		}
		p := entryH[into-1]
		record := func(id uint32) {
			k := boundaryFlowSite{ctx.b, wi, id}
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
			if c.boundaryFlowAt == nil {
				c.boundaryFlowAt = map[boundaryFlowSite]int{}
			}
			j, ok := c.boundaryFlowAt[k]
			if !ok {
				f := taskFlow{scope: scope, helper: helper, at: ctx.span, b: ctx.b, from: from, into: into,
					direct: direct, callee: callee}
				if !direct {
					f.alloc = !c.allocReferent(args[from-1])
				}
				j = len(c.taskFlows)
				c.boundaryFlowAt[k] = j
				c.taskFlows = append(c.taskFlows, f)
			}
			f := &c.taskFlows[j]
			if nq, np := c.sets.unite(f.q, q), c.sets.unite(f.p, p); nq != f.q || np != f.p {
				f.q, f.p = nq, np
				c.taskFlowGrew = true
				c.grewFlow(j)
			}
			touched = append(touched, j)
		}
		wd.Shared.ForEach(record)
		wd.Exclusive.ForEach(record)
	}
	return touched
}
