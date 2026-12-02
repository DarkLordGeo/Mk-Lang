// Why: an inferred summary keeps one result row per loan-holding field of
// the result beside its whole row, and a caller reads a field's row in place
// of the whole one. A function may return a split value at one exit and a
// whole value at another; a field row built from the split exits alone would
// leave out what the whole exits hold, and the caller would lose those loans.
//
// What: wholeReturnRows and splitReturnRows, which add one return exit's
// origins to c.inferSum's result rows, and fieldReturnRows, which says
// whether any field row exists yet.
//
// How: every field row covers every exit. A whole exit adds its pair to the
// whole row and to every field row. The first split exit makes a row for
// every loan-holding field of the result, seeded with the whole row: no
// field row existed, so every exit seen so far was whole and the whole row
// is exactly their union. Each split exit then adds field i's pair to row i,
// and its union to the whole row. A row that stays empty is dropped by
// Canonicalize, and the caller reads the whole row for that field.

package borrow

import "mk/internal/types"

// fieldReturnRows reports whether c.inferSum holds a result row for some
// field.
func (c *checker) fieldReturnRows() bool {
	for _, r := range c.inferSum.Returns {
		if !r.Whole {
			return true
		}
	}
	return false
}

// wholeReturnRows adds a whole return exit's pair to the whole row and to
// every field row.
func (c *checker) wholeReturnRows(pair types.OriginPair) {
	if pair.IsEmpty() {
		return
	}
	for i := range c.inferSum.Returns {
		if !c.inferSum.Returns[i].Whole {
			c.inferSum.Returns[i].Union(pair)
		}
	}
	c.inferSum.EnsureReturn(true, 0).Union(pair)
}

// splitReturnRows adds a split return exit's pairs: whole is what the result
// holds there, fps[i] what its field i holds. The first split exit makes a row
// for every loan-holding field, seeded with what the whole exits before it
// hold.
func (c *checker) splitReturnRows(whole types.OriginPair, fps []types.OriginPair) {
	fcar := c.roots[0].fcar
	if !c.fieldReturnRows() {
		var seed types.OriginPair
		for _, r := range c.inferSum.Returns {
			if r.Whole {
				seed = r.OriginPair.Clone()
				break
			}
		}
		for fi := range fps {
			if fi < len(fcar) && fcar[fi] {
				c.inferSum.EnsureReturn(false, uint32(fi)).Union(seed)
			}
		}
	}
	for fi, fp := range fps {
		if fp.IsEmpty() {
			continue
		}
		c.inferSum.EnsureReturn(false, uint32(fi)).Union(fp)
		whole.Union(fp)
	}
	if !whole.IsEmpty() {
		c.inferSum.EnsureReturn(true, 0).Union(whole)
	}
}
