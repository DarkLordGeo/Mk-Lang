// Why: a difference is filed as a minimised program, so the minimiser must
// keep the difference while it shrinks the text, against the evaluator and
// against a compiled side when the evaluator cannot run the program, and two
// minimisations under one root must not share their builds.
// What: TestOracle_MinimiseRelease.
// How: two programs whose result depends on std.build's Profile, so their
// release build returns another value than the evaluator, dev and native
// (by design, not a miscompile); one also reads runtime.Cycles, so the
// evaluator cannot run it. Both are minimised under one root, and each text
// is checked again in a fresh batch.

package corpus

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"mk/internal/driver"
)

// oracleProfileProgram is an oracle program whose Run adds 1 in a release
// build only, with filler statements a minimiser can drop; cycles adds a
// read of runtime.Cycles, which the evaluator refuses.
func oracleProfileProgram(seed uint64, cycles bool) SoundProgram {
	var b strings.Builder
	b.WriteString("import std.build\n")
	if cycles {
		b.WriteString("import std.runtime\n")
	}
	b.WriteString("\nexport Run(k: i64): i64 {\n")
	if cycles {
		b.WriteString("    _ = runtime.Cycles()\n")
	}
	b.WriteString("    var h: i64 = k ^ 5\n")
	for i := range 2 {
		fmt.Fprintf(&b, "    h = h ^ %d\n", 1<<(8+i))
	}
	b.WriteString("    if build.Profile == build.ProfileKind.Release {\n        h = h +% 1\n    }\n")
	b.WriteString("    h = h *% 31 +% k\n    return h\n}\n")
	return SoundProgram{Version: GenVersion, Profile: ProfileOracle, Seed: seed, Text: b.String(), Entry: "Run", Params: []string{"k"}}
}

// TestOracle_MinimiseRelease: the program read by every side shows as
// "release differs; eval = dev = native", the one the evaluator cannot run
// as "release differs; dev = native"; each minimises to a shorter text that
// still reads build.Profile and has dropped the filler, and that text, run
// again in a batch of its own, still has its release side alone out of line
// (the second may have dropped its runtime.Cycles read, which does not
// change the difference).
func TestOracle_MinimiseRelease(t *testing.T) {
	t.Parallel()
	s := soundSess(t)
	check := sessChecker(s)
	target := driver.HostTarget().Name
	progs := []SoundProgram{oracleProfileProgram(0x9e1, false), oracleProfileProgram(0x9e2, true)}
	seeds := [][]uint64{{3}, {3}}
	want := []string{"release differs; eval = dev = native", "release differs; dev = native"}
	or := runOracleBatchRefusing(t, check, "minrel", progs, seeds, nil, target, []int{1})
	if len(or.diffs) != 2 {
		t.Fatalf("differences %+v, want one per program", or.diffs)
	}
	var mins []SoundProgram
	for i, d := range or.diffs {
		if d.Program != i || d.Presentation != want[i] || d.Owner != "codegen" {
			t.Fatalf("difference %+v, want program %d presenting %q, owner codegen", d, i, want[i])
		}
		text, st := OracleMinimise(check, or.runners, or.dir, fmt.Sprintf("minrel/m%d", i), progs[i], d, target)
		t.Logf("program %d: %d lines to %d, %d candidates:\n%s", i, st.FromLines, st.ToLines, st.Candidates, text)
		if st.ToLines >= st.FromLines || !strings.Contains(text, "build.Profile") || strings.Contains(text, "h = h ^ 256") {
			t.Errorf("program %d minimised to %d lines of %d:\n%s", i, st.ToLines, st.FromLines, text)
		}
		q := progs[i]
		q.Text = text
		mins = append(mins, q)
	}
	again := runOracleBatchRefusing(t, check, "minrel-again", mins, seeds, nil, target, []int{1})
	if len(again.diffs) != 2 || again.diffs[0].Presentation != want[0] || !slices.Equal(again.diffs[1].Out, []OracleSide{SideRelease}) {
		t.Errorf("the minimised texts, run again: differences %+v, want %q and release alone out of line", again.diffs, want[0])
	}
}
