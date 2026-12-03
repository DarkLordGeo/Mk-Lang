// Why: every oracle test runs a batch the same four ways, and a test that
// plants a difference must be able to plant it on one side only.
//
// What: oracleRun, plantNative, runOracleBatch (the evaluator, LLVM dev,
// LLVM release and --backend=native, one CompareOracle over all four),
// runOracleBatchRefusing (the same, for a batch with hand-written programs
// the evaluator may refuse), runOracleBatchSides (the same, with programs
// the evaluator half leaves out), oracleEvalJudge and the native side's
// coverage count (oracleNativeCover).
//
// How: each compiled side builds the batch with its own Runner
// (OracleSideRunner) from one directory, or from a directory of its own
// when a test plants texts for that side; the three build and run side by
// side and each bisects an execution that exits non-zero. The evaluator
// half runs every program through the soundness seam, the texts planted
// for it when a test plants the evaluator side; a program it cannot
// run (OracleEvalRefused), or one the batch leaves out of it, has its
// compiled sides compared alone.

package corpus

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"mk/internal/driver"
)

// oracleRun is one batch through the four executions on target.
type oracleRun struct {
	progs []SoundProgram
	seeds [][]uint64
	// eval[i] is the evaluator's values of program i, nil when it cannot
	// run the program (noEval counts those).
	eval          [][]int64
	noEval        int
	dev, rel, nat *NativeRun
	diffs         []OracleDiff
	warm          bool
	evalTime      time.Duration
	totalTime     time.Duration
	// runners are each compiled side's Runner, for the minimiser; dir is
	// their root.
	runners [len(OracleSides)]*Runner
	dir     string
	// devBisect, relBisect and natBisect are the bisection's builds
	// (OracleBisect); programs and calls what the comparison judged
	// (OracleCompared).
	devBisect, relBisect, natBisect int
	programs, calls                 int
	cover                           *oracleNativeCover
}

// oracleNativeCover counts the native side's packs that hold oracle
// program code, by the key of their first function: emitted by
// internal/native, or fallen back to LLVM (with why).
type oracleNativeCover struct {
	mu       sync.Mutex
	native   map[string]bool
	fallback map[string]string
}

// oracleProgramPack matches the first key of a pack of an oracle
// program's module (p0000 to p0127).
var oracleProgramPack = regexp.MustCompile(`^p[0-9]{4}\.`)

func (c *oracleNativeCover) see(e driver.PackEvent) {
	if !oracleProgramPack.MatchString(e.First) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if e.Native {
		c.native[e.First] = true
	} else if e.FallbackReason != "" {
		c.fallback[e.First] = e.FallbackReason
	}
}

// counts is the packs emitted natively, the packs fallen back, and the
// fallback reasons with their counts.
func (c *oracleNativeCover) counts() (native, fallback int, why map[string]int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	why = map[string]int{}
	for _, r := range c.fallback {
		why[r]++
	}
	return len(c.native), len(c.fallback), why
}

// plantNative is progs with program i's text changed for the compiled
// sides only: the end of its Run, "h = h *% 31 +% k\n    return h", becomes
// to.
func plantNative(t testing.TB, progs []SoundProgram, i int, to string) []SoundProgram {
	t.Helper()
	native := slices.Clone(progs)
	old := native[i].Text
	native[i].Text = strings.Replace(old, "h = h *% 31 +% k\n    return h", to, 1)
	if native[i].Text == old {
		t.Fatal("the plant did not apply")
	}
	return native
}

// runOracleBatch builds the batch for target on each compiled side (dev,
// release, native), runs it, bisects an execution that exits non-zero
// (OracleBisect), runs the evaluator half of progs, and compares all four.
// plants[side], when set, is the texts that side builds, or for SideEval
// runs, in place of progs (a test plants a difference there). The
// evaluator must run every program:
// a refusal fails the batch (the quick set, the long set and the benchmark
// generate their programs, and none may leave the evaluator out).
func runOracleBatch(t testing.TB, check UnitChecker, label string, progs []SoundProgram, seeds [][]uint64, plants map[OracleSide][]SoundProgram, target string) *oracleRun {
	t.Helper()
	return runOracleBatchRefusing(t, check, label, progs, seeds, plants, target, nil)
}

// runOracleBatchRefusing is runOracleBatch for a batch holding hand-written
// programs the evaluator may refuse, a fact of the run such as
// runtime.Cycles (OracleEvalRefused): mayRefuse lists their indexes, and
// each such program the evaluator refuses is compared on its compiled sides
// alone. A refusal of any other program fails the batch.
func runOracleBatchRefusing(t testing.TB, check UnitChecker, label string, progs []SoundProgram, seeds [][]uint64, plants map[OracleSide][]SoundProgram, target string, mayRefuse []int) *oracleRun {
	t.Helper()
	return runOracleBatchSides(t, check, label, progs, seeds, plants, target, mayRefuse, nil)
}

// runOracleBatchSides is runOracleBatchRefusing whose evaluator half leaves
// out the programs evalOut lists: their compiled sides are compared alone,
// and noEval counts them. A batch's shape programs list there the ones
// holding forms the evaluator is known to get wrong.
func runOracleBatchSides(t testing.TB, check UnitChecker, label string, progs []SoundProgram, seeds [][]uint64, plants map[OracleSide][]SoundProgram, target string, mayRefuse, evalOut []int) *oracleRun {
	t.Helper()
	for _, i := range evalOut {
		if i < 0 || i >= len(progs) {
			t.Fatalf("program %d is left out of the evaluator half, but the batch has %d programs", i, len(progs))
		}
	}
	for side, p := range plants {
		if p != nil && len(p) != len(progs) {
			t.Fatalf("%s side: %d planted texts, but the batch has %d programs", side, len(p), len(progs))
		}
	}
	evalTexts := progs
	if p := plants[SideEval]; p != nil {
		evalTexts = p
	}
	t0 := time.Now()
	tools := needLLVM(t)
	cache := OracleCacheDir()
	_, statErr := os.Stat(cache)
	or := &oracleRun{progs: progs, seeds: seeds, warm: statErr == nil,
		cover: &oracleNativeCover{native: map[string]bool{}, fallback: map[string]string{}}}
	root := filepath.Join(os.TempDir(), "mk-oracle")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(root, label+"-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	or.dir = dir
	base := driver.Config{Tools: tools, CacheDir: cache, CacheBudget: OracleCacheBudget}
	nseeds := make([]int, len(progs))
	for i := range progs {
		nseeds[i] = len(seeds[i])
	}
	type side struct {
		s      OracleSide
		name   string
		texts  []SoundProgram
		out    **NativeRun
		builds *int
		err    error
	}
	sides := []*side{
		{s: SideDev, out: &or.dev, builds: &or.devBisect},
		{s: SideRelease, out: &or.rel, builds: &or.relBisect},
		{s: SideNative, out: &or.nat, builds: &or.natBisect},
	}
	written := map[string]bool{}
	for _, sd := range sides {
		sd.name, sd.texts = "b0", progs
		if p := plants[sd.s]; p != nil {
			sd.name, sd.texts = "b0-"+sd.s.String(), p
		}
		if !written[sd.name] {
			if err := writeUnitFiles(filepath.Join(dir, sd.name), OracleBatch(sd.texts, seeds)); err != nil {
				t.Fatal(err)
			}
			written[sd.name] = true
		}
		cfg := base
		if sd.s == SideNative {
			// Every pack is emitted, so each build reports which program
			// packs internal/native emitted and which fell back.
			cfg.TestHooks.EmitMissObjects = true
			cfg.TestHooks.OnPack = or.cover.see
		}
		r := OracleSideRunner(dir, cfg, filepath.Join(dir, "exe"), sd.s)
		r.WSLSlots = testWSLSlots
		or.runners[sd.s] = r
	}
	var wg sync.WaitGroup
	for _, sd := range sides {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := or.runners[sd.s]
			n, err := OracleNative(r, sd.name, nseeds, target, sd.s.Profile())
			if err == nil && n.Exit != 0 {
				*sd.builds, err = OracleBisect(r, sd.name, sd.texts, seeds, n, target, sd.s.Profile(), OracleBisectBuilds)
			}
			*sd.out, sd.err = n, err
		}()
	}
	wg.Wait()
	for _, sd := range sides {
		if ErrNoRunner(sd.err) {
			t.Skip(sd.err)
		}
		if sd.err != nil {
			t.Fatalf("%s side: %v", sd.s, sd.err)
		}
	}
	t1 := time.Now()
	s := soundSess(t)
	or.eval = make([][]int64, len(progs))
	errs := make([]error, len(progs))
	sem := make(chan struct{}, 8)
	for i := range progs {
		if slices.Contains(evalOut, i) {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			// The evaluator half: the tagged run's value, checked by a
			// plain run.
			or.eval[i], errs[i] = OracleEvalSeam(s, fmt.Sprintf("oracle/%s/%s/%d/%d", label, target, i, soundUnitN.Add(1)), evalTexts[i], seeds[i])
		}()
	}
	wg.Wait()
	refused, err := oracleEvalJudge(progs, errs, mayRefuse)
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range refused {
		or.eval[i] = nil
		t.Logf("program %d (seed %#x): %v: its compiled sides are compared alone", i, progs[i].Seed, errs[i])
	}
	or.noEval = len(refused) + len(evalOut)
	or.evalTime = time.Since(t1)
	or.diffs = CompareOracle(progs, seeds, or.eval, or.dev, or.rel, or.nat)
	or.programs, or.calls = OracleCompared(seeds, or.dev, or.rel, or.nat)
	or.totalTime = time.Since(t0)
	return or
}

// oracleEvalJudge judges the evaluator half's errors, errs[i] program i's:
// refused is the programs the evaluator refused that mayRefuse lists, each
// compared on its compiled sides alone. err names every program whose
// evaluator half failed otherwise: a refusal of a program mayRefuse does not
// list, or any other error. An index of mayRefuse outside progs is an error
// too.
func oracleEvalJudge(progs []SoundProgram, errs []error, mayRefuse []int) (refused []int, err error) {
	var bad []error
	for _, i := range mayRefuse {
		if i < 0 || i >= len(progs) {
			bad = append(bad, fmt.Errorf("program %d may be refused, but the batch has %d programs", i, len(progs)))
		}
	}
	for i, e := range errs {
		var r *OracleEvalRefused
		switch {
		case e == nil:
		case errors.As(e, &r) && slices.Contains(mayRefuse, i):
			refused = append(refused, i)
		case errors.As(e, &r):
			bad = append(bad, fmt.Errorf("program %d (seed %#x): %w: the evaluator must run every program the batch does not list as one it may refuse", i, progs[i].Seed, e))
		default:
			bad = append(bad, fmt.Errorf("program %d (seed %#x): %w", i, progs[i].Seed, e))
		}
	}
	return refused, errors.Join(bad...)
}
