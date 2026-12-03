// Why: closed bound calls need borrow's cell predicate once mono has
// selected their impls.
// What: the build collector's SharedBeforeFailCellPredicate provider.
// How: use a fresh borrow walker per collection. The instance-limit walk
// does not judge these calls.

package driver

import (
	"mk/internal/borrow"
	"mk/internal/types"
)

func (e *monoEnv) SharedBeforeFailCellPredicate() func(types.TypeID) bool {
	return borrow.SharedBeforeFailCellPredicate(borrow.Env{
		Types: e.w.tab, Known: &e.w.sem5.known, Facts: e.w.sem5.chk.Facts,
	})
}

func (walkEnv) SharedBeforeFailCellPredicate() func(types.TypeID) bool { return nil }
