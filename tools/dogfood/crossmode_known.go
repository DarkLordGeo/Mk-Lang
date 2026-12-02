// Why: a cross-mode difference that is a known compiler bug must not keep
// every gate red until it is fixed, yet tolerating it must not hide a new
// bug in the same case, nor outlive the fix.
//
// What: the known-mismatch list (tools/dogfood/crossmode-known.txt, or
// -known): knownList, knownEntry, readKnown, the line a mismatch suggests
// (suggestion), the list's entries for one dogfood (digested by -changed),
// and uncompared, which fails an entry for a pair of modes the run ran the
// case in but never compared.
//
// How: an entry records what was observed, not only what kind of thing
// differed: the kinds, the ends of the differing runs on both sides
// (exit code, timeout, norun or unreached) and, when a stream differed or
// the differing runs had seeds, the first hex digits of the SHA-256 of the
// differing runs (each one's seed, both ends and its differing streams of
// both sides). settle (crossmode.go) tolerates a difference only when all
// of it matches; the line it suggests for a new difference is that entry.

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// knownFile is the repository's known-mismatch list, in tools/dogfood.
const knownFile = "crossmode-known.txt"

// suggestion introduces, in a case's diffs, the line that would list a
// difference no entry tolerates.
const suggestion = "list it as a known mismatch: "

// knownList is the known-mismatch list: the cross-mode differences a
// run tolerates while they reproduce exactly.
type knownList struct {
	path    string
	entries []*knownEntry
}

// knownEntry is one line of the list:
//
//	<dogfood>/<case> <target> <mode compared with>,<mode that differs> <kinds> <exits> [<digest>]
//
// kinds are some of exit, stdout and stderr, joined by commas; exits are
// the ends of the runs that differed, "<compared with>/<differs>" (an exit
// code, timeout, norun, or unreached for a seed the mode did not get to),
// one pair for each distinct pair in seed order, joined by commas; digest,
// required when stdout or stderr is among the kinds and given too when the
// differing runs had seeds, is the 16-hex-digit digest of the differing
// runs: which seeds differed, how, and their differing streams. # starts a
// comment.
type knownEntry struct {
	dogfood, cas, target, ref, mode string
	kinds                           []string
	exits, digest                   string
	line                            int
}

// text names the entry's case and modes.
func (e *knownEntry) text() string {
	return fmt.Sprintf("%s/%s %s %s,%s", e.dogfood, e.cas, e.target, e.ref, e.mode)
}

// observed is what the entry lists as differing: its kinds, exits and
// digest.
func (e *knownEntry) observed() string {
	s := strings.Join(e.kinds, ",") + " " + e.exits
	if e.digest != "" {
		s += " " + e.digest
	}
	return s
}

// written is the entry as the list writes it.
func (e *knownEntry) written() string { return e.text() + " " + e.observed() }

func (k *knownList) find(dogfood, cas, target, ref, mode string) *knownEntry {
	for _, e := range k.entries {
		if e.dogfood == dogfood && e.cas == cas && e.target == target && e.ref == ref && e.mode == mode {
			return e
		}
	}
	return nil
}

// linesFor are the entries for dogfood, as written, in sorted order: part
// of the dogfood's digest, so that a change to them selects it under
// -changed.
func (k *knownList) linesFor(dogfood string) []string {
	if k == nil {
		return nil
	}
	var out []string
	for _, e := range k.entries {
		if e.dogfood == dogfood {
			out = append(out, e.written())
		}
	}
	sort.Strings(out)
	return out
}

// pairKey names the comparison of case cas on target in mode with ref.
func pairKey(cas, target, ref, mode string) string {
	return cas + " " + target + " " + ref + " " + mode
}

var (
	endToken  = regexp.MustCompile(`^(-?[0-9]+|timeout|norun|unreached)$`)
	runDigest = regexp.MustCompile(fmt.Sprintf(`^[0-9a-f]{%d}$`, digestLen))
)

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
		if len(f) != 5 && len(f) != 6 {
			return nil, bad("want <dogfood>/<case> <target> <mode>,<mode> <kind>[,<kind>...] <exit>/<exit>[,...] [<digest>], got %q", l)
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
		if err := e.readExits(f[4]); err != "" {
			return nil, bad("%s", err)
		}
		streams := contains(e.kinds, "stdout") || contains(e.kinds, "stderr")
		switch {
		case streams && len(f) != 6:
			return nil, bad("stdout or stderr differs, so the line ends with the digest of the differing runs, as the harness suggests it")
		case len(f) == 6 && !runDigest.MatchString(f[5]):
			return nil, bad("digest %q: want %d lowercase hex digits", f[5], digestLen)
		case len(f) == 6:
			e.digest = f[5]
		}
		if old := k.find(e.dogfood, e.cas, e.target, e.ref, e.mode); old != nil {
			return nil, bad("%s is listed twice (line %d)", e.text(), old.line)
		}
		k.entries = append(k.entries, e)
	}
	return k, nil
}

// readExits reads an entry's exits field, which must agree with its
// kinds: some pair differs exactly when exit is among them. It returns
// what is wrong, or "".
func (e *knownEntry) readExits(field string) string {
	differ := false
	var seen []string
	for _, p := range strings.Split(field, ",") {
		a, b, ok := strings.Cut(p, "/")
		if !ok || !endToken.MatchString(a) || !endToken.MatchString(b) || contains(seen, p) {
			return fmt.Sprintf("exits %q: want <exit>/<exit> pairs, each once, an exit being an exit code, timeout, norun or unreached", field)
		}
		seen = append(seen, p)
		differ = differ || a != b
	}
	if differ != contains(e.kinds, "exit") {
		return fmt.Sprintf("exits %q and kinds %s disagree: a pair of different exits is listed exactly when exit is among the kinds", field, strings.Join(e.kinds, ","))
	}
	e.exits = field
	return ""
}

// uncompared checks the list's entries for d after its runs: an entry must
// name a case of d, and an entry for a pair of modes that ran the case on
// its target but were never compared there can never reproduce, so it is a
// problem of the dogfood.
func (h *harness) uncompared(d *Dogfood, dr *DogReport, cases []*Case, byTarget map[string][]*RunReport, compared map[string]bool) {
	if h.known == nil {
		return
	}
	for _, e := range h.known.entries {
		if e.dogfood != d.Name {
			continue
		}
		if !slices.ContainsFunc(cases, func(c *Case) bool { return c.Name == e.cas }) {
			dr.Problems = append(dr.Problems, fmt.Sprintf("%s line %d names case %s, which %s does not have", h.known.path, e.line, e.cas, d.Name))
			continue
		}
		if compared[pairKey(e.cas, e.target, e.ref, e.mode)] {
			continue
		}
		why := whyUncompared(e, byTarget[e.target])
		if why == "" {
			continue
		}
		msg := fmt.Sprintf("%s line %d lists %s, which this run never compares: %s; remove it", h.known.path, e.line, e.text(), why)
		dr.Problems = append(dr.Problems, msg)
		dr.CrossModes = append(dr.CrossModes, &CrossReport{Target: e.target, Case: e.cas, Modes: []string{e.ref, e.mode}, Status: "stale", Kinds: e.kinds, Diffs: []string{msg}})
		h.say("  %s: %s", d.Name, msg)
	}
}

// whyUncompared says why the runs of one target, which made both of e's
// modes, did not compare the case in them, or is "" when the case did not
// get to run in both (a build that failed, a suite out of time, a Linux
// batch that did not run), which the run's own failure reports.
func whyUncompared(e *knownEntry, runs []*RunReport) string {
	var ra, rb *CaseReport
	first := ""
	for _, rr := range runs {
		cr := caseNamed(rr, e.cas)
		if cr == nil {
			continue
		}
		if first == "" && cr.spec != nil && len(cr.obs) > 0 {
			first = rr.mode().Name
		}
		switch rr.mode().Name {
		case e.ref:
			ra = cr
		case e.mode:
			rb = cr
		}
	}
	if ra == nil || rb == nil {
		return ""
	}
	for _, x := range []struct {
		cr   *CaseReport
		mode string
	}{{ra, e.ref}, {rb, e.mode}} {
		if x.cr.Status == "skip" && strings.HasPrefix(x.cr.Reason, targetsSkip) {
			return fmt.Sprintf("the case's .targets file skips it on %s in %s", e.target, x.mode)
		}
	}
	switch {
	case ra.spec == nil || rb.spec == nil || len(ra.obs) == 0 || len(rb.obs) == 0:
		return ""
	case first != e.ref:
		return fmt.Sprintf("on %s the case is compared with %s, the first mode that ran it", e.target, first)
	}
	return fmt.Sprintf("%s and %s read different case files for it, so they are not compared", e.ref, e.mode)
}
