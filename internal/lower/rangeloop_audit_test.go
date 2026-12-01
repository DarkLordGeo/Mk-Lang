// Why: division-shrink loop bounds remove overflow checks inside loops; any
// unsound constant check (C <= 1), negative dividend, zero initial value, or
// INT_MIN / -1 corner could delete needed runtime panic checks.
//
// What: Direct divRange boundary tests plus lowered loop tests comparing
// checked vs proved operations and eval parity with NoRanges=true.
//
// How: Tests divRange directly on INT_MIN/-1, INT_MIN/1, negative dividends,
// and zero-containing divisors; builds loops via pcLower and runs pcRun with
// range analysis enabled and disabled.

package lower

import (
	"math"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

func TestRangeLoopAudit_DivRangeBoundaries(t *testing.T) {
	t.Parallel()

	if r, ok := divRange(wi{wInt(math.MinInt64), wInt(math.MinInt64)}, wi{wInt(-1), wInt(-1)}); ok {
		t.Fatalf("divRange(MinInt64, -1) unexpectedly succeeded: %+v", r)
	}
	if r, ok := divRange(wi{wInt(0), wInt(100)}, wi{wInt(0), wInt(4)}); ok {
		t.Fatalf("divRange([0,100], [0,4]) unexpectedly succeeded: %+v", r)
	}
	r1, ok := divRange(wi{wInt(math.MinInt64), wInt(math.MinInt64)}, wi{wInt(1), wInt(1)})
	if !ok || r1.lo != wInt(math.MinInt64) || r1.hi != wInt(math.MinInt64) {
		t.Fatalf("divRange(MinInt64, 1) = (%+v, %v), want ([MinInt64, MinInt64], true)", r1, ok)
	}
	r2, ok := divRange(wi{wInt(-10), wInt(-1)}, wi{wInt(2), wInt(4)})
	if !ok || r2.lo != wInt(-5) || r2.hi != wInt(0) {
		t.Fatalf("divRange([-10,-1], [2,4]) = (%+v, %v), want ([-5, 0], true)", r2, ok)
	}
	if s := divSteps(0, 2); s != 0 {
		t.Fatalf("divSteps(0, 2) = %d, want 0", s)
	}
}

func TestRangeLoopAudit_DivShrinkSafetyAndParity(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		src          string
		wantProvedFn bool // whether F's checked add disappears with range analysis on
	}{
		{
			name: "shrink_by_2_proved",
			src: `F(n: i64): i64 {
    if n < 0 {
        return 0
    }
    var u := n
    var s: i64 = 0
    while u > 0 {
        s += 1
        u /= 2
    }
    return s
}
export H(): i64 {
    return F(100)
}
`,
			wantProvedFn: true,
		},
		{
			name: "div_by_1_never_applies",
			src: `F(n: i64): i64 {
    if n < 0 {
        return 0
    }
    var u := n
    var s: i64 = 9000000000000000000
    while u > 0 {
        s += 1000000000000000000
        u /= 1
        if s > 0 {
            break
        }
    }
    return s
}
export H(): i64 {
    return F(1)
}
`,
			wantProvedFn: false,
		},
		{
			name: "div_by_neg1_never_applies",
			src: `F(n: i64): i64 {
    var u := n
    var s: i64 = 0
    while u > 0 {
        s += 9000000000000000000
        u /= -1
    }
    return s
}
export H(): i64 {
    return F(1)
}
`,
			wantProvedFn: false,
		},
		{
			name: "negative_dividend_safe",
			src: `F(n: i64): i64 {
    var u := n
    var s: i64 = 0
    while u != 0 {
        s += 9000000000000000000
        u /= 2
    }
    return s
}
export H(): i64 {
    return F(-4)
}
`,
			wantProvedFn: false,
		},
		{
			name: "zero_initial_value",
			src: `F(n: i64): i64 {
    if n < 0 {
        return -1
    }
    var u: i64 = n
    var s: i64 = 0
    while u > 0 {
        s += 1
        u /= 2
    }
    return s
}
export H(): i64 {
    return F(0)
}
`,
			wantProvedFn: true,
		},
		{
			name: "zero_literal_loop_parity",
			src: `F(): i64 {
    var u: i64 = 0
    var s: i64 = 0
    while u > 0 {
        s += 1
        u /= 2
    }
    return s
}
export H(): i64 {
    return F()
}
`,
			wantProvedFn: false, // unreachable bb2 keeps its Add safely
		},
		{
			name: "int_min_div_neg1_traps_in_both",
			src: `F(x: i64, d: i64): i64 {
    if d == 0 {
        return 0
    }
    return x / d
}
export H(): i64 {
    minv: i64 = -9223372036854775807 - 1
    return F(minv, -1)
}
`,
			wantProvedFn: true, // F itself only has no Add checks
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			on := pcLower(t, tc.src, pcOpt{fold: true})
			off := pcLower(t, tc.src, pcOpt{fold: true, tweak: func(c *Config) { c.NoRanges = true }})

			onOut := pcRun(on)
			offOut := pcRun(off)
			if onOut != offOut {
				t.Fatalf("eval mismatch: on=%q off=%q", onOut, offOut)
			}

			cOn := countChecks(on.w.tab, on.bodies["F"])
			if tc.wantProvedFn && cOn.add != 0 {
				t.Fatalf("expected F's checked add to be proved (0), got add=%d\n%s", cOn.add, on.print("F"))
			}
			if !tc.wantProvedFn && cOn.add == 0 && tc.name != "zero_literal_loop_parity" {
				t.Fatalf("expected F's checked add to stay unchecked, got add=0\n%s", on.print("F"))
			}

			// Verify divShrink directly rejects C <= 1 and invalid shifts even in synthetic statements.
			p := &rangePass{
				idx:  []int32{-1, 0},
				info: []intInfo{{bits: 64, signed: true}},
			}
			for _, st := range []mir.Statement{
				{Kind: mir.StAssign, Place: mir.LocalPlace(1), Rvalue: mir.Rvalue{Kind: mir.RvBinary, Bin: mir.Div, A: mir.Copy(mir.LocalPlace(1)), B: mir.Imm(types.I64, 1)}},
				{Kind: mir.StAssign, Place: mir.LocalPlace(1), Rvalue: mir.Rvalue{Kind: mir.RvBinary, Bin: mir.Div, A: mir.Copy(mir.LocalPlace(1)), B: mir.Imm(types.I64, 0)}},
				{Kind: mir.StAssign, Place: mir.LocalPlace(1), Rvalue: mir.Rvalue{Kind: mir.RvBinary, Bin: mir.Div, A: mir.Copy(mir.LocalPlace(1)), B: mir.Imm(types.I64, ^uint64(0))}},
				{Kind: mir.StAssign, Place: mir.LocalPlace(1), Rvalue: mir.Rvalue{Kind: mir.RvBinary, Bin: mir.Shr, A: mir.Copy(mir.LocalPlace(1)), B: mir.Imm(types.I64, 0)}},
				{Kind: mir.StAssign, Place: mir.LocalPlace(1), Rvalue: mir.Rvalue{Kind: mir.RvBinary, Bin: mir.Shr, A: mir.Copy(mir.LocalPlace(1)), B: mir.Imm(types.I64, 64)}},
			} {
				if k, div := p.divShrink(&st); k >= 0 {
					t.Fatalf("divShrink unexpectedly matched %v with div=%d", st.Rvalue.B, div)
				}
			}
		})
	}
}
