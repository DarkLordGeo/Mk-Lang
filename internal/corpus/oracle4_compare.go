// Why: a miscompile can live in any of the four ways an oracle program runs:
// the compile-time evaluator, an LLVM dev build, an LLVM release build and a
// --backend=native dev build. A difference must name the ways out of line
// and the area that owns them, and a program the evaluator cannot run must
// still have its compiled ways compared.
//
// What: OracleSide (its name, build profile and Runner), OracleOutcome,
// DiffOwner, OracleDiff, CompareOracle and OracleCompared.
//
// How: each call's outcomes (a value, or a trap) are grouped into classes of
// equal outcomes. The largest class is in line, and a tie goes to the class
// that holds the evaluator, which is listed first. Every side outside it is
// out of line. When every side stands alone, all of them are.

package corpus

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"mk/internal/driver"
)

// OracleSide is one way an oracle program runs.
type OracleSide uint8

const (
	SideEval    OracleSide = iota // the compile-time evaluator (OracleEvalSeam)
	SideDev                       // an LLVM dev build
	SideRelease                   // an LLVM release build: -O3 and ThinLTO, as mk build --release
	SideNative                    // a --backend=native dev build
)

// OracleSides is every side, in comparison order.
var OracleSides = [...]OracleSide{SideEval, SideDev, SideRelease, SideNative}

// OracleCompiled is the compiled sides, in the order CompareOracle and
// OracleCompared take their executions.
var OracleCompiled = [...]OracleSide{SideDev, SideRelease, SideNative}

// String is the side's name in a presentation: eval, dev, release or native.
func (s OracleSide) String() string {
	switch s {
	case SideEval:
		return "eval"
	case SideDev:
		return "dev"
	case SideRelease:
		return "release"
	case SideNative:
		return "native"
	}
	return fmt.Sprintf("side(%d)", uint8(s))
}

// Profile is a compiled side's build profile as Runner.Build takes it:
// release for SideRelease, dev for the others.
func (s OracleSide) Profile() string {
	if s == SideRelease {
		return "release"
	}
	return "dev"
}

// OracleSideRunner is the Runner that builds compiled side s's executables
// from the batches under root: cfg with the native backend for SideNative
// and LLVM for the others, ThinLTO on (a release build then links as mk
// build --release does), and the executables under exeDir/<side>, so no two
// sides share an executable's path.
func OracleSideRunner(root string, cfg driver.Config, exeDir string, s OracleSide) *Runner {
	cfg.Backend = driver.BackendLLVM
	if s == SideNative {
		cfg.Backend = driver.BackendNative
	}
	cfg.LTOOff = false
	return NewRunner(root, cfg, filepath.Join(exeDir, s.String()))
}

// oracleSideOf is the compiled side that r builds in profile.
func oracleSideOf(r *Runner, profile string) OracleSide {
	switch {
	case r.cfg.Backend == driver.BackendNative:
		return SideNative
	case profile == "release":
		return SideRelease
	}
	return SideDev
}

// OracleOutcome is one side's outcome of a call: a value, or a trap (no
// value; a compiled side only).
type OracleOutcome struct {
	Side    OracleSide
	Trapped bool
	Val     int64 // when not Trapped
}

// same reports whether o and p are the same outcome: two traps, or two
// equal values.
func (o OracleOutcome) same(p OracleOutcome) bool {
	return o.Trapped == p.Trapped && (o.Trapped || o.Val == p.Val)
}

// DiffOwner names how a difference among outs presents, the area that owns
// it, and the sides out of line; all three are empty when every outcome is
// the same. outs lists the evaluator first when it ran, then the compiled
// sides in OracleCompiled order. The largest class of equal outcomes is in
// line, a tie going to the evaluator's class; with no class of two, every
// side is out of line ("all four differ"). The owner is codegen when an LLVM
// side is out of line, else native when the native backend is, else borrow
// (the evaluator alone differs from every compiled side, which agree).
func DiffOwner(outs []OracleOutcome) (presentation, owner string, out []OracleSide) {
	var classes [][]int // indexes into outs, in order of first appearance
	for i, o := range outs {
		c := slices.IndexFunc(classes, func(cl []int) bool { return outs[cl[0]].same(o) })
		if c < 0 {
			classes = append(classes, []int{i})
		} else {
			classes[c] = append(classes[c], i)
		}
	}
	if len(classes) <= 1 {
		return "", "", nil
	}
	in := -1
	if len(classes) < len(outs) {
		for c := range classes {
			// Strictly larger only: on a tie the earlier class stays, and
			// classes[0] holds outs[0], the evaluator when it ran.
			if in < 0 || len(classes[c]) > len(classes[in]) {
				in = c
			}
		}
	}
	var inSides []OracleSide
	for i, o := range outs {
		if in >= 0 && slices.Contains(classes[in], i) {
			inSides = append(inSides, o.Side)
		} else {
			out = append(out, o.Side)
		}
	}
	switch {
	case in < 0:
		presentation = map[int]string{2: "both differ", 3: "all three differ", 4: "all four differ"}[len(outs)]
	case len(out) == 1:
		presentation = fmt.Sprintf("%s differs; %s", out[0], joinSides(inSides, " = "))
	default:
		presentation = fmt.Sprintf("%s differ; %s", joinSides(out, ", "), joinSides(inSides, " = "))
	}
	switch {
	case slices.Contains(out, SideDev) || slices.Contains(out, SideRelease):
		owner = "codegen"
	case slices.Contains(out, SideNative):
		owner = "native"
	default:
		owner = "borrow"
	}
	return presentation, owner, out
}

func joinSides(ss []OracleSide, sep string) string {
	names := make([]string, len(ss))
	for i, s := range ss {
		names[i] = s.String()
	}
	return strings.Join(names, sep)
}

// OracleDiff is one difference among the executions of a call.
type OracleDiff struct {
	Program, SeedIndex int
	Seed, K            uint64
	// HasEval: the evaluator ran the program. Without it only the compiled
	// sides were compared, and Eval is 0.
	HasEval                    bool
	Eval, Dev, Release, Native int64
	// Trapped names the LLVM executions that trapped: "dev", "release",
	// "dev, release" or "".
	Trapped string
	// NativeTrapped: the --backend=native execution trapped.
	NativeTrapped bool
	Out           []OracleSide // the sides out of line (DiffOwner)
	Presentation  string       // "native differs; eval = dev = release", ...
	Owner         string       // codegen, native or borrow (DiffOwner)
}

// CompareOracle compares the executions of a batch and returns every
// difference, in program then seed order. eval[i] is the evaluator's values
// of program i, nil when the evaluator could not run it (its compiled sides
// are then compared among themselves). runs are the compiled executions in
// OracleCompiled order: dev, release, native; the oracle passes all three. A
// call some execution did not run (after a trap no bisection reached) is not
// compared.
func CompareOracle(progs []SoundProgram, seeds [][]uint64, eval [][]int64, runs ...*NativeRun) []OracleDiff {
	if len(runs) > len(OracleCompiled) {
		panic(fmt.Sprintf("CompareOracle: %d compiled executions, at most %d", len(runs), len(OracleCompiled)))
	}
	var out []OracleDiff
	for i := range progs {
		hasEval := eval != nil && eval[i] != nil
		for j := range seeds[i] {
			if !ranAll(runs, i, j) {
				continue // after a trap no bisection reached: not run
			}
			d := OracleDiff{Program: i, SeedIndex: j, Seed: progs[i].Seed, K: seeds[i][j], HasEval: hasEval}
			var outs []OracleOutcome
			if hasEval {
				d.Eval = eval[i][j]
				outs = append(outs, OracleOutcome{Side: SideEval, Val: d.Eval})
			}
			var traps []string
			for k, r := range runs {
				side := OracleCompiled[k]
				o := OracleOutcome{Side: side, Trapped: !r.Got[i][j], Val: r.Vals[i][j]}
				if o.Trapped {
					o.Val = 0
				}
				switch side {
				case SideDev:
					d.Dev = r.Vals[i][j]
				case SideRelease:
					d.Release = r.Vals[i][j]
				case SideNative:
					d.Native = r.Vals[i][j]
					d.NativeTrapped = r.TrappedAt(i, j)
				}
				if side != SideNative && r.TrappedAt(i, j) {
					traps = append(traps, side.String())
				}
				outs = append(outs, o)
			}
			d.Trapped = strings.Join(traps, ", ")
			d.Presentation, d.Owner, d.Out = DiffOwner(outs)
			if d.Out != nil {
				out = append(out, d)
			}
		}
	}
	return out
}

// ranAll reports whether every execution of runs ran call (i, j).
func ranAll(runs []*NativeRun, i, j int) bool {
	for _, r := range runs {
		if !r.Ran(i, j) {
			return false
		}
	}
	return true
}

// OracleCompared counts what a batch's comparison judged: the calls every
// compiled execution of runs ran (Ran), and the programs every call of
// which they did (the record counts only programs whose values were
// compared).
func OracleCompared(seeds [][]uint64, runs ...*NativeRun) (programs, calls int) {
	for i := range seeds {
		all := true
		for j := range seeds[i] {
			if ranAll(runs, i, j) {
				calls++
			} else {
				all = false
			}
		}
		if all {
			programs++
		}
	}
	return programs, calls
}
