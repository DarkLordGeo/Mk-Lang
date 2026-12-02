// Why: a callee's result or write named by a path origin B(i, path) is
// rebuilt at the call site from the argument's loans. Read narrower than the
// field, or at another level, it lets memory end under the result; read wider
// it only costs precision.
//
// What: behindOrigin and fieldBehindPath, the caller's set for B(i, *) or
// B(i, path), loanBehindPath, one loan's share of it, and argReferent, the
// type the path starts in.
//
// How: path is a run of by-value field steps taken behind the argument's
// first dereference (tag stops at the next one), so each loan of the argument
// gives behindKeep's set for it, narrowed only where the narrowing is exact.
// A loan does not say where inside its place the argument points (a shared
// reborrow `&r.inner` and a result held from `&o` keep o's loan), so a loan
// is read at the path's level only when its place has the type the path
// starts in, the argument's referent, both through any ?T: no value contains
// a value of its own type by value, and a ?T holds its T at its payload, so
// the argument then points at the whole place, or at the payload whose
// fields a split keeps (wholePlaceLoan, subplace.go, as a read in the body).
// Such a loan of a whole split root or payload keeps the set of field
// path[0] (a split holds top-level fields only), and the loan of a reference
// parameter's own referent re-tags its inner loan with the whole path, as a
// read of that path in the body does. Every other loan keeps behindKeep's
// set, with its allocator and global keeps, read as a call's value (deepOf,
// deep.go): the value may come from below the place the loan borrows.

package borrow

import (
	"mk/internal/mir"
	"mk/internal/types"
)

// behindOrigin is the caller's set for B(i, path) of an argument with loans
// src whose referent has type base (argReferent; NoType narrows nothing).
// What it reads whole, B(i, *) and every share left unnarrowed, is a value
// from any depth below the argument's referent, read as a call's value
// (deepOf).
func (c *checker) behindOrigin(st *state, src setID, path []uint32, alloc bool, base types.TypeID) setID {
	if len(path) == 0 {
		return c.deepOf(c.behindKeep(st, src, alloc))
	}
	if narrowed := c.fieldBehindPath(st, src, path, alloc, base); narrowed != emptySet {
		return narrowed
	}
	return c.deepOf(c.behindKeep(st, src, alloc))
}

// fieldBehindPath is the union over src's loans of loanBehindPath, each share
// loanBehindPath leaves whole read as a call's value (deepOf): it keeps every
// loan behindKeep(st, src, alloc) keeps.
func (c *checker) fieldBehindPath(st *state, src setID, path []uint32, alloc bool, base types.TypeID) setID {
	if src == emptySet || len(path) == 0 || base == types.NoType {
		return emptySet
	}
	out := emptySet
	for _, l := range c.sets.get(src) {
		whole := c.behindKeep(st, c.sets.of(l), alloc)
		s, narrowed := c.loanBehindPath(st, loanID(l), whole, path, base)
		if !narrowed {
			s = c.deepOf(s)
		}
		out = c.sets.unite(out, s)
	}
	return out
}

// loanBehindPath narrows whole, behindKeep's set for loan l, to what the
// place path behind l's target holds, when the argument points at the whole
// of what l borrows (its type is base); narrowed reports that it did.
func (c *checker) loanBehindPath(st *state, l loanID, whole setID, path []uint32, base types.TypeID) (s setID, narrowed bool) {
	lo := &c.loans[l]
	t := lo.target
	if t == noRoot || whole == emptySet {
		return whole, false
	}
	ri := &c.roots[t]
	if ri.allocator {
		// Behind an allocator loan is the allocator's memory, not its own
		// fields: path indexes the value read out of that memory.
		return whole, false
	}
	if ri.nfields > 0 {
		return c.splitBehindPath(st, l, whole, path[0], base)
	}
	if ri.kind == rkAbstract && ri.param != types.NoParam && int(ri.param) < len(c.params) && t == c.params[ri.param].n1 {
		if c.paramReferent(ri.param) != base {
			return whole, false
		}
		last, ok := c.paramReferentFieldType(ri.param, path)
		if !ok {
			return whole, false
		}
		return c.tagFields(whole, path, last, true, ri.param), true
	}
	return whole, false
}

// splitBehindPath is field f's set of split root t when l borrows t whole
// (or its payload) and the argument points at that whole place, behindPath's
// condition (wholePlaceLoan), with l itself when behindKeep keeps it; else
// whole. narrowed reports which.
func (c *checker) splitBehindPath(st *state, l loanID, whole setID, f uint32, base types.TypeID) (setID, bool) {
	lo := &c.loans[l]
	ri := &c.roots[lo.target]
	if lo.place == noPath {
		return whole, false
	}
	fs := c.sets.fieldSets(st.get(lo.target).fv)
	if fs == nil || int(f) >= len(fs) || ri.rest && (int(f) >= len(ri.fcar) || !ri.fcar[f]) {
		return whole, false
	}
	if !c.wholePlaceLoan(l, base) {
		return whole, false
	}
	return c.sets.meet(whole, c.sets.add(fs[f], uint32(l))), true
}

// argReferent is the type argument a points at: the element of its
// reference type (`&S`, `mut S`, through optionals), the type a path origin's
// steps start in; NoType for any other argument.
func (c *checker) argReferent(a mir.Arg) types.TypeID {
	return c.referentOf(c.body.OperandType(a.Operand))
}

// paramReferent is the type reference parameter p points at, NoType for any
// other parameter.
func (c *checker) paramReferent(p types.ParamIndex) types.TypeID {
	if int(p) >= len(c.roots) {
		return types.NoType
	}
	return c.referentOf(c.roots[p].typ)
}

// referentOf is the element of reference type t through optionals, NoType
// when t is no reference.
func (c *checker) referentOf(t types.TypeID) types.TypeID {
	if t == types.NoType {
		return types.NoType
	}
	for c.tab.Kind(t) == types.KOptional {
		t = c.tab.Get(t).Elem
	}
	if k := c.tab.Kind(t); k != types.KRef && k != types.KMut {
		return types.NoType
	}
	return c.tab.Get(t).Elem
}

// paramReferentFieldType is the type of field path inside the referent of
// reference parameter p (`&S`, `mut S`, through optionals), the type a read
// of that path in the body tags with; false for any other parameter.
func (c *checker) paramReferentFieldType(p types.ParamIndex, path []uint32) (types.TypeID, bool) {
	cur := c.paramReferent(p)
	if cur == types.NoType {
		return types.NoType, false
	}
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
