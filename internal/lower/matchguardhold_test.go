// Why: an arm's pattern bindings are borrowed while its guard runs, so the
// borrow checker can reject a guard that writes what they reach; the guard's
// references must stay live to the guard's end even when the guard never
// reads them.
// What: TestMatchGuardHoldsBindingLoans.
// How: lowers guarded matches over a mut parameter with the tree on and off
// and counts the copies of guard references (temporaries assigned a shared
// reference): one per binding of a guarded arm, none for an arm that binds
// nothing, nor for a by-value match.

package lower

import (
	"testing"

	"mk/internal/mir"
)

const guardHoldSrc = `enum E {
	A(n: int)
	B(s: str)
}

Touch(): bool {
	return false
}

Binds(e: mut E): int {
	match e {
		.A(n) if Touch() { return *n }
		.B(s) if s.Len() > 2 { return s.Len() }
		_ { return 0 }
	}
}

NoBinding(r: mut int): int {
	match r {
		2 if Touch() { return 1 }
		_ { return 0 }
	}
}

ByValue(x: int): int {
	var e := E.A(n: x)
	match e {
		.A(n) if Touch() { return n }
		_ { return 0 }
	}
}
`

// guardRefCopies counts the statements t = copy g, unprojected, where g is a
// temporary assigned a shared reference.
func guardRefCopies(b *mir.Body) int {
	refs := map[mir.LocalID]bool{}
	for _, blk := range b.Blocks {
		for _, st := range blk.Stmts {
			if st.Kind == mir.StAssign && st.Rvalue.Kind == mir.RvRef && st.Rvalue.Borrow == mir.Shared && len(b.Proj(st.Place)) == 0 && b.Locals[st.Place.Local].Kind == mir.LocalTemp {
				refs[st.Place.Local] = true
			}
		}
	}
	n := 0
	for _, blk := range b.Blocks {
		for _, st := range blk.Stmts {
			if st.Kind != mir.StAssign || st.Rvalue.Kind != mir.RvUse || st.Rvalue.A.Kind != mir.OpCopy {
				continue
			}
			if p := st.Rvalue.A.Place; refs[p.Local] && len(b.Proj(p)) == 0 {
				n++
			}
		}
	}
	return n
}

// TestMatchGuardHoldsBindingLoans: each guarded arm copies its guard
// references after the condition (Binds: n and s); an arm with no
// bindings copies none, nor does a match on a copy (ByValue).
func TestMatchGuardHoldsBindingLoans(t *testing.T) {
	t.Parallel()
	for _, leaves := range []int{64, -1} {
		l := lowerWith(t, guardHoldSrc, func(c *Config) { c.matchLeaves = leaves })
		if got := guardRefCopies(l.body("Binds")); got < 2 {
			t.Errorf("leaves %d: Binds: %d guard references held, want one per binding (2):\n%s", leaves, got, l.print("Binds"))
		}
		if got := guardRefCopies(l.body("NoBinding")); got != 0 {
			t.Errorf("leaves %d: NoBinding: %d guard references held, want none:\n%s", leaves, got, l.print("NoBinding"))
		}
		if got := guardRefCopies(l.body("ByValue")); got != 0 {
			t.Errorf("leaves %d: ByValue: %d guard references held, want none:\n%s", leaves, got, l.print("ByValue"))
		}
	}
}
