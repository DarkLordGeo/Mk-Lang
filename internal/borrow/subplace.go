// Why: a reference holds the loans of the place it was taken from, not where
// inside that place it points: `&ro.inner` and a result held from a callee
// that returns `&o.inner` keep o's loan, and `&q.inner` of a parameter keeps
// q's. Read at the loaned place's own level, a field step behind such a
// reference names a sibling of the part it points at (o.a for o.inner.r), so
// memory may end under the value read.
//
// What: wholePlaceLoan, whether a loan of a split root is read at the path's
// level (behindPath, splitBehindPath), subplaceInner, the inner loans tag
// leaves whole, and optionalPayload, the type both compare.
//
// How: no value holds a value of its own type by value, and a ?T holds its
// one T inline, at its payload, the value a split ?T keeps field sets for
// (shapeOf). So a reference whose referent has the loaned place's type, both
// taken through any ?T, points at the whole place or at that payload, and a
// field step behind it is a field of that place. A reference with any other
// referent points into the place, at a part the loan does not name: its split
// root's loan is read whole (behindKeep), and a reference parameter's inner
// loan stays untagged, B(i, *), when the parameter's referent is not the type
// the tagged path starts in. An E!T is compared as it is: its error may hold
// a T of its own.

package borrow

import "mk/internal/types"

// wholePlaceLoan reports whether loan l borrows a whole split root or its
// payload, with no other projection, and a reference whose referent has type
// base points at that whole place, or at its payload when the place is a ?T;
// false when base is NoType.
func (c *checker) wholePlaceLoan(l loanID, base types.TypeID) bool {
	lo := &c.loans[l]
	if lo.place == noPath || base == types.NoType {
		return false
	}
	pi := c.paths.get(lo.place)
	if k, _, _ := fieldKey(pi); k != keyPayload && (k != keyWhole || len(pi.steps) != 0) {
		return false
	}
	return c.optionalPayload(pi.typ()) == c.optionalPayload(base)
}

// subplaceInner is the set of untagged inner loans in s of reference
// parameters whose referent is not base, the type a tagged path starts in,
// both through any ?T: the path then starts inside the referent, so a tag
// read from the referent would name another field.
func (c *checker) subplaceInner(s setID, base types.TypeID) setID {
	if base == types.NoType {
		return emptySet
	}
	base = c.optionalPayload(base)
	var out []uint32
	for _, l := range c.sets.get(s) {
		lo := &c.loans[l]
		if !lo.abstract || !lo.inner || lo.tag != nil {
			continue
		}
		if pr := c.paramReferent(lo.param); pr != types.NoType && c.optionalPayload(pr) != base {
			out = append(out, l)
		}
	}
	if len(out) == 0 {
		return emptySet
	}
	return c.sets.fromUnsorted(out)
}

// optionalPayload is t through any ?T, NoType for NoType.
func (c *checker) optionalPayload(t types.TypeID) types.TypeID {
	for t != types.NoType && c.tab.Kind(t) == types.KOptional {
		t = c.tab.Get(t).Elem
	}
	return t
}
