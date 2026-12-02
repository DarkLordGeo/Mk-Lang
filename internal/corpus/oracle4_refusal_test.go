// Why: the evaluator is one of the oracle's four sides; a refusal that
// drops it silently would let a batch pass with the evaluator compared on
// no program at all, so a refusal is accepted only where it is a fact of
// the run (extern, asm) and only for a hand-written program the test names.
// What: TestOracle_RunFactSpellings, TestOracle_EvalJudge,
// TestOracle_EvalSeamRefusalKinds, TestOracle_GeneratedSetRefusalFails,
// TestOracle_ListedRefusal and oracleFailTB, a testing.TB that records
// failures instead of failing.
// How: hand-written programs that refuse extern (runtime.Cycles) and
// pointer-bytes (runtime.StackRemaining) go through OracleEvalSeam; batches holding a runtime.Cycles program go
// through runOracleBatch and oracleLongBatch under oracleFailTB, which must
// record a failure naming that program.

package corpus

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"mk/internal/driver"
	"mk/internal/types"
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

// TestOracle_RunFactSpellings: oracleRunFacts are exactly types.Refusal's
// spellings of a bodiless extern and an asm statement; no other refusal is
// a fact of the run, so each is an error of the evaluator half.
func TestOracle_RunFactSpellings(t *testing.T) {
	if !slices.Equal(oracleRunFacts, []string{types.RefuseExtern.String(), types.RefuseAsm.String()}) {
		t.Errorf("oracleRunFacts %q, want the spellings of types.RefuseExtern and types.RefuseAsm", oracleRunFacts)
	}
	for r := types.RefuseIo; r <= types.RefuseVolatile; r++ {
		want := r == types.RefuseExtern || r == types.RefuseAsm
		for _, what := range []string{r.String(), r.String() + ": " + "a message"} {
			if got := oracleRunFact(what); got != want {
				t.Errorf("oracleRunFact(%q) = %v, want %v", what, got, want)
			}
		}
	}
	if oracleRunFact("") || oracleRunFact("externs") || oracleRunFact("refusal(99)") {
		t.Error("oracleRunFact accepts a spelling that is not a run fact")
	}
}

// TestOracle_EvalJudge: oracleEvalJudge passes a refusal only of a listed
// program; an unlisted refusal, any other error (listed or not) and a
// listed index outside the batch fail, each naming its program.
func TestOracle_EvalJudge(t *testing.T) {
	progs := []SoundProgram{{Seed: 0xa0}, {Seed: 0xa1}, {Seed: 0xa2}}
	refusal := func(i int) error {
		return &OracleEvalRefused{Seed: progs[i].Seed, K: 3, What: "extern: runtime.Cycles is a fact of the run"}
	}
	plain := errors.New("evaluator half: tagged run refused pointer-bytes")
	for _, c := range []struct {
		name      string
		errs      []error
		mayRefuse []int
		refused   []int
		bad       []string // each in the error, in this order
	}{
		{"none", []error{nil, nil, nil}, nil, nil, nil},
		{"listed", []error{nil, refusal(1), nil}, []int{1}, []int{1}, nil},
		{"listed, not refused", []error{nil, nil, nil}, []int{1, 2}, nil, nil},
		{"unlisted", []error{refusal(0), nil, nil}, nil, nil, []string{"program 0 (seed 0xa0)"}},
		{"another listed", []error{nil, refusal(1), refusal(2)}, []int{2}, []int{2}, []string{"program 1 (seed 0xa1)"}},
		{"every program", []error{refusal(0), refusal(1), refusal(2)}, nil, nil, []string{"program 0 (seed 0xa0)", "program 1 (seed 0xa1)", "program 2 (seed 0xa2)"}},
		{"plain error, listed", []error{nil, plain, nil}, []int{1}, nil, []string{"program 1 (seed 0xa1): evaluator half: tagged run refused pointer-bytes"}},
		{"index outside", []error{nil, nil, nil}, []int{3}, nil, []string{"program 3 may be refused, but the batch has 3 programs"}},
	} {
		refused, err := oracleEvalJudge(progs, c.errs, c.mayRefuse)
		if !slices.Equal(refused, c.refused) {
			t.Errorf("%s: refused %v, want %v", c.name, refused, c.refused)
		}
		if (err != nil) != (len(c.bad) > 0) {
			t.Errorf("%s: error %v, want one naming %q", c.name, err, c.bad)
			continue
		}
		at := 0
		for _, b := range c.bad {
			i := strings.Index(err.Error()[at:], b)
			if i < 0 {
				t.Errorf("%s: error %q does not name %q (in order)", c.name, err, b)
				break
			}
			at += i + len(b)
		}
	}
}

// TestOracle_ListedRefusal: the batch whose program 2 reads runtime.Cycles
// passes through runOracleBatchRefusing when 2 is listed, with the
// evaluator run on the other two and program 2 compared on its compiled
// sides; listing another program fails, naming program 2.
func TestOracle_ListedRefusal(t *testing.T) {
	t.Parallel()
	s := soundSess(t)
	check := sessChecker(s)
	target := driver.HostTarget().Name
	progs, seeds, _ := oracleAccepted(t, check, "listed", ProfileOracle, OracleQuickBase^0x4c495354, 0, 2, 1)
	cyc := oracleCyclesProgram(0xc1c1f8, 13)
	progs = append(progs, cyc)
	seeds = append(seeds, RunSeeds(cyc.Seed, 1))
	var or *oracleRun
	tb := oracleFailRun(t, func(tb *oracleFailTB) {
		or = runOracleBatchRefusing(tb, check, "listed", progs, seeds, nil, target, []int{2})
	})
	switch {
	case tb.Failed():
		t.Errorf("program 2 listed: failed with %q", tb.msgs)
	case or.noEval != 1 || or.eval[2] != nil || or.eval[0] == nil || or.eval[1] == nil:
		t.Errorf("the evaluator ran %d of 3 programs (program 2: %v); want programs 0 and 1", 3-or.noEval, or.eval[2])
	case len(or.diffs) != 0 || or.programs != 3:
		t.Errorf("compared %d programs with differences %+v; want 3 and none", or.programs, or.diffs)
	}
	tb = oracleFailRun(t, func(tb *oracleFailTB) {
		runOracleBatchRefusing(tb, check, "listed-other", progs, seeds, nil, target, []int{0})
	})
	if want := fmt.Sprintf("program 2 (seed %#x)", cyc.Seed); !tb.Failed() || !strings.Contains(strings.Join(tb.msgs, "\n"), want) {
		t.Errorf("program 0 listed in place of 2: failures %q, want one naming %s", tb.msgs, want)
	}
}
