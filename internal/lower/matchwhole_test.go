// Why: an arm binding the whole scrutinee of a match on an E!T (x { })
// holds the E!T itself; splitting the match into ok and err arms would bind
// x to a payload or an error and fail mir.Validate.
// What: TestMatchWholeUnionBinding.
// How: lowers whole-value arms over a stored result, a call, a generic
// instance, E!void, a reference, beside ok and err arms, under a guard and
// as a value, with the tree on and off; each user local x must be the E!T
// (or a reference to it), and a match of only ok and err arms still splits.

package lower

import (
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

const wholeSrc = `error Bad

Get(n: int): Bad!int {
	if n < 0 {
		fail Bad
	}
	return n
}

Check(n: int): Bad!void {
	if n < 0 {
		fail Bad
	}
}

Make[T: Plain](ok: bool, v: T): Bad!T {
	if !ok {
		fail Bad
	}
	return v
}

Stored(n: int): int {
	var r: Bad!int = Get(n)
	match r {
		x { return x else { -1 } }
	}
}

Call(n: int): int {
	match Get(n) {
		x { return x else { -2 } }
	}
}

Generic[T: Plain](ok: bool, v: T, d: T): T {
	match Make[T](ok, v) {
		x { return x else { d } }
	}
}

UseGeneric(): int {
	return Generic[int](true, 1, 2)
}

Void(n: int): int {
	match Check(n) {
		x {
			x else {
				return -3
			}
			return 3
		}
	}
}

ByRef(n: int): int {
	var r: Bad!int = Get(n)
	match &r {
		x { return *x else { -4 } }
	}
}

Mixed(n: int): int {
	match Get(n) {
		ok(0) { return 1000 }
		x { return x else { -5 } }
	}
}

ErrFirst(n: int): int {
	match Get(n) {
		err(_) { return -6 }
		x { return x else { -600 } }
	}
}

Guarded(n: int): int {
	match Get(n) {
		x if n > 3 { return 100 + (x else { -700 }) }
		x { return x else { -7 } }
	}
}

Value(n: int): int {
	v := match Get(n) {
		x { x else { -8 } }
	}
	return v
}

Split(n: int): int {
	match Get(n) {
		ok(v) { return v }
		err(_) { return -9 }
	}
}
`

// TestMatchWholeUnionBinding: every x is the whole E!T; Split's arms take
// the payload and the error apart.
func TestMatchWholeUnionBinding(t *testing.T) {
	t.Parallel()
	for _, leaves := range []int{0, -1} {
		l := lowerWith(t, wholeSrc, func(c *Config) { c.matchLeaves = leaves })
		tab := l.w.tab
		for _, k := range []string{"Stored", "Call", "Generic", "Void", "ByRef", "Mixed", "ErrFirst", "Guarded", "Value"} {
			b := l.body(k)
			found := 0
			for _, loc := range b.Locals {
				if loc.Kind != mir.LocalUser || l.w.in.Str(loc.Name) != "x" {
					continue
				}
				found++
				ty := loc.Type
				if k == "ByRef" {
					if tab.Kind(ty) != types.KRef {
						t.Errorf("leaves %d: %s: x is %s, want a reference", leaves, k, tab.TypeString(ty, nil))
						continue
					}
					ty = tab.Get(ty).Elem
				}
				if tab.Kind(ty) != types.KErrorUnion {
					t.Errorf("leaves %d: %s: x is %s, want the E!T:\n%s", leaves, k, tab.TypeString(loc.Type, nil), l.print(k))
				}
			}
			if found == 0 {
				t.Errorf("leaves %d: %s: no user local x:\n%s", leaves, k, l.print(k))
			}
		}
		// Only ok and err arms: v is the payload, an int.
		for _, loc := range l.body("Split").Locals {
			if loc.Kind == mir.LocalUser && l.w.in.Str(loc.Name) == "v" && loc.Type != types.Int {
				t.Errorf("leaves %d: Split: v is %s, want int", leaves, tab.TypeString(loc.Type, nil))
			}
		}
	}
}
