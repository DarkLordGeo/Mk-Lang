// Why: a callee's result or write named by a path origin B(i, path) is
// rebuilt at the call site from the argument's loans. Read narrower than the
// field, or at another level, it lets memory end under the result; read wider
// it only costs precision.
//
// What: behindOrigin and fieldBehindPath, the caller's set for B(i, *) or
// B(i, path), and loanBehindPath, one loan's share of it.
//
// How: path is a run of by-value field steps taken behind the argument's
// first dereference (tag stops at the next one), so each loan of the argument
// gives behindKeep's set for it, narrowed only where the narrowing is exact: a
// loan of a whole split root or payload keeps the set of field path[0] (a
// split holds top-level fields only), and the loan of a reference parameter's
// own referent re-tags its inner loan with the whole path, as a read of that
// path in the body does. A loan of a field, an element, an allocator or any
// other node keeps behindKeep's set, with its allocator and global keeps.

package borrow

import "mk/internal/types"

func (c *checker) behindOrigin(st *state, src setID, path []uint32, alloc bool) setID {
	if len(path) == 0 {
		return c.behindKeep(st, src, alloc)
	}
	if narrowed := c.fieldBehindPath(st, src, path, alloc); narrowed != emptySet {
		return narrowed
	}
	return c.behindKeep(st, src, alloc)
}

// fieldBehindPath is the union over src's loans of loanBehindPath: a subset
// of behindKeep(st, src, alloc) that keeps every loan behindKeep keeps.
func (c *checker) fieldBehindPath(st *state, src setID, path []uint32, alloc bool) setID {
	if src == emptySet || len(path) == 0 {
		return emptySet
	}
	out := emptySet
	for _, l := range c.sets.get(src) {
		whole := c.behindKeep(st, c.sets.of(l), alloc)
		out = c.sets.unite(out, c.loanBehindPath(st, loanID(l), whole, path))
	}
	return out
}

// loanBehindPath narrows whole, behindKeep's set for loan l, to what the
// place path behind l's target holds.
func (c *checker) loanBehindPath(st *state, l loanID, whole setID, path []uint32) setID {
	lo := &c.loans[l]
	t := lo.target
	if t == noRoot || whole == emptySet {
		return whole
	}
	ri := &c.roots[t]
	if ri.allocator {
		// Behind an allocator loan is the allocator's memory, not its own
		// fields: path indexes the value read out of that memory.
		return whole
	}
	if ri.nfields > 0 {
		return c.splitBehindPath(st, l, whole, path[0])
	}
	if ri.kind == rkAbstract && ri.param != types.NoParam && int(ri.param) < len(c.params) && t == c.params[ri.param].n1 {
		last, ok := c.paramReferentFieldType(ri.param, path)
		if !ok {
			return whole
		}
		return c.tagFields(whole, path, last, true, ri.param)
	}
	return whole
}

// splitBehindPath is field f's set of split root t when l borrows t whole
// (or its payload), behindPath's condition, with l itself when behindKeep
// keeps it; else whole.
func (c *checker) splitBehindPath(st *state, l loanID, whole setID, f uint32) setID {
	lo := &c.loans[l]
	ri := &c.roots[lo.target]
	if lo.place == noPath {
		return whole
	}
	fs := c.sets.fieldSets(st.get(lo.target).fv)
	if fs == nil || int(f) >= len(fs) || ri.rest && (int(f) >= len(ri.fcar) || !ri.fcar[f]) {
		return whole
	}
	pi := c.paths.get(lo.place)
	if k, _, _ := fieldKey(pi); k != keyPayload && (k != keyWhole || len(pi.steps) != 0) {
		return whole
	}
	return c.sets.meet(whole, c.sets.add(fs[f], uint32(l)))
}

// paramReferentFieldType is the type of field path inside the referent of
// reference parameter p (`&S`, `mut S`, through optionals), the type a read
// of that path in the body tags with; false for any other parameter.
func (c *checker) paramReferentFieldType(p types.ParamIndex, path []uint32) (types.TypeID, bool) {
	if int(p) >= len(c.roots) {
		return types.NoType, false
	}
	t := c.roots[p].typ
	for c.tab.Kind(t) == types.KOptional {
		t = c.tab.Get(t).Elem
	}
	if k := c.tab.Kind(t); k != types.KRef && k != types.KMut {
		return types.NoType, false
	}
	cur := c.tab.Get(t).Elem
	for _, f := range path {
		if k := c.tab.Kind(cur); k != types.KNamed && k != types.KRecord {
			return types.NoType, false
		}
		ft, ok := c.fieldTypeAt(cur, f)
		if !ok {
			return types.NoType, false
		}
		cur = ft
	}
	return cur, true
}
