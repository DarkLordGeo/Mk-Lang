// Why: a function's Signature.SharedBeforeFail (the type parameters at which
// an instance may hand its caller back bytes it changed through a cell) is
// computed by the borrow check of its body from its callees' values, so a
// recursive group must settle the values together before any member's
// verdict is final, and a reused unit must find the values of the same-module
// functions it calls settled before its reads are judged.
//
// What: sharedWork (one SCC's working values and their accessor, of),
// solveSharedBeforeFail (the least fixpoint of a self-loop group's generic
// members), stage7Read (the reads a unit's lookup leaves to stage 7) and
// mergeSortedU32.
//
// How: the fixpoint runs borrow with CollectSummaryOnly over the generic
// members, each reading the others' working values (sccFixpoint), and the
// values only grow, so it settles at the least fixpoint; a member with no
// generics has none. Stage 7 publishes the values when the group's
// verification ends, before its callers start.

package driver

import (
	"slices"

	"mk/internal/borrow"
	"mk/internal/iface"
	"mk/internal/types"
)

// sharedWork is one SCC's working SharedBeforeFail values while stage 7
// solves it: cur holds the generic members of a self-loop group, index their
// positions for sccFixpoint, and read, during an evaluation, notes the
// members it consults.
type sharedWork struct {
	items *types.Items
	cur   map[types.ItemID][]uint32
	index map[types.ItemID]int
	read  func(int)
}

// of is Env.SharedBeforeFail: a member's working value, any other
// function's published one (its group returned before this one started).
func (sw *sharedWork) of(id types.ItemID) []uint32 {
	if v, ok := sw.cur[id]; ok {
		if sw.read != nil {
			sw.read(sw.index[id])
		}
		return v
	}
	if fd, ok := sw.items.Get(id).Decl.(*types.FuncDecl); ok {
		return fd.Sig.SharedBeforeFail
	}
	return nil
}

// solveSharedBeforeFail settles the SharedBeforeFail of g's generic members
// when g has a self-loop: each member's value is computed by a borrow check
// of its body (CollectSummaryOnly, with the boundary inputs step 3 uses)
// from the others' working values, from empty upward, until none grows.
// A group with no self-loop calls no member of its own, so step 3's check
// computes its one value from published ones.
func (b *build) solveSharedBeforeFail(g *sccGroup, privCallee func(types.ItemID) *types.BoundarySummary, curBoundary map[types.ItemID]*types.BoundarySummary) *sharedWork {
	w := b.w
	sw := &sharedWork{items: w.items, cur: map[types.ItemID][]uint32{}, index: map[types.ItemID]int{}}
	if !g.selfLoop {
		return sw
	}
	var gen []*sccNode
	for _, u := range g.members {
		if u.verifiedEarly || u.hasDraftErr || u.draft.mb == nil {
			continue
		}
		if fd, ok := u.it.Decl.(*types.FuncDecl); ok && len(fd.Sig.Generics) > 0 {
			sw.index[u.id] = len(gen)
			sw.cur[u.id] = nil
			gen = append(gen, u)
		}
	}
	if len(gen) == 0 {
		return sw
	}
	next := make([][]uint32, len(gen))
	sccFixpoint(len(gen), func(i int, read func(int)) {
		u := gen[i]
		env := w.borrowEnv(u.draft.in, u.it)
		env.PrivateCallee = privCallee
		env.CollectSummaryOnly = true
		env.SharedBeforeFail = sw.of
		if u.pending {
			env.InferBoundary = true
			if bs := curBoundary[u.id]; bs != nil {
				env.MustEndOnSuccess = bs.MustEndOnSuccess
			}
		}
		sw.read = read
		res := borrow.Check(u.draft.mb, env)
		sw.read = nil
		next[i] = mergeSortedU32(sw.cur[u.id], res.SharedBeforeFail)
	}, func(i int) bool {
		id := gen[i].id
		changed := !slices.Equal(sw.cur[id], next[i])
		sw.cur[id] = next[i]
		return changed
	})
	return sw
}

// stage7Read reports whether read r of unit self, whose sidecar is pur,
// waits for stage 7 rather than the unit's stage-6 lookup: a private flow,
// or the signature of the unit itself or of a same-module function it calls
// or names (pur.LocalDeps), whose SharedBeforeFail stage 7 publishes only
// once that function's group is solved. tryReuseSCCGroup judges these after
// the groups they read have returned.
func stage7Read(r types.Read, self types.Key, pur *iface.PrivateUnitRecord) bool {
	switch r.Kind {
	case types.ReadPrivateFlow:
		return true
	case types.ReadSignature:
		return r.Key == self || pur != nil && slices.Contains(pur.LocalDeps, r.Key)
	}
	return false
}

// mergeSortedU32 is the sorted union of two sorted, duplicate-free lists.
func mergeSortedU32(a, b []uint32) []uint32 {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	out := append(slices.Clone(a), b...)
	slices.Sort(out)
	return slices.Compact(out)
}
