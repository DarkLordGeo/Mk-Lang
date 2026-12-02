// Why: the evaluator is one of the oracle's four sides; a refusal that
// drops it silently would let a batch pass with the evaluator compared on
// no program at all, so a refusal is accepted only where it is a fact of
// the run (extern, asm) and only for a hand-written program the test names.
// What: TestOracle_EvalSeamRefusalKinds, TestOracle_GeneratedSetRefusalFails
// and oracleFailTB, a testing.TB that records failures instead of failing.
// How: hand-written programs that refuse extern (runtime.Cycles) and
// pointer-bytes (runtime.StackRemaining) go through OracleEvalSeam; batches holding a runtime.Cycles program go
// through runOracleBatch and oracleLongBatch under oracleFailTB, which must
// record a failure naming that program.

package corpus

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"mk/internal/driver"
)

// oracleFailTB is a testing.TB whose Error, Fatal and their kin record the
// message in place of failing the test; a fatal one also stops the caller
// by a panic of oracleFailStop, which oracleFailRun recovers. Skip, Log,
// Cleanup and the rest are the embedded test's.
type oracleFailTB struct {
	*testing.T
	msgs  []string
	fatal bool
}

// oracleFailStop is the panic value that ends a call under oracleFailTB at
// its first fatal failure.
type oracleFailStop struct{}

func (f *oracleFailTB) Fail()                     { f.msgs = append(f.msgs, "Fail") }
func (f *oracleFailTB) Error(args ...any)         { f.msgs = append(f.msgs, fmt.Sprint(args...)) }
func (f *oracleFailTB) Errorf(s string, a ...any) { f.msgs = append(f.msgs, fmt.Sprintf(s, a...)) }
func (f *oracleFailTB) Failed() bool              { return len(f.msgs) > 0 }
func (f *oracleFailTB) FailNow()                  { f.stop("FailNow") }
func (f *oracleFailTB) Fatal(args ...any)         { f.stop(fmt.Sprint(args...)) }
func (f *oracleFailTB) Fatalf(s string, a ...any) { f.stop(fmt.Sprintf(s, a...)) }

func (f *oracleFailTB) stop(msg string) {
	f.msgs = append(f.msgs, msg)
	f.fatal = true
	panic(oracleFailStop{})
}

// oracleFailRun runs fn under a fresh oracleFailTB on t's goroutine and
// returns it once fn returns or fails fatally.
func oracleFailRun(t *testing.T, fn func(tb *oracleFailTB)) *oracleFailTB {
	t.Helper()
	tb := &oracleFailTB{T: t}
	func() {
		defer func() {
			if r := recover(); r != nil {
				if _, ok := r.(oracleFailStop); !ok {
					panic(r)
				}
			}
		}()
		fn(tb)
	}()
	return tb
}

// oracleRefusingProgram is an oracle-profile program whose Run makes the
// evaluator refuse kind (extern: runtime.Cycles; pointer-bytes:
// runtime.StackRemaining, which reads the stack pointer) and ignores the
// value it read, so every compiled side returns the same h.
func oracleRefusingProgram(seed uint64, kind string) SoundProgram {
	var imports, pre string
	switch kind {
	case "extern":
		imports, pre = "import std.runtime\n", "    _ = runtime.Cycles()\n"
	case "pointer-bytes":
		imports, pre = "import std.runtime\n", "    _ = runtime.StackRemaining()\n"
	default:
		panic("oracleRefusingProgram: " + kind)
	}
	text := fmt.Sprintf("%s\nexport Run(k: i64): i64 {\n    var h: i64 = k ^ %d\n%s    h = h *%% 31 +%% k\n    return h\n}\n", imports, seed&0xff, pre)
	return SoundProgram{Version: GenVersion, Profile: ProfileOracle, Seed: seed, Text: text, Entry: "Run", Params: []string{"k"}}
}

// TestOracle_EvalSeamRefusalKinds: OracleEvalSeam gives an
// *OracleEvalRefused only for a refusal that is a fact of the run (extern,
// here runtime.Cycles); a program the evaluator refuses for pointer-bytes
// is an error of the evaluator half like any other, so no
// oracle compares such a program on its compiled sides alone.
func TestOracle_EvalSeamRefusalKinds(t *testing.T) {
	t.Parallel()
	s := soundSess(t)
	for i, c := range []struct {
		kind       string
		comparable bool
	}{{"extern", true}, {"pointer-bytes", false}} {
		p := oracleRefusingProgram(0x4ef0+uint64(i), c.kind)
		_, err := OracleEvalSeam(s, fmt.Sprintf("oracle/refusal/%s/%d", c.kind, soundUnitN.Add(1)), p, []uint64{3})
		var refused *OracleEvalRefused
		switch {
		case err == nil:
			t.Errorf("%s: the evaluator ran the program; want it refused:\n%s", c.kind, p.Text)
		case !strings.Contains(err.Error(), "refused "+c.kind):
			t.Errorf("%s: %v; want a refusal of %s", c.kind, err, c.kind)
		case errors.As(err, &refused) != c.comparable:
			t.Errorf("%s: %v (an *OracleEvalRefused: %v); want one only for a fact of the run", c.kind, err, !c.comparable)
		}
	}
}

// TestOracle_GeneratedSetRefusalFails: a generated set has no program the
// evaluator may refuse, so a batch through runOracleBatch (the quick set's
// and the benchmark's) or oracleLongBatch (the long set's) holding a
// program the evaluator refuses (for extern or for pointer-bytes) fails,
// naming the program; so does a batch whose every program the evaluator
// refuses.
func TestOracle_GeneratedSetRefusalFails(t *testing.T) {
	t.Parallel()
	s := soundSess(t)
	check := sessChecker(s)
	target := driver.HostTarget().Name
	progs, seeds, _ := oracleAccepted(t, check, "refusal", ProfileOracle, OracleQuickBase^0x52454655, 0, 2, 1)
	cyc := oracleCyclesProgram(0xc1c1f0, 5)
	progs = append(progs, cyc)
	seeds = append(seeds, RunSeeds(cyc.Seed, 1))
	sp := oracleRefusingProgram(0x5b0, "pointer-bytes")
	spProgs, spSeeds := append(progs[:2:2], sp), append(seeds[:2:2], RunSeeds(sp.Seed, 1))
	all := []SoundProgram{oracleCyclesProgram(0xc1c1f1, 3), oracleCyclesProgram(0xc1c1f2, 9)}
	allSeeds := [][]uint64{RunSeeds(0xc1c1f1, 1), RunSeeds(0xc1c1f2, 1)}
	for _, c := range []struct {
		name  string
		want  string
		batch func(tb *oracleFailTB)
	}{
		{"quick", fmt.Sprintf("program 2 (seed %#x)", cyc.Seed), func(tb *oracleFailTB) {
			runOracleBatch(tb, check, "refusal-quick", progs, seeds, nil, target)
		}},
		{"long", fmt.Sprintf("program 2 (seed %#x)", cyc.Seed), func(tb *oracleFailTB) {
			oracleLongBatch(tb, check, &OracleRecord{}, "refusal-long", progs, seeds, nil, target, false)
		}},
		{"pointer-bytes", fmt.Sprintf("program 2 (seed %#x)", sp.Seed), func(tb *oracleFailTB) {
			runOracleBatch(tb, check, "refusal-sp", spProgs, spSeeds, nil, target)
		}},
		{"every program refused", "program 0 (seed 0xc1c1f1)", func(tb *oracleFailTB) {
			runOracleBatch(tb, check, "refusal-all", all, allSeeds, nil, target)
		}},
	} {
		tb := oracleFailRun(t, c.batch)
		if !tb.Failed() {
			t.Errorf("%s: a generated set with a program the evaluator refuses passed: its evaluator side was compared on fewer programs than the set holds", c.name)
			continue
		}
		if !strings.Contains(strings.Join(tb.msgs, "\n"), c.want) {
			t.Errorf("%s: failed with %q; want it to name %s", c.name, tb.msgs, c.want)
		}
	}
}
