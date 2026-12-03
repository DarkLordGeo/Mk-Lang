// Why: closed bound calls and compile-time generic instances need borrow's
// cell predicate once mono has selected their impls.
// What: the build collector's SharedBeforeFailCellPredicate provider and
// monoEnv.checkSharedBeforeFail for compile-time evaluation.
// How: use a fresh borrow walker per call with a snapshot of KnownItems so
// concurrent evaluations never share walker state. The instance-limit walk
// does not judge these calls.

package driver

import (
	"mk/internal/borrow"
	"mk/internal/mono"
	"mk/internal/types"
)

func (e *monoEnv) SharedBeforeFailCellPredicate() func(types.TypeID) bool {
	known := e.w.sem5.knownCopy()
	return borrow.SharedBeforeFailCellPredicate(borrow.Env{
		Types: e.w.tab, Known: &known, Facts: e.w.sem5.chk.Facts,
	})
}

// checkSharedBeforeFail judges item at args for compile-time evaluation,
// recording the callee's signature read and every judged argument's layout,
// inline field and shape reads in re.reads on both accept and reject.
func (e *monoEnv) checkSharedBeforeFail(re *readingEnv, fn types.ItemID, args []types.GenericArg, generics int) *mono.SharedBeforeFailMiss {
	if generics == 0 || len(args) == 0 {
		return nil
	}
	it := e.w.items.Get(fn)
	if _, ok := it.Decl.(*types.FuncDecl); !ok {
		return nil
	}
	re.reads.Add(types.Read{Kind: types.ReadSignature, Key: it.Key})
	return mono.CheckSharedBeforeFail(re, e.SharedBeforeFailCellPredicate(), fn, args, generics)
}

func (walkEnv) SharedBeforeFailCellPredicate() func(types.TypeID) bool { return nil }
