// Why: a call's pathed store (`x into h.xs`, `x into s.r`) is resolved
// against the roots the argument's loans reach, and a path's step indexes
// the type the argument points at, which is not always the type of the
// root a loan targets: the argument may borrow a field of a split local
// (`mut o.sub`), or reach a parameter's node through a field path of its own.
// What: splitStepField, the field of a split root a pathed write lands in and
// the type its step indexes; argSubPlace and argSubPlaceOf, the field path
// inside a referent that the argument borrows (`mut h.sub`); writePrefixes
// and abstractWritePrefix, the parameter-relative field path of the place a
// loan reaches in a parameter's node; paramStructStep, whether a step
// indexes the parameter's own struct (its isolated field nodes and
// allocator fields apply).
// How: they read the loan's place (keyOf for a split local, fieldPathOfLoan
// for a parameter's node, the place of a borrow through a deref, which has
// no target root) instead of assuming the loan borrows its whole target.

package borrow

import (
	"slices"

	"mk/internal/types"
)

// splitStepField is where a write at path step step through loan l lands in
// split root t: fld is t's field the write is in (-1: every field), and base
// is the type step indexes (the type of what l borrows). A loan of the whole
// root (or of its payload) borrows t's own type, so the step names t's field;
// a loan of field f borrows t.f (or a path inside it), so the write lands in f
// whatever the step.
func (c *checker) splitStepField(l loanID, t rootID, step uint32) (fld int, base types.TypeID) {
	ri := &c.roots[t]
	lo := &c.loans[l]
	if lo.place == noPath {
		return int(step), ri.typ
	}
	pi := c.paths.get(lo.place)
	if pi.root != t {
		return int(step), ri.typ
	}
	switch k, f, _ := c.keyOf(pi); {
	case k == keyField && int(f) < ri.nfields:
		return int(f), pi.typ()
	case k == keyPayload || len(pi.steps) == 0:
		return int(step), pi.typ()
	}
	return -1, pi.typ()
}

// writePrefixes holds, for the loans of one step of resolveWriteTargets, the
// parameter-relative field path of the place each loan reaches, when known:
// the argument's own loan of a parameter's struct reaches its root (the
// empty path), and a loan met by following step s from a place with path P
// reaches P.s. Two ways to one loan keep their common prefix, a write into
// more of the parameter.
type writePrefixes map[uint32][]uint32

func (w writePrefixes) add(l uint32, p []uint32) {
	if old, ok := w[l]; ok {
		w[l] = commonPathPrefix(old, p)
		if w[l] == nil {
			w[l] = []uint32{}
		}
		return
	}
	w[l] = p
}

// argSubPlace is what an argument's loans say about the place it points at
// when that place lies inside a referent (`mut h.sub` for h: mut Holder): a
// borrow through a deref has no target root, so the argument's other loans
// (h's own) name the referent, and the borrow's place the field path inside
// it. has is false when no such borrow is among the loans; known is false
// when the path is not a plain field path, or two borrows disagree.
type argSubPlace struct {
	has, known bool
	steps      []uint32
}

// argSubPlaceOf reads argSubPlace from base, the argument's loans.
func (c *checker) argSubPlaceOf(base setID) argSubPlace {
	var a argSubPlace
	for _, l := range c.sets.get(base) {
		lo := &c.loans[l]
		if lo.target != noRoot || lo.place == noPath {
			continue
		}
		steps := c.paths.get(lo.place).steps
		last := -1
		for i, s := range steps {
			if s.kind == stDeref {
				last = i
			}
		}
		if last < 0 || last == len(steps)-1 {
			continue
		}
		var fs []uint32
		ok := true
		for _, s := range steps[last+1:] {
			if s.kind != stField || s.any {
				ok = false
				break
			}
			fs = append(fs, s.a)
		}
		switch {
		case !a.has:
			a = argSubPlace{has: true, known: ok, steps: fs}
		case !ok || !slices.Equal(a.steps, fs):
			a.known = false
		}
	}
	return a
}

// abstractWritePrefix is the parameter-relative field path of the place
// loan l reaches in t, a node of a parameter, at step si of a pathed write:
// the loan's own path (a tag, an isolated field node), followed at step 0 by
// the path of the field the argument borrows inside it (sub), or the path
// followed to the loan (pre). ok is false when it is not known.
func (c *checker) abstractWritePrefix(l loanID, t rootID, si int, pre writePrefixes, sub argSubPlace) (out []uint32, ok bool) {
	lp := c.fieldPathOfLoan(l, t)
	if si == 0 && sub.has {
		switch {
		case !sub.known:
			return nil, false
		case len(lp) > 0:
			return concatPaths(append([]uint32(nil), lp...), sub.steps), true
		case c.paramStructStep(l, t, si, argSubPlace{}):
			return append([]uint32(nil), sub.steps...), true
		}
		return nil, false
	}
	if len(lp) > 0 {
		return lp, true
	}
	if c.paramStructStep(l, t, si, sub) {
		return []uint32{}, true
	}
	p, ok := pre[uint32(l)]
	return p, ok
}

// paramStructStep reports whether step si of a pathed write, met on loan l
// into t, indexes the struct parameter t stands for: t is the parameter's
// first node, and l, a loan of the argument itself, borrows all of it (the
// argument points at no field inside it: sub). Only then do the parameter's
// isolated field nodes (n2F) and allocator fields belong to the step.
func (c *checker) paramStructStep(l loanID, t rootID, si int, sub argSubPlace) bool {
	ri := &c.roots[t]
	if si != 0 || sub.has || ri.kind != rkAbstract || ri.param == types.NoParam || int(ri.param) >= len(c.params) {
		return false
	}
	if c.params[ri.param].n1 != t {
		return false
	}
	lo := &c.loans[l]
	if len(lo.tag) > 0 {
		return false
	}
	if lo.place == noPath {
		return true
	}
	steps := c.paths.get(lo.place).steps
	return len(steps) > 0 && steps[len(steps)-1].kind == stDeref
}
