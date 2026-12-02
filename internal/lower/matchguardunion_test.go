// Why: a match on one E!T splits at its discriminant into ok and err arms,
// which tests the discriminant once; through a reference a guard may write
// the referent and change its discriminant, so a later arm would read a
// payload of the variant the guard replaced.
// What: TestMatchGuardUnionRereadsDiscriminant and
// TestMatchUnionSplitKeptWithoutGuardOrReference.
// How: lowers matches on an E!T over a mut parameter (local 1) with the tree
// on and off and counts the reads of the referent's discriminant: a guarded
// match through the reference reads it again after the guard; an unguarded
// one, and a guarded match on a copy, keep the split's single read.

package lower

import (
	"testing"

	"mk/internal/mir"
)

const guardUnionSrc = `error Bad(code: int)

Get(n: int): Bad!int {
	if n < 0 {
		fail Bad(code: 4096)
	}
	return n
}

GetStr(n: int): Bad!str {
	if n < 0 {
		fail Bad(code: 4096)
	}
	return "hello"
}

Flip(r: mut (Bad!int)): bool {
	var w: Bad!int = Get(-1)
	Swap[Bad!int](r, mut w)
	k := w else { 0 }
	return k > 100
}

FlipStr(r: mut (Bad!str)): bool {
	var w: Bad!str = GetStr(-1)
	Swap[Bad!str](r, mut w)
	k := w else { "" }
	return k.Len() > 100
}

Int(r: mut (Bad!int)): int {
	match r {
		ok(2) if Flip(r) { return 100 }
		ok(n) { return 1000 + *n }
		err(_) { return 500 }
	}
}

Wild(r: mut (Bad!int)): int {
	match r {
		ok(2) if Flip(r) { return 100 }
		ok(n) { return 1000 + *n }
		_ { return 500 }
	}
}

Str(r: mut (Bad!str)): int {
	match r {
		ok(_) if FlipStr(r) { return 100 }
		ok(s) { return s.Len() }
		err(_) { return 500 }
	}
}

ErrGuard(r: mut (Bad!int)): int {
	match r {
		err(_) if Flip(r) { return 100 }
		ok(n) { return *n }
		err(Bad(code)) { return *code }
	}
}

Unguarded(r: mut (Bad!int)): int {
	match r {
		ok(n) { return *n }
		err(_) { return 500 }
	}
}

ByValue(x: int): int {
	var v: Bad!int = Get(x)
	match v {
		ok(2) if Flip(mut v) { return 100 }
		ok(n) { return 1000 + n }
		err(_) { return 500 }
	}
}
`

// TestMatchGuardUnionRereadsDiscriminant: a guarded match on an E!T through
// a mut parameter reads the referent's discriminant again after the guard,
// with the tree on and off.
func TestMatchGuardUnionRereadsDiscriminant(t *testing.T) {
	t.Parallel()
	for _, leaves := range []int{64, -1} {
		l := lowerWith(t, guardUnionSrc, func(c *Config) { c.matchLeaves = leaves })
		for _, k := range []string{"Int", "Wild", "Str", "ErrGuard"} {
			if got := referentReads(l.body(k), 1); got < 2 {
				t.Errorf("leaves %d: %s: the discriminant of *r is read %d time(s); a failed guard must read it again:\n%s", leaves, k, got, l.print(k))
			}
		}
	}
}

// TestMatchUnionSplitKeptWithoutGuardOrReference: with no guard, or on a
// copy no guard can write, the match still splits at one discriminant read.
func TestMatchUnionSplitKeptWithoutGuardOrReference(t *testing.T) {
	t.Parallel()
	l := lowerWith(t, guardUnionSrc, func(c *Config) { c.matchLeaves = 64 })
	if got := referentReads(l.body("Unguarded"), 1); got != 1 {
		t.Errorf("Unguarded: the discriminant of *r is read %d time(s), want the split's one:\n%s", got, l.print("Unguarded"))
	}
	if got := discrReads(l.body("ByValue")); got != 1 {
		t.Errorf("ByValue: %d discriminant reads, want the split's one:\n%s", got, l.print("ByValue"))
	}
}

// discrReads counts the discriminant reads in b.
func discrReads(b *mir.Body) int {
	n := 0
	for _, blk := range b.Blocks {
		for _, st := range blk.Stmts {
			if st.Kind == mir.StAssign && st.Rvalue.Kind == mir.RvDiscriminant {
				n++
			}
		}
	}
	return n
}
