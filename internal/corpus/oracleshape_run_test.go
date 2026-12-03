// Why: a batch of shape programs is worth its builds only when every side
// runs it as the set means: the evaluator on every program but those that
// hold forms it is known to get wrong, and internal/native emitting the
// code of a batch of kinds it emits, or the native side compares nothing
// LLVM dev does not.
//
// What: runOracleShapeBatch.
//
// How: runOracleBatchSides with the batch's EvalOut programs left out of the
// evaluator half; then the run's native coverage and evaluator count are
// checked against the batch.

package corpus

import (
	"testing"
)

// runOracleShapeBatch runs batch four ways on target, seeds[i] program i's
// run seeds, plants as runOracleBatch takes them; its EvalOut programs are
// compared on their compiled sides alone. It fails the test when the
// evaluator half left out any other program, and, for a Native batch, when
// a program pack of the native side fell back to LLVM or none was emitted
// by internal/native.
func runOracleShapeBatch(t testing.TB, check UnitChecker, label string, batch OracleShapeBatch, seeds [][]uint64, plants map[OracleSide][]SoundProgram, target string) *oracleRun {
	t.Helper()
	var progs []SoundProgram
	var evalOut []int
	for i, p := range batch.Programs {
		progs = append(progs, p.SoundProgram)
		if p.EvalOut {
			evalOut = append(evalOut, i)
		}
	}
	or := runOracleBatchSides(t, check, label, progs, seeds, plants, target, nil, evalOut)
	if or.noEval != len(evalOut) {
		t.Errorf("%s on %s: the evaluator left out %d programs; the batch leaves out %d", label, target, or.noEval, len(evalOut))
	}
	nat, fb, why := or.cover.counts()
	if batch.Native && (fb > 0 || nat == 0) {
		t.Errorf("%s on %s: a batch of %d programs of kinds internal/native emits: %d program packs emitted natively, %d fell back %v",
			label, target, len(progs), nat, fb, why)
	}
	return or
}
