// Why: ValueFnSet is the view another package compares with the LLVM
// backend's set, so it must be exactly the set every pack's ABI choice
// reads, and InternalABISet must be exactly the choice every pack makes.
//
// What: TestValueFnSetIsEveryPacksSet.
//
// How: over every row of valuePlaces (TestNativeValueFnsEveryPlace's
// places), ValueFnSet must equal each pack's valueFns, be empty exactly for
// the rows that keep Pred's internal ABI, hold Pred otherwise, and be empty
// for a unit with no packs; InternalABISet must hold Pred exactly for those
// rows and agree with each pack's internalABI on every function.

package native

import (
	"maps"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

func TestValueFnSetIsEveryPacksSet(t *testing.T) {
	t.Parallel()
	for _, c := range valuePlaces() {
		for _, lookup := range []bool{true, false} {
			s := newSharedUnit()
			bodies := []*mir.Body{s.user("Caller", func(f *fnb) { s.directCall(f) })}
			packs := []int{0}
			if c.body != nil {
				bodies = append(bodies, s.user("Taker", func(f *fnb) { c.body(s, f) }))
				packs = append(packs, 1)
			}
			u := s.build(0, bodies, packs, lookup)
			for len(u.Packs) < 2 {
				u.Packs = append(u.Packs, nil)
			}
			if c.global != nil {
				u.Globals = append(u.Globals, c.global(s))
			}
			cfg := Config{Target: types.X86_64Windows, Profile: types.Dev}
			got := ValueFnSet(u, s.e, cfg)
			if (len(got) == 0) != c.internal {
				t.Errorf("%s (lookup %v): ValueFnSet = %v, want empty %v", c.name, lookup, got, c.internal)
			}
			if !c.internal && !got[0] {
				t.Errorf("%s (lookup %v): ValueFnSet = %v, want Pred (0) in it", c.name, lookup, got)
			}
			for p := range 2 {
				if want := newPackEmit(u, p, s.e, cfg).valueFns(); !maps.Equal(got, want) {
					t.Errorf("%s (lookup %v): ValueFnSet = %v, pack %d's valueFns = %v", c.name, lookup, got, p, want)
				}
			}
			abi := InternalABISet(u, s.e, cfg)
			if abi[0] != c.internal {
				t.Errorf("%s (lookup %v): InternalABISet = %v, want Pred (0) in it %v", c.name, lookup, abi, c.internal)
			}
			for p := range 2 {
				pe := newPackEmit(u, p, s.e, cfg)
				for fi := range u.Funcs {
					if pe.internalABI(fi) != abi[fi] {
						t.Errorf("%s (lookup %v): InternalABISet = %v, pack %d's internalABI(%d) = %v", c.name, lookup, abi, p, fi, !abi[fi])
					}
				}
			}
		}
	}
	if got := ValueFnSet(&Unit{}, newSharedUnit().e, Config{Target: types.X86_64Windows}); len(got) != 0 {
		t.Errorf("a unit with no packs: ValueFnSet = %v, want empty", got)
	}
}
