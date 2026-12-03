// Why: the known-defect list tolerates a defect only while it reproduces;
// the judgement must fail both an entry that stopped reproducing and a
// failure no entry names, or the list stops being a ratchet.
//
// What: TestOracleShape_KnownJudge.
//
// How: judgeShapeKnown over made-up outcomes of the four sides, one case
// per way an entry can hold, go stale or be missing.

package corpus

import (
	"strings"
	"testing"
)

func TestOracleShape_KnownJudge(t *testing.T) {
	t.Parallel()
	ks := []uint64{1, 2}
	ran := func(vals ...int64) *shapeSideOutcome {
		r := &NativeRun{Vals: [][]int64{vals}, Got: [][]bool{{true, true}}, Trap: [2]int{-1, -1}}
		return &shapeSideOutcome{run: r}
	}
	trapped := func() *shapeSideOutcome {
		r := &NativeRun{Vals: [][]int64{{0, 0}}, Got: [][]bool{{false, false}}, Exit: 1, Trap: [2]int{0, 0}}
		return &shapeSideOutcome{run: r}
	}
	evals := func(vals ...int64) *shapeSideOutcome { return &shapeSideOutcome{vals: vals} }
	failed := func(why string) *shapeSideOutcome { return &shapeSideOutcome{failed: why} }
	sides := func(e, d, r, n *shapeSideOutcome) map[OracleSide]*shapeSideOutcome {
		return map[OracleSide]*shapeSideOutcome{SideEval: e, SideDev: d, SideRelease: r, SideNative: n}
	}
	entry := func(side OracleSide, how, what string) OracleShapeKnown {
		return OracleShapeKnown{Target: "x86_64-windows", Form: "enum/widen", Side: side, How: how, What: what, Line: 9}
	}
	for _, c := range []struct {
		name    string
		entries []OracleShapeKnown
		outs    map[OracleSide]*shapeSideOutcome
		want    []string // a substring of each problem, in order
	}{
		{"all agree, nothing listed", nil, sides(evals(5, 6), ran(5, 6), ran(5, 6), ran(5, 6)), nil},
		{"listed eval failure holds", []OracleShapeKnown{entry(SideEval, "eval", "panic")},
			sides(failed("evaluator half: panic: cast"), ran(5, 6), ran(5, 6), ran(5, 6)), nil},
		{"listed eval failure gone", []OracleShapeKnown{entry(SideEval, "eval", "panic")},
			sides(evals(5, 6), ran(5, 6), ran(5, 6), ran(5, 6)), []string{"no longer fails on eval: remove the entry"}},
		{"listed eval failure fails otherwise", []OracleShapeKnown{entry(SideEval, "eval", "panic")},
			sides(failed("internal error: layout"), ran(5, 6), ran(5, 6), ran(5, 6)), []string{"fails otherwise on eval"}},
		{"unlisted build failure", nil,
			sides(evals(5, 6), failed("zext i64"), ran(5, 6), ran(5, 6)), []string{"fails on dev, which oracleshape_known.txt does not list"}},
		{"listed build failures, the rest agree", []OracleShapeKnown{entry(SideDev, "build", "zext"), entry(SideRelease, "build", "zext")},
			sides(evals(5, 6), failed("llvm: zext i64"), failed("llvm: zext i64"), ran(5, 6)), nil},
		{"listed build failure, the rest differ", []OracleShapeKnown{entry(SideDev, "build", "zext")},
			sides(evals(5, 6), failed("llvm: zext i64"), ran(5, 6), ran(5, 7)), []string{"k 0x2: native differs; eval = release, which oracleshape_known.txt does not list"}},
		{"listed trap holds", []OracleShapeKnown{entry(SideNative, "value", "native differs; eval = dev = release")},
			sides(evals(5, 6), ran(5, 6), ran(5, 6), trapped()), nil},
		{"listed difference gone", []OracleShapeKnown{entry(SideEval, "value", "eval differs; dev = release = native")},
			sides(evals(5, 6), ran(5, 6), ran(5, 6), ran(5, 6)), []string{"no longer presents so: remove the entry"}},
		{"listed difference presents otherwise", []OracleShapeKnown{entry(SideEval, "value", "eval differs; dev = release = native")},
			sides(evals(5, 6), ran(5, 6), ran(5, 6), ran(9, 9)), []string{"k 0x1: native differs", "k 0x2: native differs", "no longer presents so"}},
	} {
		got := judgeShapeKnown("enum/widen", "x86_64-windows", c.entries, c.outs, ks)
		if len(got) != len(c.want) {
			t.Errorf("%s: problems %q, want %d matching %q", c.name, got, len(c.want), c.want)
			continue
		}
		for i, w := range c.want {
			if !strings.Contains(got[i], w) {
				t.Errorf("%s: problem %d is %q, want it to hold %q", c.name, i, got[i], w)
			}
		}
	}
}
