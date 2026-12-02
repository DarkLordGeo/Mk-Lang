// Why: a match through a reference tests each arm against the referent as
// it is when that arm is tried, and a guard may write the referent; the
// decision tree must then read it again after a failed guard instead of
// reusing the switch it took before the guard ran.
// What: TestMatchGuardReferentRereadAfterGuard and
// TestMatchGuardByValueReadOnce.
// How: lowers matches over a mut parameter (local 1) with the tree on and
// counts the reads of the referent (a switch on *p, or its discriminant); a
// by-value match over a copy keeps its single read.

package lower

import (
	"testing"

	"mk/internal/mir"
)

const guardRefSrc = `enum E {
	A(n: int)
	B(s: str)
}

Bump(c: mut int): bool {
	*c += 1
	return false
}

ToNone(o: mut ?int): bool {
	*o = none
	return false
}

ToB(e: mut E): bool {
	*e = E.B(s: "x")
	return false
}

Lit(r: mut int): int {
	match r {
		2 if Bump(r) { return 100 }
		2 { return 200 }
		3 { return 300 }
		_ { return 400 }
	}
}

Alt(r: mut int): int {
	match r {
		2 | 4 if Bump(r) { return 100 }
		2 | 4 { return 200 }
		_ { return 400 }
	}
}

Opt(o: mut ?int): int {
	match o {
		some(2) if ToNone(o) { return 100 }
		some(n) { return *n }
		none { return 500 }
	}
}

Variant(e: mut E): int {
	match e {
		.A(n: 2) if ToB(e) { return 100 }
		.A(n) { return *n }
		.B(s) { return s.Len() }
	}
}

Pair(a: mut int, b: mut int): int {
	match a, b {
		2, 7 if Bump(a) { return 100 }
		2, 7 { return 200 }
		_, _ { return 400 }
	}
}

ByValue(x: int): int {
	var v := x
	match v {
		2 if Bump(mut v) { return 100 }
		2 { return 200 }
		3 { return 300 }
		_ { return 400 }
	}
}
`

// referentReads counts the reads that test what local p refers to as a
// whole: a switch on a copy of *p, or the discriminant of *p.
func referentReads(b *mir.Body, p mir.LocalID) int {
	through := func(pl mir.Place) bool {
		steps := b.Proj(pl)
		return pl.Local == p && len(steps) == 1 && steps[0].Kind == mir.ProjDeref
	}
	n := 0
	for _, blk := range b.Blocks {
		for _, st := range blk.Stmts {
			if st.Kind == mir.StAssign && st.Rvalue.Kind == mir.RvDiscriminant && through(st.Rvalue.Place) {
				n++
			}
		}
		if blk.Term.Kind == mir.TermSwitch && (blk.Term.On.Kind == mir.OpCopy || blk.Term.On.Kind == mir.OpMove) && through(blk.Term.On.Place) {
			n++
		}
	}
	return n
}

// TestMatchGuardReferentRereadAfterGuard: with the decision tree on, every
// guarded match through a mut parameter reads the referent again on the
// guard's false edge (two reads at least), as the sequential path does.
func TestMatchGuardReferentRereadAfterGuard(t *testing.T) {
	t.Parallel()
	l := lowerWith(t, guardRefSrc, func(c *Config) { c.matchLeaves = 64 })
	seq := lowerWith(t, guardRefSrc, func(c *Config) { c.matchLeaves = -1 })
	for _, k := range []string{"Lit", "Alt", "Opt", "Variant", "Pair"} {
		got := referentReads(l.body(k), 1)
		if got < 2 {
			t.Errorf("%s: the tree reads the referent %d time(s); a failed guard must read it again:\n%s", k, got, l.print(k))
		}
		if s := referentReads(seq.body(k), 1); s < 2 {
			t.Errorf("%s: the sequential path reads the referent %d time(s)", k, s)
		}
	}
}

// TestMatchGuardByValueReadOnce: a by-value match tests a copy made when the
// match begins, which no guard can write, so the tree keeps one switch on it.
func TestMatchGuardByValueReadOnce(t *testing.T) {
	t.Parallel()
	l := lowerWith(t, guardRefSrc, func(c *Config) { c.matchLeaves = 64 })
	b := l.body("ByValue")
	n := 0
	for _, blk := range b.Blocks {
		if blk.Term.Kind != mir.TermSwitch {
			continue
		}
		for _, c := range b.Cases[blk.Term.Cases.Start:blk.Term.Cases.End()] {
			if c.Value == 3 {
				n++
			}
		}
	}
	if n != 1 {
		t.Fatalf("ByValue: %d switches test 3, want the tree's one:\n%s", n, l.print("ByValue"))
	}
}
