// Why: a reference holds the loans of the place it was taken from, not where
// inside that place it points: `&ro.inner` and a result held from a callee
// that returns `&o.inner` keep o's loan, and `&q.inner` of a parameter keeps
// q's. Read at the loaned place's own level, a field step behind such a
// reference names a sibling of the part it points at (o.a for o.inner.r), so
// memory may end under the value read. A parameter's inner loan has no level
// of its own: p#2 holds it, so it stands for every value below the referent,
// and a field step read behind it is a field of one of them, not of the
// referent (q.nx's H is another H than *q).
//
// What: wholePlaceLoan, whether a loan of a split root is read at the path's
// level (behindPath, splitBehindPath); subplaceInner, the inner loans tag
// leaves whole; optionalPayload, the type both compare; and the level rule of
// a read (valueH, splitRead, a shared reborrow through two derefs,
// pathHeldTagged): referentParam, behindTagged, tagBehind and tagReferent,
// which inner loans a read tags at all.
//
// How: the level rule. A tagged inner loan B(i, path) names what the field
// path holds in parameter i's referent, p#1. Only p.outer (or p.outerA)
// targets p#1, and p#1 holds p.inner as the loans of the referent's fields:
// a read tags p's untagged inner loan in the share of behind that p's own
// first-level loan gives, and in no other. Behind p.inner, behind a tagged
// inner loan, and behind a local's loan (a copy `c := *t` holds p.inner
// whatever level t points at) the inner loan read stays untagged, B(i, *), as
// a call site re-tags only behind the loan of the parameter's referent
// (loanBehindPath). A root holding both p.outer and p.inner (a `var cur`
// after a join) gives both: the tagged loan and the untagged one.
//
// The type rule. No value holds a value of its own type by value, and a ?T
// holds its one T inline, at its payload, the value a split ?T keeps field
// sets for (shapeOf). So a reference into a place whose referent has the
// place's type, both taken through any ?T, points at the whole place or at
// that payload, and a field step behind it is a field of that place. A
// reference with any other referent points into the place, at a part the
// loan does not name: its split root's loan is read whole (behindKeep), and a
// reference parameter's inner loan stays untagged, B(i, *), when the
// parameter's referent is not the type the tagged path starts in. An E!T is
// compared as it is.
//
// Both rules read the loans a reference holds, not how it was made. A
// borrow or a reborrow holds the loan of a place only when it points into
// it. A call's result holds what its flow gives, and a flow from p covers
// B(p): a declared `from p`, or the automatic source of a result that refers
// to p's referent type, holds p's loans whatever the callee returned below
// p's referent. So a call's result, and what a call stores, holds with a
// reference parameter's loan of its referent that parameter's inner loan
// when the referent's type can reach a value of its own type (deepOf,
// deep.go): a read behind it is a read below the referent as well as at it,
// and the level rule tags only the first. A local's loan of a whole split
// root or payload whose type can reach a value of its own type gets a deep
// twin there, the same borrow that wholePlaceLoan never narrows: the result
// holds both, so a field read behind it keeps the original's field set at
// the place's level and the whole place below it.

package borrow

import "mk/internal/types"

// wholePlaceLoan reports whether loan l borrows a whole split root or its
// payload, with no other projection, and a reference whose referent has type
// base points at that whole place, or at its payload when the place is a ?T;
// false when base is NoType.
func (c *checker) wholePlaceLoan(l loanID, base types.TypeID) bool {
	lo := &c.loans[l]
	if lo.place == noPath || lo.deep || base == types.NoType {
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

// referentParam is the parameter whose referent, p#1 (or its allocator part
// p#1A), loan l targets: p.outer or p.outerA. NoParam for every other loan,
// p.inner and the tagged inner loans (p#2, p#A, an isolated field node)
// among them.
func (c *checker) referentParam(l loanID) types.ParamIndex {
	lo := &c.loans[l]
	if !lo.abstract || lo.inner || lo.target == noRoot || lo.param == types.NoParam || int(lo.param) >= len(c.params) {
		return types.NoParam
	}
	if pi := &c.params[lo.param]; pi.carrier && (lo.target == pi.n1 || lo.target == pi.n1A) {
		return lo.param
	}
	return types.NoParam
}

// behindTagged is what a read of path p yields behind the loans h holds:
// behind(h), with the level rule's tags (tagBehind).
func (c *checker) behindTagged(st *state, h setID, p pathID) setID {
	return c.tagBehind(st, h, p, emptySet)
}

// tagBehind is the level rule: behindKeep's set for the loans of h, the share
// of parameter q's first-level loan with q's untagged inner loan tagged with
// p's field path (tagReferent), every other share kept as it is, its inner
// loans untagged; out (behindPath's narrowed sets) joins it as it is.
func (c *checker) tagBehind(st *state, h setID, p pathID, out setID) setID {
	rest := h
	var first []uint32
	for _, l := range c.sets.get(h) {
		if c.referentParam(loanID(l)) != types.NoParam {
			first = append(first, l)
		}
	}
	for _, l := range first {
		rest = c.sets.minus(rest, c.sets.of(l))
	}
	out = c.sets.unite(out, c.behind(st, rest))
	for _, l := range first {
		s := c.behind(st, c.sets.of(l))
		out = c.sets.unite(out, c.tagReferent(s, c.loans[l].param, p))
	}
	return out
}

// tagReferent is s with parameter q's untagged inner loan, the one p#1 holds,
// tagged with p's field path (tag, which keeps the type rule). Another
// parameter's inner loan in s is one the body stored into q's referent, at no
// level of q's, and stays as it is.
func (c *checker) tagReferent(s setID, q types.ParamIndex, p pathID) setID {
	in := c.params[q].innerSet
	if !c.sets.has(s, uint32(c.params[q].inner)) {
		return s
	}
	return c.sets.unite(c.sets.minus(s, in), c.tag(in, p))
}
