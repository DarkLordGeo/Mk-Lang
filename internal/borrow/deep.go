// Why: a call hands back what its callee made from its arguments. A
// reference held from p's argument may point at the argument's referent or
// at any value below it, and a value read behind p's argument may come from
// any depth below it; the caller sees both through the argument's own loans
// and what they hold one level on. A field read through such a value is read
// at the level of the loans it holds (the level rule, the type rule): as a
// field of the argument's referent, or of the local the argument borrows.
// When the value is a deeper node of that type (Next(&mh) returning the node
// mh.nx points at, a fn value's or an impl method's result, Box.Ref of a
// deeper box), the loans of that node's field are left out and memory may
// end under the value read.
//
// What: deepOf, the set a call's result or store holds for a set its clause
// builds from an argument's loans, and addDeepTwins, the deep twins it adds
// for the loans of locals.
//
// How: a reference made by a call is read whole behind every loan that would
// narrow it to a field. deepOf adds, for each loan of a reference parameter's
// referent (the loan that targets p#1, p.outer), the parameter's inner loan
// p.inner: a read behind both gives the tagged loan and the untagged one, so
// the reference is read as one into the referent or below it, and the caller
// reads the argument's referent whole (behindOrigin of B(i, *)). For a loan
// of a whole split local or its payload it adds the loan's deep twin: the same
// borrow, which wholePlaceLoan never narrows, so behindPath and
// splitBehindPath read the local whole behind it. A twin is no conflict
// candidate: every root that holds it holds the original, whose conflicts are
// reported; killed and purged with it, it reaches what the original reaches.
//
// A loan whose place's type cannot reach a value of its own type (selfReach)
// gets nothing: no value below the place has the type a read narrows at, so
// a reference of that type holding the loan points at the place itself. Nor
// does a loan of an allocator (p#1 of an `&Arena` parameter, p#1A): the inner
// loan behind it is the allocator's memory, which a value made in that memory
// holds by the allocator's loan alone (a sub-arena, a slice it allocates), and
// a call site reads behind an allocator loan whole (loanBehindPath). Nor does
// the first-level loan of a by-value parameter: it has no referent, and a
// call site reads what lies behind it whole (fieldBehindPath).

package borrow

import "mk/internal/types"

// deepOf is s with the loans that read each narrowing loan of s whole: for a
// loan of a reference parameter's referent whose type can reach itself, the
// reference parameter's inner loan, unless the referent is an allocator; for
// a loan with a deep twin, the twin.
func (c *checker) deepOf(s setID) setID {
	if s == emptySet {
		return s
	}
	var add []uint32
	for _, l := range c.sets.get(s) {
		if int(l) < len(c.twin) && c.twin[l] != noLoan {
			add = append(add, uint32(c.twin[l]))
			continue
		}
		if p := c.referentParam(loanID(l)); p != types.NoParam && !c.roots[c.loans[l].target].allocator {
			if pr := c.paramReferent(p); pr != types.NoType && c.w.selfReach(pr) {
				add = append(add, uint32(c.params[p].inner))
			}
		}
	}
	if len(add) == 0 {
		return s
	}
	return c.sets.unite(s, c.sets.fromUnsorted(add))
}

// deepMarked is deepOf for a stored set S with its shallow marks sh
// (marks.go): a loan deepOf adds is shallow when a loan of sh adds it and S
// does not already hold it deep.
func (c *checker) deepMarked(S, sh setID) (setID, setID) {
	d := c.deepOf(S)
	if d == S || sh == emptySet {
		return d, sh
	}
	return d, c.sets.unite(sh, c.sets.minus(c.deepOf(sh), S))
}

// addDeepTwins makes the deep twin of each loan wholePlaceLoan can narrow, a
// borrow of a whole split local or of its payload, whose place's type can
// reach a value of its own type: a copy of the loan marked deep.
func (c *checker) addDeepTwins() {
	n := len(c.loans)
	c.twin = make([]loanID, n)
	for i := range n {
		c.twin[i] = noLoan
		lo := c.loans[i]
		if lo.place == noPath || lo.target == noRoot || lo.abstract || lo.static || c.roots[lo.target].nfields == 0 {
			continue
		}
		pi := c.paths.get(lo.place)
		if k, _, _ := fieldKey(pi); k != keyPayload && (k != keyWhole || len(pi.steps) != 0) {
			continue
		}
		if !c.w.selfReach(pi.typ()) {
			continue
		}
		lo.deep = true
		c.twin[i] = c.addLoan(lo)
	}
}
