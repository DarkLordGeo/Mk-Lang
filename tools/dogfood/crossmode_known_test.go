// Why: the known-mismatch list keeps the gate green over a cross-mode
// difference while it reproduces exactly; an entry that tolerates more than
// what was seen, outlives its bug unnoticed, or is not re-judged when the
// list changes would hide a miscompilation.
// What: tests of the line a mismatch suggests for the list, of entries that
// pin the observed exits and the differing streams, of entries naming a
// pair of modes the run never compares, and of -changed after the list
// changes.
// How: as crossmode_test.go, the test binary stands in for mk and the
// program, and DFH_DIVERGE makes one mode differ; suggestedEntry reads the
// line the harness suggests for a mismatch, which the other tests list.

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// listAs is the text before the line a mismatch's diff suggests.
const listAs = "list it as a known mismatch: "

// suggestedEntry runs the harness over x with cases, DFH_DIVERGE set to
// diverge and no list, and returns the line (newline included) suggested
// for case cas and the pair of modes pair ("llvm-dev,native-dev").
func suggestedEntry(t *testing.T, cases map[string]string, diverge, cas, pair string, args ...string) string {
	t.Helper()
	fakeEnv(t, "DFH_DIVERGE", diverge)
	_, rep, out := runCross(t, cases, "", args...)
	prefix := "x/" + cas + " " + hostTarget() + " " + pair + " "
	for _, d := range rep.Dogfoods {
		for _, r := range d.Runs {
			for _, c := range r.Cases {
				for _, df := range c.Diffs {
					if _, l, ok := strings.Cut(df, listAs); ok && strings.HasPrefix(l, prefix) {
						return l + "\n"
					}
				}
			}
		}
	}
	t.Fatalf("no line suggested for %s %s with %s\n%s", cas, pair, diverge, out)
	return ""
}

// TestCrossModeKnownSuggested: a mismatch no entry lists suggests the line
// that lists it: the kinds, each side's exit and, when a stream differs, a
// digest of the differing streams; listing that line tolerates it.
func TestCrossModeKnownSuggested(t *testing.T) {
	cases := map[string]string{"cases/m.args": "mode\n", "cases/m.out": "same\n"}
	host := regexp.QuoteMeta(hostTarget())
	crash := "139"
	if runtime.GOOS == "windows" {
		crash = "3221225477"
	}
	for _, tc := range []struct {
		diverge, pair, want string
	}{
		{"native-dev=stdout", "llvm-dev,native-dev", `^x/m ` + host + ` llvm-dev,native-dev stdout 0/0 [0-9a-f]{16}$`},
		{"native-dev=stderr", "llvm-dev,native-dev", `^x/m ` + host + ` llvm-dev,native-dev stderr 0/0 [0-9a-f]{16}$`},
		{"native-dev=code", "llvm-dev,native-dev", `^x/m ` + host + ` llvm-dev,native-dev exit 0/3$`},
		{"native-dev=crash", "llvm-dev,native-dev", `^x/m ` + host + ` llvm-dev,native-dev exit,stderr 0/` + crash + ` [0-9a-f]{16}$`},
		{"llvm-release=stdout", "llvm-dev,llvm-release", `^x/m ` + host + ` llvm-dev,llvm-release stdout 0/0 [0-9a-f]{16}$`},
	} {
		t.Run(tc.diverge, func(t *testing.T) {
			line := suggestedEntry(t, cases, tc.diverge, "m", tc.pair)
			if !regexp.MustCompile(tc.want).MatchString(strings.TrimSuffix(line, "\n")) {
				t.Fatalf("suggested %q, want %s", line, tc.want)
			}
			fakeEnv(t, "DFH_DIVERGE", tc.diverge)
			code, rep, out := runCross(t, cases, line)
			if code != 0 {
				t.Fatalf("with the suggested line listed: exit %d, want 0\n%s", code, out)
			}
			d := rep.Dogfoods[0]
			if len(d.CrossModes) != 1 || d.CrossModes[0].Status != "known" {
				t.Errorf("cross-mode report %+v, want one known mismatch", d.CrossModes)
			}
		})
	}
}

// TestCrossModeKnownObservation: an entry holds what was observed, so the
// same kinds of difference with another exit code, other output or another
// seed are no longer the listed mismatch: the case fails as stale, and the
// diff suggests the line for what the modes now do.
func TestCrossModeKnownObservation(t *testing.T) {
	cases := map[string]string{"cases/m.args": "mode\n", "cases/m.out": "same\n"}
	seeded := map[string]string{"cases/s.args": "mode\n", "cases/s.sim": "seeds 1..3\n", "cases/s.out": "same\n"}
	for _, tc := range []struct {
		name          string
		cases         map[string]string
		cas           string
		listed, now   string
		code          int
		status, cross string
		detail        []string
	}{
		{"same exit", cases, "m", "native-dev=code", "native-dev=code", 0, "known", "known", nil},
		{"same crash", cases, "m", "native-dev=crash", "native-dev=crash", 0, "known", "known", nil},
		{"same output", cases, "m", "native-dev=stdout", "native-dev=stdout", 0, "known", "known", nil},
		{"another exit code", cases, "m", "native-dev=code", "native-dev=code4", 1, "fail", "stale", []string{"lists exit 0/3,", "now differ in exit 0/4", listAs + "x/m " + hostTarget() + " llvm-dev,native-dev exit 0/4"}},
		{"other output", cases, "m", "native-dev=stdout", "native-dev=stdout2", 1, "fail", "stale", []string{"now differ in stdout 0/0 ", "\"another\\n\"", listAs}},
		{"another seed", seeded, "s", "native-dev=stdout@2", "native-dev=stdout@3", 1, "fail", "stale", []string{"now differ in stdout 0/0 ", "seed 3: differs from llvm-dev"}},
		{"another seed too", seeded, "s", "native-dev=stdout@2", "native-dev=stdout@2,native-dev=stdout@3", 1, "fail", "stale", nil},
		{"same seed, exit only", seeded, "s", "native-dev=code@2", "native-dev=code@2", 0, "known", "known", nil},
		{"another seed, exit only", seeded, "s", "native-dev=code@2", "native-dev=code@3", 1, "fail", "stale", []string{"now differ in exit 0/3 ", "seed 3: differs from llvm-dev: exit"}},
		{"another seed too, exit only", seeded, "s", "native-dev=code@2", "native-dev=code@2,native-dev=code@3", 1, "fail", "stale", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry := suggestedEntry(t, tc.cases, tc.listed, tc.cas, "llvm-dev,native-dev", "-modes", "llvm-dev,native-dev")
			fakeEnv(t, "DFH_DIVERGE", tc.now)
			code, rep, out := runCross(t, tc.cases, entry, "-modes", "llvm-dev,native-dev")
			if code != tc.code || len(rep.Dogfoods) != 1 {
				t.Fatalf("listed %q, run with %s: exit %d, want %d\n%s", entry, tc.now, code, tc.code, out)
			}
			d := rep.Dogfoods[0]
			c := d.run(t, "native-dev").caseOf(t, tc.cas)
			if c.Status != tc.status {
				t.Errorf("native-dev case: %s %q, want %s", c.Status, c.Diffs, tc.status)
			}
			if len(d.CrossModes) != 1 || d.CrossModes[0].Status != tc.cross {
				t.Errorf("cross-mode report %+v, want one %s", d.CrossModes, tc.cross)
			}
			all := strings.Join(c.Diffs, "\n")
			for _, w := range tc.detail {
				if !strings.Contains(all, w) {
					t.Errorf("diffs %q, want %q", c.Diffs, w)
				}
			}
			if tc.cross == "stale" && strings.Contains(all, listAs+strings.TrimSuffix(entry, "\n")) {
				t.Errorf("a stale entry is suggested again: %q", c.Diffs)
			}
		})
	}
}

// TestCrossModeUnreachedSeeds: a mode that stops before seeds the other
// ran (after six failures here) differs from it in those seeds' exits, so
// an entry for its output alone does not tolerate the seeds it skipped.
func TestCrossModeUnreachedSeeds(t *testing.T) {
	cases := map[string]string{"cases/s.args": "mode\n", "cases/s.sim": "seeds 1..8\n", "cases/s.out": "same\n"}
	line := suggestedEntry(t, cases, "native-dev=stdout", "s", "llvm-dev,native-dev", "-modes", "llvm-dev,native-dev")
	if !regexp.MustCompile(`^x/s \S+ llvm-dev,native-dev exit,stdout 0/0,0/unreached [0-9a-f]{16}\n$`).MatchString(line) {
		t.Errorf("suggested %q, want exit,stdout 0/0,0/unreached", line)
	}
	fakeEnv(t, "DFH_DIVERGE", "native-dev=stdout")
	_, rep, _ := runCross(t, cases, "", "-modes", "llvm-dev,native-dev")
	c := rep.Dogfoods[0].run(t, "native-dev").caseOf(t, "s")
	if want := "seed 7: differs from llvm-dev: exit: llvm-dev exit code 0, native-dev not reached"; !strings.Contains(strings.Join(c.Diffs, "\n"), want) {
		t.Errorf("diffs %q, want %q", c.Diffs, want)
	}
	// Listed as seen, it is tolerated.
	code, rep, out := runCross(t, cases, line, "-modes", "llvm-dev,native-dev")
	if code != 0 || rep.Dogfoods[0].CrossModes[0].Status != "known" {
		t.Errorf("listed: exit %d\n%s", code, out)
	}
}

// TestCrossModeKnownNotCompared: an entry naming a pair of modes the run
// ran the case in but never compared (a pair whose first mode is not the
// one the case is compared with, two modes that read different case
// files, or a case its .targets file skips there) can never reproduce,
// so it is a problem of the dogfood.
func TestCrossModeKnownNotCompared(t *testing.T) {
	host := hostTarget()
	other := targetLinux
	if host == targetLinux {
		other = targetWindows
	}
	cases := map[string]string{"cases/m.args": "mode\n", "cases/m.out": "same\n"}
	declared := map[string]string{"cases/m.args": "mode\n", "cases/m.out": "same\n", "cases/m.release.out": "other\n"}
	skipped := map[string]string{"cases/m.args": "mode\n", "cases/m.out": "same\n", "cases/m.targets": other + "\n", "cases/n.args": "mode\n", "cases/n.out": "same\n"}
	skippedRelease := map[string]string{"cases/m.args": "mode\n", "cases/m.out": "same\n", "cases/m.targets": "dev\n"}
	const tail = " stdout 0/0 0123456789abcdef\n"
	for _, tc := range []struct {
		name    string
		cases   map[string]string
		entry   string
		diverge string
		args    []string
		code    int
		problem string // a substring of the dogfood's problems, "" for none
	}{
		{"pair after the first mode", cases, "x/m " + host + " native-dev,llvm-release" + tail, "llvm-release=stdout", nil, 1, "compared with llvm-dev, the first mode that ran it"},
		{"pair after the first mode, agreeing", cases, "x/m " + host + " native-dev,llvm-release" + tail, "", nil, 1, "never compares"},
		{"declared difference", declared, "x/m " + host + " llvm-dev,llvm-release" + tail, "llvm-release=stdout", nil, 1, "read different case files"},
		{"skipped on the target", skipped, "x/m " + host + " llvm-dev,native-dev" + tail, "", nil, 1, "skips it"},
		{"skipped in a profile", skippedRelease, "x/m " + host + " llvm-dev,llvm-release" + tail, "", nil, 1, "skips it"},
		{"modes not run", cases, "x/m " + host + " native-dev,llvm-release" + tail, "", []string{"-modes", "llvm-dev,native-dev"}, 0, ""},
		{"target not run", skipped, "x/m " + other + " llvm-dev,native-dev" + tail, "", nil, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeEnv(t, "DFH_DIVERGE", tc.diverge)
			code, rep, out := runCross(t, tc.cases, tc.entry, tc.args...)
			if code != tc.code || len(rep.Dogfoods) != 1 {
				t.Fatalf("exit %d, want %d\n%s", code, tc.code, out)
			}
			probs := strings.Join(rep.Dogfoods[0].Problems, "\n")
			switch {
			case tc.problem == "" && probs != "":
				t.Errorf("problems %q, want none", probs)
			case tc.problem != "" && !strings.Contains(probs, tc.problem):
				t.Errorf("problems %q, want %q", probs, tc.problem)
			}
		})
	}
	// With llvm-dev left out, native-dev is the first mode, and the same
	// entry is compared and tolerated.
	entry := suggestedEntry(t, cases, "llvm-release=stdout", "m", "native-dev,llvm-release", "-modes", "native-dev,llvm-release")
	fakeEnv(t, "DFH_DIVERGE", "llvm-release=stdout")
	if code, rep, out := runCross(t, cases, entry, "-modes", "native-dev,llvm-release"); code != 0 || len(rep.Dogfoods[0].CrossModes) != 1 || rep.Dogfoods[0].CrossModes[0].Status != "known" {
		t.Errorf("native-dev,llvm-release listed and compared: exit %d\n%s", code, out)
	}
}

// TestCrossModeKnownChanged: the list's entries for a dogfood are part of
// what -changed compares, so a dogfood runs again when an entry for it is
// added, removed or edited, and not when the list changes elsewhere.
func TestCrossModeKnownChanged(t *testing.T) {
	cases := map[string]string{"cases/m.args": "mode\n", "cases/m.out": "same\n"}
	entry := suggestedEntry(t, cases, "native-dev=stdout", "m", "llvm-dev,native-dev")
	code3 := suggestedEntry(t, cases, "native-dev=code", "m", "llvm-dev,native-dev")
	tmp := t.TempDir()
	dogs := filepath.Join(tmp, "Dogfoods")
	files := dogfoodFiles("x")
	for k, v := range cases {
		files[k] = v
	}
	write(t, filepath.Join(dogs, "x"), files)
	write(t, filepath.Join(dogs, "y"), dogfoodFiles("y"))
	// y's case prints the same in every mode, whatever DFH_DIVERGE says.
	write(t, filepath.Join(dogs, "y"), map[string]string{"cases/m.args": "echo\nhi\n", "cases/m.out": "hi\n"})
	known := filepath.Join(tmp, "known.txt")
	common := []string{"run", "-dir", dogs, "-work", filepath.Join(tmp, "work"), "-mk", selfExe(t), "-target", hostTarget(), "-known", known}
	step := func(name, list, diverge string, changed bool, want int, ran bool) {
		t.Helper()
		if err := os.WriteFile(known, []byte(list), 0o644); err != nil {
			t.Fatal(err)
		}
		fakeEnv(t, "DFH_DIVERGE", diverge)
		args := common
		if changed {
			args = append(append([]string(nil), common...), "-changed")
		}
		var out bytes.Buffer
		code := run(args, &out, &out)
		skipped := strings.Contains(out.String(), "x: unchanged since its last pass")
		if code != want || skipped == ran {
			t.Fatalf("%s: exit %d (want %d), x run %v (want %v)\n%s", name, code, want, !skipped, ran, out.String())
		}
	}
	step("listed, whole folder", entry, "native-dev=stdout", false, 0, true)
	step("listed, unchanged", entry, "native-dev=stdout", true, 0, false)
	step("a comment added", "# x's miscompile\n"+entry+"\n", "native-dev=stdout", true, 0, false)
	step("another dogfood's entry added", entry+"y/m "+hostTarget()+" llvm-dev,native-dev exit 0/3\n", "native-dev=stdout", true, 1, false)
	step("removed, still reproducing", "", "native-dev=stdout", true, 1, true)
	step("edited, still reproducing as before", code3, "native-dev=stdout", true, 1, true)
	// After a pass with no entry, an entry added for modes that agree
	// is stale.
	step("agreeing, whole folder", "", "", false, 0, true)
	step("an entry added", entry, "", true, 1, true)
}

// TestCrossModeKnownRepoList: the repository's list parses, and every
// entry names a case its dogfood has.
func TestCrossModeKnownRepoList(t *testing.T) {
	k, err := readKnown(knownFile, filepath.Join("..", "..", "Dogfoods"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range k.entries {
		cases, err := loadCases(filepath.Join("..", "..", "Dogfoods", e.dogfood, "cases"))
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(cases, func(c *Case) bool { return c.Name == e.cas }) {
			t.Errorf("line %d: %s has no case %s", e.line, e.dogfood, e.cas)
		}
	}
}
