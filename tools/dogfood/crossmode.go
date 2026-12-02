// Why: a program must do the same whichever backend and profile built it;
// a case run in several modes (modes.go) shows a miscompilation as one mode
// differing from the others, which the expected files alone do not name.
//
// What: observation and observe (what one run of a case did), judged,
// CrossReport, crossDiff, crossModes, settle and compareRuns (each case's
// modes compared with its first); the known-mismatch list they settle
// against is crossmode_known.go's.
//
// How: judge keeps every run's exit and, for the streams the case judges,
// its stdout and stderr with the run's paths written back as $WORK,
// $CASES and {tmp}; after every run of a dogfood, crossModes compares on
// each target the modes that resolved the case to the same files with the
// first such mode, seed by seed. A mode that differs fails the case there,
// with a diff naming both modes and the line that would list it; a
// difference the known-mismatch list names exactly (what differed, both
// sides' exits and a digest of the differing runs) is tolerated, the
// mode's own failures of the case included, and a listed difference that
// reproduces otherwise, or not at all, fails.

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// diffKinds are what a cross-mode comparison looks at, in report order.
var diffKinds = []string{"exit", "stdout", "stderr"}

// observation is what one run of a case (one seed) did.
type observation struct {
	seed string
	// stdout and stderr are the streams the case judges, normalized
	// (Subst.normalize); nil for one it does not judge.
	stdout, stderr []byte
	code           int
	timedOut       bool
	err            string // the program did not start, or the runner failed
	// unreached is a seed the other mode ran and this one did not get
	// to: the case's budget, or its failures, stopped it first.
	unreached bool
}

// judged reports whether a run of the case judges its stdout and its
// stderr: a mode test case judges only the streams it has files for, since
// the rest is mk test's own report.
func judged(c *Case, s *Spec, rr *RunReport) (out, err bool) {
	return !s.SimTest || c.file("out", rr.Target, rr.Profile) != "", !s.SimTest || c.file("err", rr.Target, rr.Profile) != ""
}

func observe(c *Case, s *Spec, rr *RunReport, x Subst, res result) observation {
	o := observation{seed: x.Seed, code: res.code, timedOut: res.timedOut, err: res.err}
	out, err := judged(c, s, rr)
	if out {
		o.stdout = x.normalize(res.stdout)
	}
	if err {
		o.stderr = x.normalize(res.stderr)
	}
	return o
}

// exited is the run's end as compared: its exit code, or that it timed
// out or did not run.
func (o observation) exited() string {
	switch {
	case o.unreached:
		return "not reached"
	case o.err != "":
		return "did not run"
	case o.timedOut:
		return "timed out"
	}
	return fmt.Sprintf("exit code %d", o.code)
}

// exitText describes the run's end: an exit code the system set for an
// exception is also given in hex.
func (o observation) exitText() string {
	switch {
	case o.unreached:
		return "not reached (the case's time limit or its failures stopped it first)"
	case o.err != "":
		return "did not run (" + o.err + ")"
	case int64(o.code) >= 0x80000000:
		return fmt.Sprintf("exit code %d (0x%08X)", o.code, o.code)
	}
	return o.exited()
}

// CrossReport is a case whose run in one mode differed from its run in
// the mode it was compared with, or a known mismatch the run settled.
type CrossReport struct {
	Target string `json:"target"`
	Case   string `json:"case"`
	// Modes are the mode compared with (the case's first on the target)
	// and the mode that differs.
	Modes []string `json:"modes"`
	// Status is fail (a difference no entry lists), known (the entry's
	// difference, tolerated) or stale (an entry whose difference did not
	// reproduce as listed).
	Status string   `json:"status"`
	Kinds  []string `json:"kinds,omitempty"` // what differed: exit, stdout, stderr
	Diffs  []string `json:"diffs,omitempty"`
}

// crossModes compares, on each target, every case's runs in the modes
// that resolved it to the same files with its run in the first of them,
// and settles the differences against the known-mismatch list.
func (h *harness) crossModes(d *Dogfood, dr *DogReport, cases []*Case) {
	var targets []string
	byTarget := map[string][]*RunReport{}
	for _, rr := range dr.Runs {
		if rr.Target == "" {
			continue
		}
		if _, ok := byTarget[rr.Target]; !ok {
			targets = append(targets, rr.Target)
		}
		byTarget[rr.Target] = append(byTarget[rr.Target], rr)
	}
	compared := map[string]bool{} // pairKey of each comparison made
	for _, t := range targets {
		for _, c := range cases {
			var ref *RunReport
			var rc *CaseReport
			for _, rr := range byTarget[t] {
				cr := caseNamed(rr, c.Name)
				if cr == nil || cr.spec == nil || len(cr.obs) == 0 {
					continue
				}
				if ref == nil {
					ref, rc = rr, cr
					continue
				}
				if !sameSpec(rc.spec, cr.spec) {
					continue // the case's files differ between the profiles
				}
				dr.Compared++
				compared[pairKey(c.Name, t, ref.mode().Name, rr.mode().Name)] = true
				x := compareRuns(rc, cr, ref.mode().Name, rr.mode().Name)
				h.settle(d, dr, t, c.Name, ref.mode().Name, rr.mode().Name, cr, x)
			}
		}
	}
	h.uncompared(d, dr, cases, byTarget, compared)
}

// settle records the comparison of case cas in mode with refMode: a
// difference fails cr unless the known-mismatch list names it exactly (its
// kinds, both sides' exits and the digest of the differing runs), and
// an entry for the pair whose difference did not reproduce as listed fails
// cr too. A difference no entry tolerates suggests the line that lists it.
func (h *harness) settle(d *Dogfood, dr *DogReport, target, cas, refMode, mode string, cr *CaseReport, x crossDiff) {
	var e *knownEntry
	if h.known != nil {
		e = h.known.find(d.Name, cas, target, refMode, mode)
	}
	rep := &CrossReport{Target: target, Case: cas, Modes: []string{refMode, mode}, Kinds: x.kinds, Diffs: x.diffs}
	listed := knownEntry{dogfood: d.Name, cas: cas, target: target, ref: refMode, mode: mode, kinds: x.kinds, exits: x.exits, digest: x.digest}
	suggest := func() {
		if len(x.kinds) > 0 {
			cr.Diffs = append(cr.Diffs, suggestion+listed.written())
		}
	}
	switch {
	case e != nil && e.observed() == listed.observed():
		rep.Status = "known"
		cr.Diffs = append(cr.Diffs, x.diffs...)
		if cr.Status == "fail" {
			cr.Status = "known"
			cr.Reason = fmt.Sprintf("a known mismatch, tolerated: %s line %d", h.known.path, e.line)
		}
	case e != nil:
		rep.Status = "stale"
		now := "nothing"
		if len(x.kinds) > 0 {
			now = listed.observed()
		}
		cr.Status = "fail"
		cr.Diffs = append(cr.Diffs, fmt.Sprintf("the known mismatch %s lists %s, and the modes now differ in %s: update or remove %s line %d", e.text(), e.observed(), now, h.known.path, e.line))
		cr.Diffs = append(cr.Diffs, x.diffs...)
		suggest()
	case len(x.kinds) > 0:
		rep.Status = "fail"
		cr.Status = "fail"
		cr.Diffs = append(cr.Diffs, x.diffs...)
		suggest()
	default:
		return
	}
	dr.CrossModes = append(dr.CrossModes, rep)
	h.say("  %s %s %s: %s against %s: %s (%s)", d.Name, target, cas, mode, refMode, rep.Status, firstOf(cr.Diffs, strings.Join(x.kinds, ",")))
}

// caseNamed is rr's case named n, or nil.
func caseNamed(rr *RunReport, n string) *CaseReport {
	for _, c := range rr.Cases {
		if c.Name == n {
			return c
		}
	}
	return nil
}

// sameSpec reports whether two runs of a case read the same files: the
// same arguments, input, environment and expectations.
func sameSpec(a, b *Spec) bool {
	return slices.Equal(a.Args, b.Args) && a.Stdin == b.Stdin && bytes.Equal(a.Out, b.Out) && bytes.Equal(a.Err, b.Err) &&
		a.Code == b.Code && slices.Equal(a.Env, b.Env) && a.Bin == b.Bin && slices.Equal(a.Seeds, b.Seeds) &&
		a.SimTest == b.SimTest && a.Pty == b.Pty && a.UsesTmp == b.UsesTmp
}

// crossDiff is how the runs of a case in one mode differed from its runs
// in the mode it was compared with.
type crossDiff struct {
	kinds []string // what differed, in diffKinds' order
	diffs []string // one for each difference, naming both modes
	// exits are the ends of the runs that differed, as the two modes'
	// endTokens, "<ref>/<mode>", each pair once in seed order and joined by
	// commas; digest is the digest of the differing runs (each one's seed,
	// both ends and the streams that differed), "" unless a stream differed
	// or a differing run had a seed, as exits alone then say it all.
	exits, digest string
}

// endToken is how a run ended, in a known-mismatch entry: its exit code,
// timeout, norun for a program that did not start, or unreached for a seed
// the mode did not get to.
func (o observation) endToken() string {
	switch {
	case o.unreached:
		return "unreached"
	case o.err != "":
		return "norun"
	case o.timedOut:
		return "timeout"
	}
	return strconv.Itoa(o.code)
}

// digestLen is the length of a known-mismatch entry's digest: the first
// hex digits of the SHA-256 of the differing runs.
const digestLen = 16

// compareRuns compares the runs of other (in mode) with those of ref (in
// refMode), seed by seed: what differed, in diffKinds' order, a diff for
// each difference, naming both modes, and what the differing runs did,
// as a known-mismatch entry records it. A seed one mode ran and the other
// did not get to differs in its exit.
func compareRuns(ref, other *CaseReport, refMode, mode string) crossDiff {
	seen := map[string]bool{}
	var x crossDiff
	var exits []string
	sum := sha256.New()
	for _, p := range pairSeeds(ref.obs, other.obs) {
		a, b := p[0], p[1]
		tag := ""
		if a.seed != "" {
			tag = "seed " + a.seed + ": "
		}
		tag += "differs from " + refMode + ": "
		differs := false
		if a.exited() != b.exited() {
			seen["exit"], differs = true, true
			x.diffs = append(x.diffs, fmt.Sprintf("%sexit: %s %s, %s %s", tag, refMode, a.exitText(), mode, b.exitText()))
		}
		ended := a.err == "" && !a.timedOut && !a.unreached && b.err == "" && !b.timedOut && !b.unreached
		for _, s := range []struct {
			kind string
			a, b []byte
		}{{"stdout", a.stdout, b.stdout}, {"stderr", a.stderr, b.stderr}} {
			if !ended || bytes.Equal(s.a, s.b) {
				continue // the output of a run that did not end is not compared
			}
			seen[s.kind], differs = true, true
			x.diffs = append(x.diffs, tag+modeDiff(s.kind, refMode, s.a, mode, s.b))
			x.digest = "differ"
			fmt.Fprintf(sum, "seed %q %s %d:%s %d:%s\n", a.seed, s.kind, len(s.a), s.a, len(s.b), s.b)
		}
		if !differs {
			continue
		}
		e := a.endToken() + "/" + b.endToken()
		if !slices.Contains(exits, e) {
			exits = append(exits, e)
		}
		fmt.Fprintf(sum, "seed %q ends %s\n", a.seed, e)
		if a.seed != "" {
			x.digest = "differ"
		}
	}
	for _, k := range diffKinds {
		if seen[k] {
			x.kinds = append(x.kinds, k)
		}
	}
	x.exits = strings.Join(exits, ",")
	if x.digest != "" {
		x.digest = hex.EncodeToString(sum.Sum(nil))[:digestLen]
	}
	return x
}

// modeDiff describes the first difference of b (mode mb) from a (mode ma).
func modeDiff(what, ma string, a []byte, mb string, b []byte) string {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	line := 1 + bytes.Count(a[:i], []byte("\n"))
	return fmt.Sprintf("%s differs at byte %d (line %d): %s %s, %s %s", what, i, line, ma, excerpt(a, i), mb, excerpt(b, i))
}

// pairSeeds pairs the runs of two modes seed by seed: ref's seeds in its
// order, then the seeds only other ran; a seed one mode did not get to is
// an unreached observation on its side.
func pairSeeds(ref, other []observation) [][2]observation {
	inRef := map[string]bool{}
	bySeed := map[string]observation{}
	for _, o := range ref {
		inRef[o.seed] = true
	}
	for _, o := range other {
		bySeed[o.seed] = o
	}
	var out [][2]observation
	for _, a := range ref {
		b, ok := bySeed[a.seed]
		if !ok {
			b = observation{seed: a.seed, unreached: true}
		}
		out = append(out, [2]observation{a, b})
	}
	for _, b := range other {
		if !inRef[b.seed] {
			out = append(out, [2]observation{{seed: b.seed, unreached: true}, b})
		}
	}
	return out
}
