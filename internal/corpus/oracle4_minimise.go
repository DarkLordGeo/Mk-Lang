// Why: a difference the oracle finds is filed as a small program, minimised
// on the side that is out of line, against a reference that is in line, so
// the record shows the miscompile and nothing else.
//
// What: OracleMinimise, its choice of sides (oracleMinSides), its batch
// names (oracleMinName) and MiscompileOf, the record of a difference.
//
// How: each batch of candidates is checked, the accepted ones are built as
// one oracle batch with the out-of-line side's Runner, and a candidate is kept
// while its outcome on the difference's seed still differs from the
// reference: the evaluator when it ran the program, else a compiled side in
// line, built from the same batch.

package corpus

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"mk/internal/driver"
)

// oracleMinSides is the side OracleMinimise builds for difference d, the
// first compiled side out of line (dev when the evaluator alone differs),
// and the reference it compares with: the evaluator when it ran, else the
// first compiled side in line, or, when every side differs, the first
// compiled side other than the one built.
func oracleMinSides(d OracleDiff) (side, ref OracleSide) {
	side = SideDev
	for _, s := range d.Out {
		if s != SideEval {
			side = s
			break
		}
	}
	if d.HasEval {
		return side, SideEval
	}
	for _, s := range OracleCompiled {
		if s != side && !slices.Contains(d.Out, s) {
			return side, s
		}
	}
	for _, s := range OracleCompiled {
		if s != side {
			return side, s
		}
	}
	return side, SideEval
}

// oracleMinName is the batch directory of the n-th candidate of the
// minimisation labelled label: distinct across minimisations under one root,
// since a Runner builds each name once.
func oracleMinName(label string, n int) string {
	return fmt.Sprintf("min-%s-%d", strings.NewReplacer("/", "-", `\`, "-", ":", "-").Replace(label), n)
}

// OracleMinimise minimises difference d of program p: keep(t) is "t is
// accepted, and on seed d.K the side out of line still differs from the
// reference" (oracleMinSides). Candidates are built in batches of 32, one
// build of each compiled side compared per batch, within 300 candidates or
// 20 minutes. runners holds each compiled side's Runner, all over root, a
// scratch directory.
func OracleMinimise(check UnitChecker, runners [len(OracleSides)]*Runner, root, label string, p SoundProgram, d OracleDiff, target string) (string, MinStats) {
	side, ref := oracleMinSides(d)
	n := 0
	keep := func(cands []string) []bool {
		ok := make([]bool, len(cands))
		var progs []SoundProgram
		var idx []int
		for i, c := range cands {
			n++
			out := check(fmt.Sprintf("oracle/%s/min/%d", label, n), c)
			if cl, _ := classifySound(out.Report); cl == "accepted" {
				q := p
				q.Text = c
				progs = append(progs, q)
				idx = append(idx, i)
			}
		}
		if len(progs) == 0 {
			return ok
		}
		seeds := make([][]uint64, len(progs))
		nseeds := make([]int, len(progs))
		for i := range progs {
			seeds[i], nseeds[i] = []uint64{d.K}, 1
		}
		name := oracleMinName(label, n)
		if writeUnitFiles(filepath.Join(root, name), OracleBatch(progs, seeds)) != nil {
			return ok
		}
		got, err := OracleNative(runners[side], name, nseeds, target, side.Profile())
		if err != nil {
			return ok
		}
		var want *NativeRun
		if ref != SideEval {
			if want, err = OracleNative(runners[ref], name, nseeds, target, ref.Profile()); err != nil {
				return ok
			}
		}
		for j, q := range progs {
			trapped := got.TrappedAt(j, 0)
			if !got.Got[j][0] && !trapped {
				continue
			}
			if want != nil {
				if !want.Ran(j, 0) {
					continue
				}
				a := OracleOutcome{Side: side, Trapped: !got.Got[j][0], Val: got.Vals[j][0]}
				b := OracleOutcome{Side: ref, Trapped: !want.Got[j][0], Val: want.Vals[j][0]}
				ok[idx[j]] = !a.same(b)
				continue
			}
			_, same, err := OracleEval(check, fmt.Sprintf("oracle/%s/min/%d/e%d", label, n, j), q, seeds[j], []int64{got.Vals[j][0]})
			if err == nil && (!same[0] || trapped) {
				ok[idx[j]] = true
			}
		}
		return ok
	}
	return MinimiseBatch(p.Text, keep, 32, MinBudget{Candidates: 300, Time: 20 * time.Minute})
}

// MiscompileOf is the record of difference d, its text minimised. The seed
// line holds every side's value, "-" for the evaluator when it did not run
// the program and "trap" for a compiled side that trapped.
func MiscompileOf(d OracleDiff, p SoundProgram, target, label, text string, st MinStats) *MiscompileRecord {
	eval := "-"
	if d.HasEval {
		eval = fmt.Sprintf("%#016x", uint64(d.Eval))
	}
	val := func(v int64, trapped bool) string {
		if trapped {
			return "trap"
		}
		return fmt.Sprintf("%#016x", uint64(v))
	}
	return &MiscompileRecord{
		Oracle: d.Presentation, Owner: d.Owner, Target: target,
		Seeds: fmt.Sprintf("k %#016x eval %s dev %s release %s native %s", d.K, eval,
			val(d.Dev, strings.Contains(d.Trapped, "dev")), val(d.Release, strings.Contains(d.Trapped, "release")), val(d.Native, d.NativeTrapped)),
		Gen:       fmt.Sprintf("%d %s seed %#016x", GenVersion, p.Profile, p.Seed),
		Found:     fmt.Sprintf("%s, run %s, build %x", time.Now().Format("2006-01-02"), label, driver.BuildID()),
		Minimised: fmt.Sprintf("%d lines to %d, %d candidates", st.FromLines, st.ToLines, st.Candidates),
		Text:      text,
	}
}
