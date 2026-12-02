// Why: the oracle must catch a wrong result on any one of its compiled
// sides, name that side, and still compare the compiled sides of a program
// the evaluator cannot run.
// What: TestOracle_PlantedSides, with its Linux leaf (MK_LINUX=1).
// How: one batch whose dev, release and native builds each run a planted
// text for a different program, plus two programs that read runtime.Cycles,
// which the evaluator refuses; one of those is planted on the native side.

package corpus

import (
	"fmt"
	"slices"
	"testing"

	"mk/internal/driver"
)

// oracleCyclesProgram is an oracle program the evaluator cannot run: its
// Run reads runtime.Cycles (a fact of the run, which the evaluator refuses)
// and ignores the value, so every compiled side returns the same h.
func oracleCyclesProgram(seed uint64, mix int) SoundProgram {
	text := fmt.Sprintf(`import std.runtime

export Run(k: i64): i64 {
    _ = runtime.Cycles()
    var h: i64 = k ^ %d
    h = h *%% 31 +%% k
    return h
}
`, mix)
	return SoundProgram{Version: GenVersion, Profile: ProfileOracle, Seed: seed, Text: text, Entry: "Run", Params: []string{"k"}}
}

// TestOracle_PlantedSides: in one batch, program a runs a planted text on
// the dev side only, b on the release side only and c on the native side
// only; each shows on every seed as that side alone out of line, with its
// owner (codegen for an LLVM side, native for the native backend). Two
// programs reading runtime.Cycles have no evaluator value (OracleEvalRefused),
// are listed as programs it may refuse, and are compared on their compiled
// sides: the unplanted one agrees, the
// one planted on the native side shows "native differs; dev = release".
// Nothing else differs. The Linux leaf runs the same batch for x86_64-linux,
// only with MK_LINUX=1 under the WSL lock.
func TestOracle_PlantedSides(t *testing.T) {
	t.Parallel()
	s := soundSess(t)
	check := sessChecker(s)
	progs, seeds, _ := oracleAccepted(t, check, "sides", ProfileOracle, OracleQuickBase^0x5349444553, 0, 8, 2)
	a := oraclePlantable(t, progs, 0)
	b := oraclePlantable(t, progs, a+1)
	c := oraclePlantable(t, progs, b+1)
	progs = append(progs, oracleCyclesProgram(0xc1c1e5, 7), oracleCyclesProgram(0xc1c1e6, 11))
	seeds = append(seeds, RunSeeds(0xc1c1e5, 2), RunSeeds(0xc1c1e6, 2))
	quiet, loud := len(progs)-2, len(progs)-1
	plant := "h = h *% 37 +% k\n    return h"
	plants := map[OracleSide][]SoundProgram{
		SideDev:     plantNative(t, progs, a, plant),
		SideRelease: plantNative(t, progs, b, plant),
		SideNative:  plantNative(t, plantNative(t, progs, c, plant), loud, plant),
	}
	want := map[int]struct {
		pres, owner string
		out         OracleSide
		eval        bool
	}{
		a:    {"dev differs; eval = release = native", "codegen", SideDev, true},
		b:    {"release differs; eval = dev = native", "codegen", SideRelease, true},
		c:    {"native differs; eval = dev = release", "native", SideNative, true},
		loud: {"native differs; dev = release", "native", SideNative, false},
	}
	targets := []string{driver.HostTarget().Name}
	if linuxRun() && targets[0] != "x86_64-linux" {
		targets = append(targets, "x86_64-linux")
	}
	for _, target := range targets {
		t.Run(target, func(t *testing.T) {
			if target == "x86_64-linux" && driver.HostTarget().Name != target {
				needWSLRun(t, target, true)
			}
			or := runOracleBatchRefusing(t, check, "sides", progs, seeds, plants, target, []int{quiet, loud})
			if or.noEval != 2 || or.eval[quiet] != nil || or.eval[loud] != nil || or.eval[a] == nil {
				t.Errorf("the evaluator ran %d of %d programs; want every one but the two reading runtime.Cycles", len(progs)-or.noEval, len(progs))
			}
			n := 0
			for _, d := range or.diffs {
				w, ok := want[d.Program]
				if !ok {
					t.Errorf("program %d (seed %#x) k %#x: unplanted difference: %s, %s", d.Program, d.Seed, d.K, oracleValues(d), d.Presentation)
					continue
				}
				n++
				if d.Presentation != w.pres || d.Owner != w.owner || !slices.Equal(d.Out, []OracleSide{w.out}) || d.HasEval != w.eval {
					t.Errorf("program %d k %#x: %q, owner %s, out %v, evaluator %v; want %q, owner %s, out [%s], evaluator %v",
						d.Program, d.K, d.Presentation, d.Owner, d.Out, d.HasEval, w.pres, w.owner, w.out, w.eval)
				}
			}
			if wantN := 2 * len(want); n != wantN {
				t.Errorf("%d planted differences, want %d (every seed of programs %d, %d, %d and %d): %+v", n, wantN, a, b, c, loud, or.diffs)
			}
			if p, calls := OracleCompared(or.seeds, or.dev, or.rel, or.nat); p != len(progs) || calls != 2*len(progs) {
				t.Errorf("compared %d programs and %d calls, want %d and %d", p, calls, len(progs), 2*len(progs))
			}
		})
	}
}
