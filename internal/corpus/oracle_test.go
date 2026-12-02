// Why: the miscompile oracle catches code generation bugs by running each
// generated program four ways, and the oracle itself must be shown to work.
// What: TestOracle_BatchShape, TestOracle_Quick, TestOracle_PlantedDifference,
// TestOracle_Long and BenchmarkOracleBatch, over runOracleBatch.
// How: the evaluator, an LLVM dev build, an LLVM release build and a
// --backend=native dev build must give equal values for every program and
// seed, but for the known divergences of oracle4_known.txt; a planted
// difference proves the comparison.
//
// TestOracle_Quick is the quick set to run after every codegen change.

package corpus

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mk/internal/diag"
	"mk/internal/driver"
)

// soundSess returns the shared soundness session, or skips the test when
// std is not flow-clean in this tree (units are then judged only through an
// earlier phase, so no program can be classified). Call it on the test's
// own goroutine.
func soundSess(t testing.TB) *driver.CorpusSession {
	t.Helper()
	s, err := soundSession()
	if err != nil {
		t.Fatal(err)
	}
	if s.Through() < diag.PhaseFlow {
		t.Skipf("std is not flow-clean in this tree, so units are judged only through %s: %s", s.Through(), firstStdDiag(s))
	}
	return s
}

// sessChecker is a UnitChecker over the shared session.
func sessChecker(s *driver.CorpusSession) UnitChecker {
	return func(unit, text string) driver.UnitOutcome {
		return s.CheckUnit(driver.UnitInput{Name: unit, Files: []driver.UnitFile{{Path: "sound.mk", Text: text}}})
	}
}

// oracleAccepted generates programs of profile p from base until n are
// accepted, checking each on the session, with s run seeds each.
func oracleAccepted(t testing.TB, check UnitChecker, label string, p Profile, base uint64, first, n, s int) ([]SoundProgram, [][]uint64, int) {
	t.Helper()
	var progs []SoundProgram
	var seeds [][]uint64
	i := first
	for ; len(progs) < n; i++ {
		if i-first > 50*n {
			t.Fatalf("%d programs of %s give fewer than %d accepted", i, p, n)
		}
		prog := GenerateSound(p, ProgramSeed(base, i))
		out := check(fmt.Sprintf("oracle/%s/gen/%d", label, i), prog.Text)
		switch c, _ := classifySound(out.Report); c {
		case "accepted":
			progs = append(progs, prog)
			seeds = append(seeds, RunSeeds(prog.Seed, s))
		case "defect", "ice":
			t.Fatalf("program %d of %s (seed %#x) is a generator %s:\n%s", i, p, prog.Seed, c, out.Report.Text(out.Sources))
		}
	}
	return progs, seeds, i
}

func TestOracle_BatchShape(t *testing.T) {
	t.Parallel()
	var progs []SoundProgram
	var seeds [][]uint64
	for i := range 3 {
		p := GenerateSound(ProfileOracle, ProgramSeed(OracleQuickBase, i))
		progs = append(progs, p)
		seeds = append(seeds, RunSeeds(p.Seed, 2))
	}
	progs[2].Params = []string{"k", "arena", "io"} // the full entry's arguments
	files := OracleBatch(progs, seeds)
	var got strings.Builder
	for _, f := range files {
		if strings.HasSuffix(f.Path, "/p.mk") {
			fmt.Fprintf(&got, "==== %s: %d bytes\n", f.Path, len(f.Text))
			continue
		}
		fmt.Fprintf(&got, "==== %s\n%s", f.Path, f.Text)
	}
	path := filepath.Join("testdata", "oracle_batch.golden")
	if *update {
		if err := os.WriteFile(path, []byte(got.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to write it)", err)
	}
	if string(want) != got.String() {
		t.Errorf("OracleBatch's files differ from %s:\n%s", path, got.String())
	}
	for i, f := range files[1 : len(files)-1] {
		if f.Text != progs[i].Text {
			t.Errorf("%s is not program %d's text unchanged", f.Path, i)
		}
	}
	if i64Lit(1<<63) != "(-9223372036854775807 -% 1)" || i64Lit(1<<64-1) != "-1" {
		t.Errorf("i64Lit: %s %s", i64Lit(1<<63), i64Lit(1<<64-1))
	}
}

// BenchmarkOracleBatch is the oracle's speed benchmark (target: at least 20
// programs per second, in batches of 128): each iteration generates and
// checks OracleBatchMax accepted programs of profile oracle (base
// OracleQuickBase+1, continuing where the last iteration stopped), 4 seeds
// each, and runs them through an LLVM dev build, an LLVM release build, a
// --backend=native dev build and the evaluator half on the host target. The
// programs/s metric is the whole iteration's rate. Run it alone, under the
// machine lock, with -benchtime Nx (each iteration takes seconds).
// oracleBenchRounds counts BenchmarkOracleBatch's calls in this process.
var oracleBenchRounds atomic.Int64

func BenchmarkOracleBatch(b *testing.B) {
	s := soundSess(b)
	check := sessChecker(s)
	target := driver.HostTarget().Name
	next, total, diffs := 0, 0, 0
	// The testing package calls a benchmark more than once (b.N 1, then
	// the measured N) on the one shared session, which refuses a unit
	// name it has seen: each call names its batches by its own round.
	round := oracleBenchRounds.Add(1)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var progs []SoundProgram
		var seeds [][]uint64
		progs, seeds, next = oracleAccepted(b, check, fmt.Sprintf("bench/r%d/b%d", round, i), ProfileOracle, OracleQuickBase+1, next, OracleBatchMax, 4)
		or := runOracleBatch(b, check, fmt.Sprintf("bench-r%d-%d", round, i), progs, seeds, nil, target)
		total += or.programs
		diffs += len(or.diffs)
	}
	b.StopTimer()
	if diffs > 0 {
		b.Errorf("%d differences in %d programs: run TestOracle_Long to minimise and record them", diffs, total)
	}
	b.ReportMetric(float64(total)/b.Elapsed().Seconds(), "programs/s")
}

// reportDiffs fails the test once per difference in diffs with what a
// record needs.
func reportDiffs(t *testing.T, or *oracleRun, target string, diffs []OracleDiff) {
	t.Helper()
	for _, d := range diffs {
		t.Errorf("miscompile on %s: program %d seed %#x k %#x: %s (trapped: %q, native %v): %s, owner %s (oracle4_known.txt would tolerate it as %q)\n%s",
			target, d.Program, d.Seed, d.K, oracleValues(d), d.Trapped, d.NativeTrapped, d.Presentation, d.Owner,
			OracleKnown{Target: target, Gen: GenVersion, Seed: d.Seed, K: d.K, Presentation: d.Presentation}.String(), numbered(or.progs[d.Program].Text))
	}
}

// oracleValues spells d's values, eval "-" when the evaluator did not run.
func oracleValues(d OracleDiff) string {
	eval := "-"
	if d.HasEval {
		eval = fmt.Sprint(d.Eval)
	}
	return fmt.Sprintf("eval %s dev %d release %d native %d", eval, d.Dev, d.Release, d.Native)
}

// judgeKnown fails the test for every difference of the batches ors that
// oracle4_known.txt does not list and for every entry of target that no
// difference of any of them reproduced, and logs the tolerated ones.
func judgeKnown(t *testing.T, target string, ors ...*oracleRun) {
	t.Helper()
	known, err := LoadOracleKnown()
	if err != nil {
		t.Fatal(err)
	}
	staleIn := map[int]int{} // an entry's line: the batches it is stale in
	var stale []OracleKnown
	for _, or := range ors {
		tolerated, unlisted, st := known.Judge(target, or.diffs)
		reportDiffs(t, or, target, unlisted)
		for _, k := range st {
			if staleIn[k.Line]++; staleIn[k.Line] == len(ors) {
				stale = append(stale, k)
			}
		}
		for _, d := range tolerated {
			t.Logf("known divergence on %s: program seed %#x k %#x: %s, owner %s", target, d.Seed, d.K, d.Presentation, d.Owner)
		}
	}
	for _, k := range stale {
		t.Errorf("oracle4_known.txt:%d: %s no longer reproduces on %s: remove the entry", k.Line, k, target)
	}
}

// TestOracle_Quick is the quick set: profile oracle, base
// OracleQuickBase, 64 accepted programs, 4 seeds each, one batch: an LLVM
// dev build, an LLVM release build, a --backend=native dev build and the
// evaluator half; then two shape programs of every kind and the programs
// of the forms oracleshape_known.txt lists for the evaluator alone
// (oracleShapeQuick), 4 seeds each, in batches of their own
// (OracleShapeBatches), so a shape program internal/native leaves to LLVM
// shares no pack with another program. All four sides are equal but for
// the divergences oracle4_known.txt lists, each of which must still
// reproduce. The evaluator must run every generated program (a refusal
// fails the set, so its side is never compared on fewer) and every shape
// program but those compared on their compiled sides alone. The native
// side must emit some generated program's code itself (internal/native
// falls back to LLVM per pack), or it would compare nothing LLVM dev does
// not, and every pack of a shape batch of kinds it emits. Its time is
// logged, never asserted. The Linux leaf cross-builds the same batches and
// runs them in WSL, only with MK_LINUX=1 under the WSL lock.
func TestOracle_Quick(t *testing.T) {
	s := soundSess(t)
	check := sessChecker(s)
	t0 := time.Now()
	progs, seeds, _ := oracleAccepted(t, check, "quick", ProfileOracle, OracleQuickBase, 0, 64, 4)
	shapes := oracleShapeQuick(t)
	nshapes := 0
	for _, b := range shapes {
		nshapes += len(b.Programs)
	}
	gen := time.Since(t0)
	// The GenVersion 8 shapes among the quick set: programs with each.
	var views []string
	for id := sArmDiverge; id <= nShapes; id++ {
		n := 0
		for _, p := range progs {
			if slices.Contains(p.Shapes, uint16(id)) {
				n++
			}
		}
		if n > 0 {
			views = append(views, fmt.Sprintf("S%02d %d", id, n))
		}
	}
	t.Logf("quick set: %d generated programs, %d shape programs in %d batches; with a view shape: %s", len(progs), nshapes, len(shapes), strings.Join(views, ", "))
	targets := []string{driver.HostTarget().Name}
	if linuxRun() && targets[0] != "x86_64-linux" {
		targets = append(targets, "x86_64-linux")
	}
	for _, target := range targets {
		t.Run(target, func(t *testing.T) {
			if target == "x86_64-linux" && driver.HostTarget().Name != target {
				needWSLRun(t, target, true)
			}
			or := runOracleBatch(t, check, "quick", progs, seeds, nil, target)
			if or.noEval != 0 {
				t.Errorf("the evaluator ran %d of %d programs; it must run every one", len(progs)-or.noEval, len(progs))
			}
			nat, fb, why := or.cover.counts()
			if nat == 0 {
				t.Errorf("the native side emitted no program pack itself (%d fell back: %v): it compared nothing LLVM dev does not", fb, why)
			}
			t.Logf("quick set on %s: %d programs, %d calls, %d differences; native side: %d program packs emitted by internal/native, %d fell back %v; generate and check %v, builds dev %d ms, release %d ms, native %d ms, runs %d+%d+%d ms, evaluator half %v, total %v (oracle cache %s was %s)",
				target, len(progs), 4*len(progs), len(or.diffs), nat, fb, why, gen.Round(time.Millisecond), or.dev.BuildMS, or.rel.BuildMS, or.nat.BuildMS, or.dev.RunMS, or.rel.RunMS, or.nat.RunMS,
				or.evalTime.Round(time.Millisecond), (gen + or.totalTime).Round(time.Millisecond), OracleCacheDir(), map[bool]string{true: "warm", false: "cold"}[or.warm])
			ors := []*oracleRun{or}
			for bi, b := range shapes {
				var bseeds [][]uint64
				for _, p := range b.Programs {
					bseeds = append(bseeds, RunSeeds(p.Seed, 4))
				}
				sor := runOracleShapeBatch(t, check, fmt.Sprintf("quick-shape%d", bi), b, bseeds, nil, target)
				ors = append(ors, sor)
				nat, fb, why := sor.cover.counts()
				t.Logf("quick set on %s, shape batch %d (native %v): %d programs (%d compared without the evaluator), %d differences; native side: %d program packs emitted by internal/native, %d fell back %v; total %v",
					target, bi, b.Native, len(b.Programs), sor.noEval, len(sor.diffs), nat, fb, why, sor.totalTime.Round(time.Millisecond))
			}
			judgeKnown(t, target, ors...)
		})
	}
}

// oraclePlantable is the first program of progs from index first on whose
// Run has no early return (GenVersion 8's diverging arms and else blocks
// return h), so a planted ending runs on every seed.
func oraclePlantable(t testing.TB, progs []SoundProgram, first int) int {
	t.Helper()
	for i := first; i < len(progs); i++ {
		if _, run, _ := strings.Cut(progs[i].Text, "export Run("); strings.Count(run, "return h") == 1 {
			return i
		}
	}
	t.Fatalf("no program from index %d on runs to its ending on every path", first)
	return -1
}

// TestOracle_PlantedDifference: a batch whose compiled sides all run a
// different text for one program (its Run folds k with 37 in place of 31)
// must show that program, on every seed, as "eval differs; dev = release =
// native", and nothing else.
func TestOracle_PlantedDifference(t *testing.T) {
	t.Parallel()
	s := soundSess(t)
	check := sessChecker(s)
	progs, seeds, _ := oracleAccepted(t, check, "planted", ProfileOracle, OracleQuickBase^0x504c414e54, 0, 6, 2)
	planted := oraclePlantable(t, progs, 3)
	native := plantNative(t, progs, planted, "h = h *% 37 +% k\n    return h")
	plants := map[OracleSide][]SoundProgram{SideDev: native, SideRelease: native, SideNative: native}
	or := runOracleBatch(t, check, "planted", progs, seeds, plants, driver.HostTarget().Name)
	if len(or.diffs) != len(seeds[planted]) {
		t.Fatalf("%d differences, want %d (program %d's seeds): %+v", len(or.diffs), len(seeds[planted]), planted, or.diffs)
	}
	for _, d := range or.diffs {
		if d.Program != planted || d.Presentation != "eval differs; dev = release = native" || d.Owner != "borrow" || !slices.Equal(d.Out, []OracleSide{SideEval}) {
			t.Errorf("difference %+v, want program %d, eval differs; dev = release = native, owner borrow", d, planted)
		}
		// The evaluator's value was read bit by bit: it is the unplanted
		// program's, so dev = 31*x + k and eval = ... differ only there.
		if d.Eval == d.Dev {
			t.Errorf("program %d seed %d: the evaluator's value read bit by bit equals dev's", d.Program, d.SeedIndex)
		}
	}
}

// soundEnv reads an MK_SOUND_* switch.
func soundEnv(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

// soundBase is MK_SOUND_BASE, default DefaultSoundBase.
func soundBase(t testing.TB) uint64 {
	var b uint64
	if _, err := fmt.Sscanf(soundEnv("MK_SOUND_BASE", fmt.Sprintf("%#x", DefaultSoundBase)), "0x%x", &b); err != nil {
		t.Fatalf("MK_SOUND_BASE: want 0x<hex>: %v", err)
	}
	return b
}

// OracleRecord is the long set's run record, runs/<label>-oracle.json.
type OracleRecord struct {
	Label        string            `json:"label"`
	Kind         string            `json:"kind"`
	GenVersion   int               `json:"gen_version"`
	Profile      string            `json:"profile"`
	Base         string            `json:"base"`
	First        int               `json:"first"`
	Next         int               `json:"next"`
	Seeds        int               `json:"seeds"`
	Target       string            `json:"target"`
	Programs     int               `json:"programs"`
	Calls        int               `json:"calls"`
	Batches      int               `json:"batches"`
	Builds       int               `json:"builds"`
	Differences  int               `json:"differences"`
	Records      []string          `json:"records"`
	WallSeconds  float64           `json:"wall_seconds"`
	ProgramsPerS float64           `json:"programs_per_s"`
	BuildMSMean  float64           `json:"build_ms_mean"`
	Machine      Machine           `json:"machine"`
	Build        string            `json:"build"`
	Command      map[string]string `json:"command"`
}

// TestOracle_Long is the long set (MK_SOUND=1): the shape programs of
// OracleBatchMax/len(OracleShapeKinds) programs of every kind from the
// run's base, in their batches (OracleShapeBatches), then batches of 128
// accepted oracle-profile programs, 4 seeds each, for MK_SOUND_SECONDS
// (default 600), on the host target; each difference minimised and
// recorded under tests/soundness/miscompile/open/, and the run record
// written as runs/<label>-oracle.json. Run it in the background under the
// machine lock (go run ./tools/gate lock -- go test -run '^TestOracle_Long$'
// -timeout 0 ./internal/corpus).
func TestOracle_Long(t *testing.T) {
	if os.Getenv("MK_SOUND") != "1" {
		t.Skip("MK_SOUND=1 not set")
	}
	s := soundSess(t)
	check := sessChecker(s)
	secs := 600
	fmt.Sscanf(soundEnv("MK_SOUND_SECONDS", "600"), "%d", &secs)
	base := soundBase(t)
	first := 0
	fmt.Sscanf(soundEnv("MK_SOUND_FIRST", "0"), "%d", &first)
	target := driver.HostTarget().Name
	label := soundEnv("MK_SOUND_LABEL", fmt.Sprintf("%s-oracle-%016x-%d", time.Now().Format("2006-01-02"), base, first))
	rec := &OracleRecord{Label: label, Kind: "oracle", GenVersion: GenVersion, Profile: ProfileOracle.String(), Base: fmt.Sprintf("%#016x", base),
		First: first, Seeds: 4, Target: target, Records: []string{}, Machine: soundMachine(), Build: fmt.Sprintf("%x", driver.BuildID()),
		Command: map[string]string{"test": "TestOracle_Long", "MK_SOUND_SECONDS": fmt.Sprint(secs), "MK_SOUND_BASE": fmt.Sprintf("%#x", base), "MK_SOUND_FIRST": fmt.Sprint(first), "MK_STD": os.Getenv("MK_STD"), "MK_MACHINE": os.Getenv("MK_MACHINE")}}
	t0 := time.Now()
	deadline := t0.Add(time.Duration(secs) * time.Second)
	next := first
	var buildMS int64
	// The shape programs first: every kind, from the run's base, composed by
	// oracleshape_known.txt, in batches of their own.
	known, err := LoadOracleShapeKnown()
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range OracleShapeBatches(OracleShapeSet(base, OracleBatchMax/len(OracleShapeKinds), known)) {
		var seeds [][]uint64
		for _, p := range b.Programs {
			seeds = append(seeds, RunSeeds(p.Seed, 4))
		}
		or := runOracleShapeBatch(t, check, fmt.Sprintf("long%d", rec.Batches), b, seeds, nil, target)
		oracleLongRecord(t, check, rec, label, or, target, true)
		buildMS += or.dev.BuildMS + or.rel.BuildMS + or.nat.BuildMS
	}
	for time.Now().Before(deadline) {
		var progs []SoundProgram
		var seeds [][]uint64
		progs, seeds, next = oracleAccepted(t, check, fmt.Sprintf("%s/b%d", label, rec.Batches), ProfileOracle, base, next, OracleBatchMax, 4)
		or := oracleLongBatch(t, check, rec, label, progs, seeds, nil, target, true)
		buildMS += or.dev.BuildMS + or.rel.BuildMS + or.nat.BuildMS
	}
	rec.Next = next
	rec.WallSeconds = time.Since(t0).Seconds()
	rec.ProgramsPerS = float64(rec.Programs) / rec.WallSeconds
	if rec.Builds > 0 {
		rec.BuildMSMean = float64(buildMS) / float64(rec.Builds)
	}
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(soundRoot(t), "runs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, label+".json"), append(b, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("oracle long set on %s: %d programs, %d calls, %d batches, %d differences in %.0f s: %.1f programs/s (base %#x, first %d, next %d)",
		target, rec.Programs, rec.Calls, rec.Batches, rec.Differences, rec.WallSeconds, rec.ProgramsPerS, base, first, next)
}

// oracleLongBatch is one batch of the long set: progs (on every compiled
// side native, nil for progs; a test plants a trap there) through runOracleBatch,
// which bisects a batch that exits non-zero; the record counts the
// builds, the bisection's included, and only the programs and calls the
// comparison judged (OracleCompared). With minimise each difference is
// minimised and written under tests/soundness/miscompile/open/, one record
// per program, and fails the test.
func oracleLongBatch(t testing.TB, check UnitChecker, rec *OracleRecord, label string, progs []SoundProgram, seeds [][]uint64, native []SoundProgram, target string, minimise bool) *oracleRun {
	t.Helper()
	var plants map[OracleSide][]SoundProgram
	if native != nil {
		plants = map[OracleSide][]SoundProgram{SideDev: native, SideRelease: native, SideNative: native}
	}
	or := runOracleBatch(t, check, fmt.Sprintf("long%d", rec.Batches), progs, seeds, plants, target)
	oracleLongRecord(t, check, rec, label, or, target, minimise)
	return or
}

// oracleLongRecord counts the batch or, run on target, in the long set's
// record and, with minimise, minimises and records each of its differences (oracleLongBatch).
func oracleLongRecord(t testing.TB, check UnitChecker, rec *OracleRecord, label string, or *oracleRun, target string, minimise bool) {
	t.Helper()
	progs := or.progs
	rec.Batches++
	rec.Builds += len(OracleCompiled) + or.devBisect + or.relBisect + or.natBisect
	rec.Programs += or.programs
	rec.Calls += or.calls
	rec.Differences += len(or.diffs)
	done := map[int]bool{}
	for _, d := range or.diffs {
		if done[d.Program] || !minimise {
			continue // one record per program
		}
		done[d.Program] = true
		p := progs[d.Program]
		text, st := OracleMinimise(check, or.runners, or.dir, fmt.Sprintf("%s/m%d", label, d.Program), p, d, target)
		path, err := WriteMiscompile(soundRoot(t), MiscompileOf(d, p, target, label, text, st))
		if err != nil {
			t.Fatal(err)
		}
		rec.Records = append(rec.Records, filepath.ToSlash(path))
		t.Errorf("miscompile: %s (program seed %#x k %#x, %s, owner %s): file it with its owner", path, d.Seed, d.K, d.Presentation, d.Owner)
	}
	t.Logf("batch %d: %d programs, %d compared, %d differences (builds dev %d ms, release %d ms, native %d ms, bisection builds %d+%d+%d)",
		rec.Batches, len(progs), or.programs, len(or.diffs), or.dev.BuildMS, or.rel.BuildMS, or.nat.BuildMS, or.devBisect, or.relBisect, or.natBisect)
}
