// Why: a program must do the same whichever backend and profile built it;
// a case run in several modes (modes.go) shows a miscompilation as one mode
// differing from the others, which the expected files alone do not name.
//
// What: observation and observe (what one run of a case did), judged,
// CrossReport, crossModes and compareRuns (each case's modes compared with
// its first), and the known-mismatch list: knownList, knownEntry and
// readKnown (tools/dogfood/crossmode-known.txt).
//
// How: judge keeps every run's exit and, for the streams the case judges,
// its stdout and stderr with the run's paths written back as $WORK,
// $CASES and {tmp}; after every run of a dogfood, crossModes compares on
// each target the modes that resolved the case to the same files with the
// first such mode, seed by seed. A mode that differs fails the case there,
// with a diff naming both modes; a difference the known-mismatch list names
// exactly is tolerated (the mode's own failures of the case included), and
// a listed difference that reproduces otherwise, or not at all, fails.

package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// knownFile is the repository's known-mismatch list, in tools/dogfood.
const knownFile = "crossmode-known.txt"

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
				kinds, diffs := compareRuns(rc, cr, ref.mode().Name, rr.mode().Name)
				h.settle(d, dr, t, c.Name, ref.mode().Name, rr.mode().Name, cr, kinds, diffs)
			}
		}
	}
	if h.known == nil {
		return
	}
	for _, e := range h.known.entries {
		if e.dogfood == d.Name && !slices.ContainsFunc(cases, func(c *Case) bool { return c.Name == e.cas }) {
			dr.Problems = append(dr.Problems, fmt.Sprintf("%s line %d names case %s, which %s does not have", h.known.path, e.line, e.cas, d.Name))
		}
	}
}

// settle records the comparison of case cas in mode with refMode: a
// difference fails cr unless the known-mismatch list names it exactly, and
// an entry for the pair whose difference did not reproduce as listed fails
// cr too.
func (h *harness) settle(d *Dogfood, dr *DogReport, target, cas, refMode, mode string, cr *CaseReport, kinds, diffs []string) {
	var e *knownEntry
	if h.known != nil {
		e = h.known.find(d.Name, cas, target, refMode, mode)
	}
	x := &CrossReport{Target: target, Case: cas, Modes: []string{refMode, mode}, Kinds: kinds, Diffs: diffs}
	switch {
	case e != nil && slices.Equal(e.kinds, kinds):
		x.Status = "known"
		cr.Diffs = append(cr.Diffs, diffs...)
		if cr.Status == "fail" {
			cr.Status = "known"
			cr.Reason = fmt.Sprintf("a known mismatch, tolerated: %s line %d", h.known.path, e.line)
		}
	case e != nil:
		x.Status = "stale"
		now := "nothing"
		if len(kinds) > 0 {
			now = strings.Join(kinds, ",")
		}
		cr.Status = "fail"
		cr.Diffs = append(cr.Diffs, fmt.Sprintf("the known mismatch %s lists %s, and the modes now differ in %s: update or remove %s line %d", e.text(), strings.Join(e.kinds, ","), now, h.known.path, e.line))
		cr.Diffs = append(cr.Diffs, diffs...)
	case len(kinds) > 0:
		x.Status = "fail"
		cr.Status = "fail"
		cr.Diffs = append(cr.Diffs, diffs...)
	default:
		return
	}
	dr.CrossModes = append(dr.CrossModes, x)
	h.say("  %s %s %s: %s against %s: %s (%s)", d.Name, target, cas, mode, refMode, x.Status, firstOf(cr.Diffs, strings.Join(kinds, ",")))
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

// compareRuns compares the runs of other (in mode) with those of ref (in
// refMode), seed by seed: what differed, in diffKinds' order, and a diff
// for each difference, naming both modes.
func compareRuns(ref, other *CaseReport, refMode, mode string) ([]string, []string) {
	bySeed := map[string]observation{}
	for _, o := range other.obs {
		bySeed[o.seed] = o
	}
	seen := map[string]bool{}
	var diffs []string
	for _, a := range ref.obs {
		b, ok := bySeed[a.seed]
		if !ok {
			continue // a seed one mode did not reach within its budget
		}
		tag := ""
		if a.seed != "" {
			tag = "seed " + a.seed + ": "
		}
		tag += "differs from " + refMode + ": "
		if a.exited() != b.exited() {
			seen["exit"] = true
			diffs = append(diffs, fmt.Sprintf("%sexit: %s %s, %s %s", tag, refMode, a.exitText(), mode, b.exitText()))
		}
		if a.err != "" || a.timedOut || b.err != "" || b.timedOut {
			continue // the output of a run that did not end is not compared
		}
		for _, s := range []struct {
			kind string
			a, b []byte
		}{{"stdout", a.stdout, b.stdout}, {"stderr", a.stderr, b.stderr}} {
			if bytes.Equal(s.a, s.b) {
				continue
			}
			seen[s.kind] = true
			diffs = append(diffs, tag+modeDiff(s.kind, refMode, s.a, mode, s.b))
		}
	}
	var kinds []string
	for _, k := range diffKinds {
		if seen[k] {
			kinds = append(kinds, k)
		}
	}
	return kinds, diffs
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

// knownList is the known-mismatch list: the cross-mode differences a
// run tolerates while they reproduce exactly.
type knownList struct {
	path    string
	entries []*knownEntry
}

// knownEntry is one line of the list:
//
//	<dogfood>/<case> <target> <mode compared with>,<mode that differs> <kind>[,<kind>...]
//
// kinds are exit, stdout and stderr; # starts a comment.
type knownEntry struct {
	dogfood, cas, target, ref, mode string
	kinds                           []string
	line                            int
}

func (e *knownEntry) text() string {
	return fmt.Sprintf("%s/%s %s %s,%s", e.dogfood, e.cas, e.target, e.ref, e.mode)
}

func (k *knownList) find(dogfood, cas, target, ref, mode string) *knownEntry {
	for _, e := range k.entries {
		if e.dogfood == dogfood && e.cas == cas && e.target == target && e.ref == ref && e.mode == mode {
			return e
		}
	}
	return nil
}

// readKnown reads the known-mismatch list at path ("" for none); every
// dogfood it names must be one under dir.
func readKnown(path, dir string) (*knownList, error) {
	k := &knownList{path: path}
	if path == "" {
		return k, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("-known: %v", err)
	}
	for i, l := range lines(b) {
		n := i + 1
		bad := func(format string, args ...any) error {
			return fmt.Errorf("-known %s line %d: %s", path, n, fmt.Sprintf(format, args...))
		}
		l, _, _ = strings.Cut(l, "#")
		f := strings.Fields(l)
		if len(f) == 0 {
			continue
		}
		if len(f) != 4 {
			return nil, bad("want <dogfood>/<case> <target> <mode>,<mode> <kind>[,<kind>...], got %q", l)
		}
		e := &knownEntry{target: f[1], line: n}
		var ok bool
		if e.dogfood, e.cas, ok = strings.Cut(f[0], "/"); !ok || e.dogfood == "" || !caseName.MatchString(e.dogfood) || !caseName.MatchString(e.cas) {
			return nil, bad("%q is not <dogfood>/<case>", f[0])
		}
		if _, err := os.Stat(filepath.Join(dir, e.dogfood, "pkg.mk")); err != nil {
			return nil, bad("no dogfood %s under %s", e.dogfood, dir)
		}
		if !contains(allTargets, e.target) {
			return nil, bad("target %q: want one of %s", e.target, strings.Join(allTargets, ", "))
		}
		ms := strings.Split(f[2], ",")
		if len(ms) != 2 {
			return nil, bad("modes %q: want the mode compared with and the mode that differs, as llvm-dev,native-dev", f[2])
		}
		e.ref, e.mode = ms[0], ms[1]
		ri := slices.IndexFunc(allModes, func(m Mode) bool { return m.Name == e.ref })
		mi := slices.IndexFunc(allModes, func(m Mode) bool { return m.Name == e.mode })
		switch {
		case ri < 0 || mi < 0:
			return nil, bad("modes %q: want two of %s", f[2], strings.Join(modeNames(allModes), ","))
		case ri >= mi:
			return nil, bad("modes %q: a case is compared with its first mode, in the order %s", f[2], strings.Join(modeNames(allModes), ","))
		case (allModes[ri].Native || allModes[mi].Native) && !contains(nativeTargets, e.target):
			return nil, bad("native-dev does not run on %s", e.target)
		}
		for _, kind := range strings.Split(f[3], ",") {
			if !contains(diffKinds, kind) || contains(e.kinds, kind) {
				return nil, bad("kinds %q: want some of %s, each once", f[3], strings.Join(diffKinds, ","))
			}
			e.kinds = append(e.kinds, kind)
		}
		slices.SortFunc(e.kinds, func(a, b string) int { return slices.Index(diffKinds, a) - slices.Index(diffKinds, b) })
		if old := k.find(e.dogfood, e.cas, e.target, e.ref, e.mode); old != nil {
			return nil, bad("%s is listed twice (line %d)", e.text(), old.line)
		}
		k.entries = append(k.entries, e)
	}
	return k, nil
}
