// Why: through a shared borrow of the whole of a local whose type is writable
// by type (a Cell, Mutex or Spin inline), a callee may move a loan from one
// field into another. A store into one field while such a borrow is held must
// reach every field that can receive from it; once no root holds the borrow,
// the field stores land in their own field again.
//
// What: wholeSharedHeld, whether some root of a state holds a shared loan on
// the whole of a local (or on its payload), and fieldStoreReach, the fields a
// store into one field of such a local reaches.
//
// How: each loan on the root (loansOn) is checked against the holders index;
// a loan no root of the state holds is dead, so it is left out. A holder still
// in scope counts though it is not used again.
// The reach is the store-compatibility matrix of splitMergeMatrix, the one a
// whole borrow merges the fields by.

package borrow

// wholeSharedHeld reports whether some root of st holds a shared loan whose
// place is the whole of local r or a payload of it (no field key).
func (c *checker) wholeSharedHeld(st *state, r rootID) bool {
	for _, l := range c.loansOn(r) {
		if c.loans[l].excl || c.fieldOfLoan(l, r) >= 0 {
			continue
		}
		for _, h := range c.loanHoldersOf(l) {
			if c.sets.has(c.held(st, h), uint32(l)) {
				return true
			}
		}
	}
	return false
}

// fieldStoreReach is, for a store into field f of split local r of a type
// writable by type, the fields that store reaches besides f: nil when no
// whole shared loan on r is held, else row reach[·][f] of r's store matrix.
// whole is true when r has no matrix: the store must make r whole.
func (c *checker) fieldStoreReach(st *state, r rootID, f int) (reach [][]bool, whole bool) {
	ri := &c.roots[r]
	if !ri.writable || f < 0 || !c.wholeSharedHeld(st, r) {
		return nil, false
	}
	if ri.rest {
		return nil, true
	}
	m := c.w.splitMergeMatrix(ri.typ, ri.nfields, ri.fcar)
	if m == nil {
		return nil, true
	}
	return m, false
}
