// Why: the four-way comparison decides which side of an oracle call is out
// of line and who owns it; every way the four outcomes can split must name
// the right sides, and a difference on any one side must be caught.
// What: TestOracle_DiffOwnerPartitions (every partition of four sides and of
// the three compiled sides), TestOracle_CompareInjected (a differing or
// trapping native result, an evaluator-less program, the three-way form),
// TestOracle_SideRunners (each side's Runner, the batch names, the
// minimiser's sides) and TestOracle_MiscompileSeeds.
// How: synthetic outcomes and executions, no build.

package corpus

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mk/internal/driver"
)

// partitionOutcomes is one outcome per side of sides, side i taking class
// classes[i]: class c is the value 100+c, or a trap when c is 9.
func partitionOutcomes(sides []OracleSide, classes string) []OracleOutcome {
	var outs []OracleOutcome
	for i, s := range sides {
		c := int(classes[i] - '0')
		outs = append(outs, OracleOutcome{Side: s, Trapped: c == 9, Val: int64(100 + c)})
	}
	return outs
}

func TestOracle_DiffOwnerPartitions(t *testing.T) {
	t.Parallel()
	all := []OracleSide{SideEval, SideDev, SideRelease, SideNative}
	noEval := []OracleSide{SideDev, SideRelease, SideNative}
	threeWay := []OracleSide{SideEval, SideDev, SideRelease}
	for _, c := range []struct {
		sides   []OracleSide
		classes string // the class of each side, in order
		pres    string
		owner   string
	}{
		// The 15 partitions of eval, dev, release, native.
		{all, "0000", "", ""},
		{all, "0001", "native differs; eval = dev = release", "native"},
		{all, "0010", "release differs; eval = dev = native", "codegen"},
		{all, "0011", "release, native differ; eval = dev", "codegen"},
		{all, "0012", "release, native differ; eval = dev", "codegen"},
		{all, "0100", "dev differs; eval = release = native", "codegen"},
		{all, "0101", "dev, native differ; eval = release", "codegen"},
		{all, "0102", "dev, native differ; eval = release", "codegen"},
		{all, "0110", "dev, release differ; eval = native", "codegen"},
		{all, "0111", "eval differs; dev = release = native", "borrow"},
		{all, "0112", "eval, native differ; dev = release", "native"},
		{all, "0120", "dev, release differ; eval = native", "codegen"},
		{all, "0121", "eval, release differ; dev = native", "codegen"},
		{all, "0122", "eval, dev differ; release = native", "codegen"},
		{all, "0123", "all four differ", "codegen"},
		// The 5 partitions of the compiled sides of a program the
		// evaluator cannot run.
		{noEval, "000", "", ""},
		{noEval, "001", "native differs; dev = release", "native"},
		{noEval, "010", "release differs; dev = native", "codegen"},
		{noEval, "011", "dev differs; release = native", "codegen"},
		{noEval, "012", "all three differ", "codegen"},
		// The three-way form keeps its presentations.
		{threeWay, "001", "release differs; eval = dev", "codegen"},
		{threeWay, "010", "dev differs; eval = release", "codegen"},
		{threeWay, "011", "eval differs; dev = release", "borrow"},
		{threeWay, "012", "all three differ", "codegen"},
		// Traps are outcomes: two traps agree, a trap differs from a value.
		{all, "0009", "native differs; eval = dev = release", "native"},
		{all, "0999", "eval differs; dev = release = native", "borrow"},
		{all, "0990", "dev, release differ; eval = native", "codegen"},
	} {
		t.Run(fmt.Sprintf("%d-%s", len(c.sides), c.classes), func(t *testing.T) {
			pres, owner, out := DiffOwner(partitionOutcomes(c.sides, c.classes))
			if pres != c.pres || owner != c.owner {
				t.Errorf("DiffOwner = %q, %q; want %q, %q", pres, owner, c.pres, c.owner)
			}
			// The sides out of line are the ones the presentation names
			// before its ';', every side when all differ.
			var want []OracleSide
			if c.pres != "" {
				named, _, _ := strings.Cut(c.pres, ";")
				for _, s := range c.sides {
					if strings.HasPrefix(named, "all ") || strings.Contains(named, s.String()) {
						want = append(want, s)
					}
				}
			}
			if !slices.Equal(out, want) {
				t.Errorf("out of line %v, want %v", out, want)
			}
		})
	}
}

// fourRuns is three compiled executions of programs whose every call
// returned vals.
func fourRuns(vals [][]int64) (dev, rel, nat *NativeRun) {
	mk := func() *NativeRun {
		n := &NativeRun{Trap: [2]int{-1, -1}}
		for _, v := range vals {
			n.Vals = append(n.Vals, slices.Clone(v))
			got := make([]bool, len(v))
			for j := range got {
				got[j] = true
			}
			n.Got = append(n.Got, got)
		}
		return n
	}
	return mk(), mk(), mk()
}

// TestOracle_CompareInjected: a fourth-side result that differs, or traps,
// on one call is that call's only difference, out of line alone and owned by
// the native backend; a program the evaluator cannot run (no eval row) has
// its compiled sides compared, and the same injection is caught there; the
// three-way form a caller may still pass compares eval, dev and release.
func TestOracle_CompareInjected(t *testing.T) {
	t.Parallel()
	progs := []SoundProgram{{Seed: 0xa}, {Seed: 0xb}}
	seeds := [][]uint64{{1, 2}, {3}}
	vals := [][]int64{{10, 20}, {30}}
	eval := [][]int64{{10, 20}, {30}}
	dev, rel, nat := fourRuns(vals)
	if d := CompareOracle(progs, seeds, eval, dev, rel, nat); len(d) != 0 {
		t.Fatalf("equal executions: differences %+v", d)
	}
	nat.Vals[0][1] = 21
	d := CompareOracle(progs, seeds, eval, dev, rel, nat)
	if len(d) != 1 || d[0].Program != 0 || d[0].SeedIndex != 1 || d[0].K != 2 || d[0].Native != 21 || !d[0].HasEval ||
		d[0].Presentation != "native differs; eval = dev = release" || d[0].Owner != "native" || !slices.Equal(d[0].Out, []OracleSide{SideNative}) {
		t.Fatalf("an injected native value: differences %+v", d)
	}
	if p, c := OracleCompared(seeds, dev, rel, nat); p != 2 || c != 3 {
		t.Errorf("OracleCompared = %d programs, %d calls; want 2 and 3", p, c)
	}
	// The three-way form does not see the native side.
	if d := CompareOracle(progs, seeds, eval, dev, rel); len(d) != 0 {
		t.Errorf("three-way: differences %+v", d)
	}
	// A native trap on program 1.
	nat.Vals[0][1] = 20
	nat.Got[1][0] = false
	nat.Trapped = [][]bool{{false, false}, {true}}
	d = CompareOracle(progs, seeds, eval, dev, rel, nat)
	if len(d) != 1 || d[0].Program != 1 || !d[0].NativeTrapped || d[0].Trapped != "" ||
		d[0].Presentation != "native differs; eval = dev = release" || d[0].Owner != "native" {
		t.Fatalf("an injected native trap: differences %+v", d)
	}
	// A native call no bisection reached is not compared.
	nat.Trapped[1][0] = false
	if d := CompareOracle(progs, seeds, eval, dev, rel, nat); len(d) != 0 {
		t.Errorf("a call native never ran: differences %+v", d)
	}
	if p, c := OracleCompared(seeds, dev, rel, nat); p != 1 || c != 2 {
		t.Errorf("OracleCompared = %d programs, %d calls; want 1 and 2", p, c)
	}
	// Program 1 without the evaluator: its compiled sides alone.
	dev, rel, nat = fourRuns(vals)
	eval[1] = nil
	if d := CompareOracle(progs, seeds, eval, dev, rel, nat); len(d) != 0 {
		t.Fatalf("no evaluator, equal compiled sides: differences %+v", d)
	}
	nat.Vals[1][0] = 31
	d = CompareOracle(progs, seeds, eval, dev, rel, nat)
	if len(d) != 1 || d[0].Program != 1 || d[0].HasEval || d[0].Eval != 0 ||
		d[0].Presentation != "native differs; dev = release" || d[0].Owner != "native" {
		t.Fatalf("no evaluator, an injected native value: differences %+v", d)
	}
	// Without the evaluator, dev alone out of line is codegen's.
	nat.Vals[1][0] = 30
	dev.Vals[1][0] = 29
	d = CompareOracle(progs, seeds, eval, dev, rel, nat)
	if len(d) != 1 || d[0].Presentation != "dev differs; release = native" || d[0].Owner != "codegen" {
		t.Fatalf("no evaluator, an injected dev value: differences %+v", d)
	}
}

// TestOracle_SideRunners: each compiled side's Runner builds with its
// backend and profile, ThinLTO on, into executables of its own; a
// bisection's batches and a minimisation's are named apart per side and
// per minimisation.
func TestOracle_SideRunners(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	base := driver.Config{LTOOff: true, Backend: driver.BackendNative}
	dirs := map[string]bool{}
	for _, c := range []struct {
		s       OracleSide
		backend driver.BackendMode
		profile string
	}{
		{SideDev, driver.BackendLLVM, "dev"},
		{SideRelease, driver.BackendLLVM, "release"},
		{SideNative, driver.BackendNative, "dev"},
	} {
		r := OracleSideRunner(root, base, filepath.Join(root, "exe"), c.s)
		if r.cfg.Backend != c.backend || r.cfg.LTOOff || c.s.Profile() != c.profile || r.root != root {
			t.Errorf("%s: backend %d, LTOOff %v, profile %s, root %s", c.s, r.cfg.Backend, r.cfg.LTOOff, c.s.Profile(), r.root)
		}
		if got := oracleSideOf(r, c.s.Profile()); got != c.s {
			t.Errorf("oracleSideOf(%s's runner) = %s", c.s, got)
		}
		if dirs[r.dir] {
			t.Errorf("%s shares executable directory %s", c.s, r.dir)
		}
		dirs[r.dir] = true
	}
	subs := map[string]bool{}
	for _, s := range OracleCompiled {
		subs[oracleSubName("b0", s, "x86_64-windows", 1)] = true
	}
	if len(subs) != len(OracleCompiled) {
		t.Errorf("bisection batch names collide across sides: %v", subs)
	}
	if a, b := oracleMinName("run/m1", 1), oracleMinName("run/m2", 1); a == b || strings.ContainsAny(a, `/\:`) {
		t.Errorf("minimisation batch names %q and %q", a, b)
	}
	for _, c := range []struct {
		d         OracleDiff
		side, ref OracleSide
	}{
		{OracleDiff{HasEval: true, Out: []OracleSide{SideRelease}}, SideRelease, SideEval},
		{OracleDiff{HasEval: true, Out: []OracleSide{SideNative}}, SideNative, SideEval},
		{OracleDiff{HasEval: true, Out: []OracleSide{SideEval}}, SideDev, SideEval},
		{OracleDiff{HasEval: true, Out: []OracleSide{SideEval, SideNative}}, SideNative, SideEval},
		{OracleDiff{Out: []OracleSide{SideNative}}, SideNative, SideDev},
		{OracleDiff{Out: []OracleSide{SideDev}}, SideDev, SideRelease},
		{OracleDiff{Out: []OracleSide{SideDev, SideRelease, SideNative}}, SideDev, SideRelease},
	} {
		if side, ref := oracleMinSides(c.d); side != c.side || ref != c.ref {
			t.Errorf("oracleMinSides(%v, eval %v) = %s, %s; want %s, %s", c.d.Out, c.d.HasEval, side, ref, c.side, c.ref)
		}
	}
}

// TestOracle_MiscompileSeeds: the record's seed line carries every side's
// value, "-" for an evaluator that did not run and "trap" for a compiled
// side that trapped.
func TestOracle_MiscompileSeeds(t *testing.T) {
	t.Parallel()
	d := OracleDiff{K: 2, Dev: 3, Release: 3, Native: 0, NativeTrapped: true, Presentation: "native differs; dev = release", Owner: "native"}
	m := MiscompileOf(d, SoundProgram{Profile: ProfileOracle, Seed: 9}, "x86_64-windows", "l", "text", MinStats{})
	want := "k 0x0000000000000002 eval - dev 0x0000000000000003 release 0x0000000000000003 native trap"
	if m.Seeds != want || m.Owner != "native" || m.Oracle != d.Presentation {
		t.Errorf("record seeds %q owner %q oracle %q; want %q", m.Seeds, m.Owner, m.Oracle, want)
	}
}
