// Why: a case that passes on one backend or profile and prints something
// else on another is a compiler bug the expected files alone may not name;
// the harness runs each case in every mode and compares the modes.
// What: tests of -modes and -profile, of the comparison of stdout, stderr
// and the exit across llvm-dev, native-dev and llvm-release (seeds, mode
// test cases, a declared dev/release difference) and of the known-mismatch
// list; fakeMode and fakeSimTest, the fake program's and fake mk test's
// mode-dependent behaviour.
// How: the test binary stands in for mk and for the program (DFH_FAKE=1);
// its fake build writes the build's command line beside the executable, so
// the program knows its mode, and DFH_DIVERGE makes one mode print, exit
// or crash differently. Each test runs the harness's run command and reads
// the JSON report.

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// fakeBuiltMode is the mode the fake build of exe ran in, from the
// command line it wrote beside it.
func fakeBuiltMode(args []string) string {
	switch {
	case slices.Contains(args, "--backend=native"):
		return "native-dev"
	case slices.Contains(args, "--release"):
		return "llvm-release"
	}
	return "llvm-dev"
}

// fakeDivergence is what DFH_DIVERGE ("<mode>=<kind>[@<seed>],...") makes
// mode do differently in a run with args, or "".
func fakeDivergence(mode string, args []string) string {
	for _, d := range strings.Split(os.Getenv("DFH_DIVERGE"), ",") {
		m, kind, ok := strings.Cut(d, "=")
		if !ok || m != mode {
			continue
		}
		if k, seed, ok := strings.Cut(kind, "@"); ok {
			i := slices.Index(args, "--seed")
			if i < 0 || i+1 >= len(args) || args[i+1] != seed {
				continue
			}
			kind = k
		}
		return kind
	}
	return ""
}

// fakeCrash is the exit status of a process the system ended for a bad
// memory access.
func fakeCrash() int {
	if runtime.GOOS == "windows" {
		return -1073741819 // 0xC0000005
	}
	return 139
}

// fakeMode is the program verb "mode": it prints "same" (and with "wd" its
// working directory) unless DFH_DIVERGE names the mode it was built in.
func fakeMode(self string, args []string) int {
	b, _ := os.ReadFile(self + ".args")
	mode := fakeBuiltMode(strings.Split(string(b), "\n"))
	kind := fakeDivergence(mode, args)
	switch kind {
	case "stdout":
		fmt.Println("other")
	case "stdout2":
		fmt.Println("another")
	default:
		fmt.Println("same")
	}
	if slices.Contains(args, "wd") {
		wd, _ := os.Getwd()
		fmt.Println(wd)
	}
	switch kind {
	case "stderr":
		fmt.Fprintln(os.Stderr, "warn")
	case "code":
		return 3
	case "code4":
		return 4
	case "crash":
		fmt.Fprintln(os.Stderr, "fault")
		return fakeCrash()
	}
	return 0
}

// fakeSimTest is mk test --sim: its report names the backend, and
// DFH_DIVERGE can change the report or the status of one mode's run.
func fakeSimTest(args []string) int {
	mode := fakeBuiltMode(args)
	switch fakeDivergence(mode, args) {
	case "stdout":
		fmt.Println("tests ran in", mode)
	case "code":
		fmt.Println("tests ok")
		return 1
	default:
		fmt.Println("tests ok")
	}
	return 0
}

// The report as JSON, read with the test's own types.
type (
	xCase struct {
		Name, Status, Reason, Command string
		Diffs                         []string
	}
	xBuild struct{ Command string }
	xRun   struct {
		Target, Profile, Mode, Status string
		Cases                         []xCase
		Builds                        []xBuild
	}
	xCross struct {
		Target, Case, Status string
		Modes, Kinds, Diffs  []string
	}
	xDog struct {
		Name       string
		Problems   []string
		Runs       []xRun
		CrossModes []xCross `json:"cross_modes"`
		Compared   int      `json:"cross_mode_compared"`
	}
	xReport struct {
		OK       bool
		Modes    []string
		Dogfoods []xDog
	}
)

// runModes are the modes of the runs of d, in order.
func (d xDog) runModes() []string {
	var out []string
	for _, r := range d.Runs {
		out = append(out, r.Mode)
	}
	return out
}

// run is d's run in mode.
func (d xDog) run(t *testing.T, mode string) xRun {
	t.Helper()
	for _, r := range d.Runs {
		if r.Mode == mode {
			return r
		}
	}
	t.Fatalf("no %s run: %+v", mode, d.Runs)
	return xRun{}
}

// caseOf is the case named n of r.
func (r xRun) caseOf(t *testing.T, n string) xCase {
	t.Helper()
	for _, c := range r.Cases {
		if c.Name == n {
			return c
		}
	}
	t.Fatalf("%s: no case %s: %+v", r.Mode, n, r.Cases)
	return xCase{}
}

// crossDiff is the first of c's diffs that compares it with another mode,
// or "".
func (c xCase) crossDiff() string {
	for _, d := range c.Diffs {
		if strings.Contains(d, "differs from ") {
			return d
		}
	}
	return ""
}

// runCross runs the harness over one dogfood x with cases (paths under
// cases/), a known-mismatch list when known is not "", and args; it
// returns the exit status, the report (empty unless one was written) and
// the output.
func runCross(t *testing.T, cases map[string]string, known string, args ...string) (int, xReport, string) {
	t.Helper()
	tmp := t.TempDir()
	dogs := filepath.Join(tmp, "Dogfoods")
	files := dogfoodFiles("x")
	for k, v := range cases {
		files[k] = v
	}
	write(t, filepath.Join(dogs, "x"), files)
	work := filepath.Join(tmp, "work")
	argv := []string{"run", "-dir", dogs, "-work", work, "-mk", selfExe(t)}
	if !slices.Contains(args, "-target") {
		argv = append(argv, "-target", hostTarget())
	}
	if known != "" {
		p := filepath.Join(tmp, "known.txt")
		if err := os.WriteFile(p, []byte(known), 0o644); err != nil {
			t.Fatal(err)
		}
		argv = append(argv, "-known", p)
	}
	var out bytes.Buffer
	code := run(append(argv, args...), &out, &out)
	var rep xReport
	if b, err := os.ReadFile(filepath.Join(work, "dogfood-last.json")); err == nil {
		if err := json.Unmarshal(b, &rep); err != nil {
			t.Fatal(err)
		}
	}
	return code, rep, out.String()
}

var allModeNames = []string{"llvm-dev", "native-dev", "llvm-release"}

// TestCrossModeAgree: modes that agree pass; every case is compared with
// the first mode, after the case's own paths are written back as $WORK;
// native-dev builds with --backend=native and llvm-release with --release.
func TestCrossModeAgree(t *testing.T) {
	fakeEnv(t)
	code, rep, out := runCross(t, map[string]string{
		"cases/m.args": "mode\n", "cases/m.out": "same\n",
		"cases/w.args": "mode\nwd\n", "cases/w.out": "same\n$WORK\n",
	}, "", "-modes", "llvm-dev,native-dev,llvm-release")
	if code != 0 || len(rep.Dogfoods) != 1 {
		t.Fatalf("run: exit %d\n%s", code, out)
	}
	d := rep.Dogfoods[0]
	if !slices.Equal(rep.Modes, allModeNames) || !slices.Equal(d.runModes(), allModeNames) {
		t.Errorf("modes %q, runs %q, want %q", rep.Modes, d.runModes(), allModeNames)
	}
	if d.Compared != 4 || len(d.CrossModes) != 0 {
		t.Errorf("compared %d (want 2 cases x 2 modes), mismatches %+v", d.Compared, d.CrossModes)
	}
	for _, r := range d.Runs {
		if r.Status != "pass" || len(r.Builds) != 1 {
			t.Errorf("%s: %s %+v", r.Mode, r.Status, r.Builds)
			continue
		}
		cmd := r.Builds[0].Command
		native, release := strings.Contains(cmd, "--backend=native"), strings.Contains(cmd, "--release")
		if native != (r.Mode == "native-dev") || release != (r.Mode == "llvm-release") || r.Profile != map[string]string{"llvm-dev": "dev", "native-dev": "dev", "llvm-release": "release"}[r.Mode] {
			t.Errorf("%s (profile %s): build %q", r.Mode, r.Profile, cmd)
		}
	}
}

// TestCrossModeDisagree: a mode that prints, writes to stderr, exits or
// crashes differently from the first mode fails the case in that mode,
// with a diff naming both modes and what each did.
func TestCrossModeDisagree(t *testing.T) {
	crash := "exit code 139"
	if runtime.GOOS == "windows" {
		crash = "exit code 3221225477 (0xC0000005)"
	}
	for _, tc := range []struct {
		diverge string
		failing []string // the modes whose case differs from llvm-dev
		kinds   []string
		want    []string // substrings of the first failing mode's diff
	}{
		{"native-dev=stdout", []string{"native-dev"}, []string{"stdout"}, []string{"differs from llvm-dev: stdout differs at byte 0 (line 1): llvm-dev \"same\\n\", native-dev \"other\\n\""}},
		{"native-dev=stderr", []string{"native-dev"}, []string{"stderr"}, []string{"stderr differs", "llvm-dev end of output, native-dev \"warn\\n\""}},
		{"llvm-release=code", []string{"llvm-release"}, []string{"exit"}, []string{"differs from llvm-dev: exit: llvm-dev exit code 0, llvm-release exit code 3"}},
		{"native-dev=crash", []string{"native-dev"}, []string{"exit", "stderr"}, []string{"native-dev " + crash, "native-dev \"fault\\n\""}},
		{"llvm-dev=stdout", []string{"native-dev", "llvm-release"}, []string{"stdout"}, []string{"llvm-dev \"other\\n\""}},
	} {
		t.Run(tc.diverge, func(t *testing.T) {
			fakeEnv(t, "DFH_DIVERGE", tc.diverge)
			code, rep, out := runCross(t, map[string]string{"cases/m.args": "mode\n", "cases/m.out": "same\n"}, "")
			if code != 1 || len(rep.Dogfoods) != 1 || rep.OK {
				t.Fatalf("run: exit %d, want 1\n%s", code, out)
			}
			d := rep.Dogfoods[0]
			if !slices.Equal(d.runModes(), allModeNames) {
				t.Fatalf("default modes: %q, want %q", d.runModes(), allModeNames)
			}
			for _, m := range allModeNames {
				c := d.run(t, m).caseOf(t, "m")
				diff := c.crossDiff()
				if !slices.Contains(tc.failing, m) {
					if diff != "" {
						t.Errorf("%s: a mode that agrees has a cross-mode diff %q", m, diff)
					}
					// The diverging mode itself fails its expected files.
					if !strings.HasPrefix(tc.diverge, m+"=") && c.Status != "pass" {
						t.Errorf("%s: %s %q", m, c.Status, c.Diffs)
					}
					continue
				}
				if c.Status != "fail" || diff == "" {
					t.Errorf("%s: %s, diffs %q: want a failure naming llvm-dev", m, c.Status, c.Diffs)
				}
			}
			first := d.run(t, tc.failing[0]).caseOf(t, "m")
			for _, w := range tc.want {
				if !strings.Contains(strings.Join(first.Diffs, "\n"), w) {
					t.Errorf("%s: diffs %q, want %q", tc.failing[0], first.Diffs, w)
				}
			}
			if len(d.CrossModes) != len(tc.failing) {
				t.Fatalf("cross-mode report %+v, want %d mismatches", d.CrossModes, len(tc.failing))
			}
			for i, x := range d.CrossModes {
				if x.Status != "fail" || x.Case != "m" || x.Target != hostTarget() || !slices.Equal(x.Modes, []string{"llvm-dev", tc.failing[i]}) || !slices.Equal(x.Kinds, tc.kinds) || len(x.Diffs) == 0 {
					t.Errorf("mismatch %d: %+v, want modes llvm-dev,%s kinds %q", i, x, tc.failing[i], tc.kinds)
				}
			}
		})
	}
}

// TestCrossModeSeeds: seeds are compared one by one, and the diff names
// the seed.
func TestCrossModeSeeds(t *testing.T) {
	fakeEnv(t, "DFH_DIVERGE", "native-dev=stdout@2")
	code, rep, out := runCross(t, map[string]string{"cases/s.args": "mode\n", "cases/s.sim": "seeds 1..3\n", "cases/s.out": "same\n"}, "", "-modes", "llvm-dev,native-dev")
	if code != 1 || len(rep.Dogfoods) != 1 {
		t.Fatalf("run: exit %d, want 1\n%s", code, out)
	}
	c := rep.Dogfoods[0].run(t, "native-dev").caseOf(t, "s")
	var cross []string
	for _, d := range c.Diffs {
		if strings.Contains(d, "differs from llvm-dev") {
			cross = append(cross, d)
		}
	}
	if len(cross) != 1 || !strings.HasPrefix(cross[0], "seed 2: differs from llvm-dev: stdout") {
		t.Errorf("diffs %q: want one cross-mode diff, for seed 2", c.Diffs)
	}
}

// TestCrossModeSimTest: a mode test case runs mk test --sim with the
// mode's flags; mk test's own report, which the case does not judge, is
// not compared, its exit status is.
func TestCrossModeSimTest(t *testing.T) {
	cases := map[string]string{"cases/t.sim": "mode test\nseed 1\n"}
	fakeEnv(t, "DFH_DIVERGE", "native-dev=stdout")
	code, rep, out := runCross(t, cases, "")
	if code != 0 || len(rep.Dogfoods) != 1 {
		t.Fatalf("run with an unjudged report that differs: exit %d, want 0\n%s", code, out)
	}
	d := rep.Dogfoods[0]
	if c := d.run(t, "native-dev").caseOf(t, "t"); !strings.Contains(c.Command, "--backend=native") || strings.Contains(c.Command, "--release") {
		t.Errorf("native-dev: mk test command %q", c.Command)
	}
	if c := d.run(t, "llvm-release").caseOf(t, "t"); !strings.Contains(c.Command, "--release") || strings.Contains(c.Command, "--backend") {
		t.Errorf("llvm-release: mk test command %q", c.Command)
	}
	if d.Compared != 2 {
		t.Errorf("compared %d, want 2", d.Compared)
	}
	fakeEnv(t, "DFH_DIVERGE", "native-dev=code")
	code, rep, out = runCross(t, cases, "")
	if code != 1 || len(rep.Dogfoods) != 1 {
		t.Fatalf("run with an exit status that differs: exit %d, want 1\n%s", code, out)
	}
	if c := rep.Dogfoods[0].run(t, "native-dev").caseOf(t, "t"); !strings.Contains(c.crossDiff(), "differs from llvm-dev: exit: llvm-dev exit code 0, native-dev exit code 1") {
		t.Errorf("native-dev: diffs %q", c.Diffs)
	}
}

// TestCrossModeDeclaredDifference: a case whose files differ between dev
// and release declares that the profiles differ, so llvm-release is not
// compared with the dev modes; native-dev still is.
func TestCrossModeDeclaredDifference(t *testing.T) {
	fakeEnv(t, "DFH_DIVERGE", "llvm-release=stdout")
	code, rep, out := runCross(t, map[string]string{"cases/m.args": "mode\n", "cases/m.out": "same\n", "cases/m.release.out": "other\n"}, "")
	if code != 0 || len(rep.Dogfoods) != 1 {
		t.Fatalf("run: exit %d, want 0\n%s", code, out)
	}
	if d := rep.Dogfoods[0]; d.Compared != 1 || len(d.CrossModes) != 0 {
		t.Errorf("compared %d (want 1: native-dev with llvm-dev), mismatches %+v", d.Compared, d.CrossModes)
	}
}

// TestCrossModeKnownList: a listed mismatch that reproduces exactly is
// tolerated, its mode's own failure included; one that no longer
// reproduces, or reproduces differently, fails; one whose modes did not
// both run is not judged; and a list that names what does not exist is an
// error.
func TestCrossModeKnownList(t *testing.T) {
	cases := map[string]string{"cases/m.args": "mode\n", "cases/m.out": "same\n"}
	host := hostTarget()
	entry := suggestedEntry(t, cases, "native-dev=stdout", "m", "llvm-dev,native-dev")
	const digest = " 0/0 0123456789abcdef\n"
	for _, tc := range []struct {
		name, known, diverge string
		args                 []string
		code                 int
		native               string // the native-dev case's status, "" for none
		cross                string // the cross-mode report's status, "" for none
		detail               string // a substring of the native case's diffs or the dogfood's problems
	}{
		{"tolerated", "# a comment\n\n" + entry, "native-dev=stdout", nil, 0, "known", "known", ""},
		{"no longer reproduces", entry, "", nil, 1, "fail", "stale", "the known mismatch x/m " + host + " llvm-dev,native-dev lists stdout 0/0 "},
		{"no longer reproduces: now", entry, "", nil, 1, "fail", "stale", "and the modes now differ in nothing"},
		{"reproduces differently", entry, "native-dev=code", nil, 1, "fail", "stale", "and the modes now differ in exit 0/3"},
		{"modes not run", entry, "", []string{"-modes", "llvm-dev,llvm-release"}, 0, "", "", ""},
		{"-profile dev", entry, "", []string{"-profile", "dev"}, 0, "", "", ""},
		{"other mode unlisted", entry, "native-dev=stdout,llvm-release=code", nil, 1, "known", "known", ""},
		{"unknown case", "x/nope " + host + " llvm-dev,native-dev stdout" + digest, "", nil, 1, "pass", "", "names case nope"},
		{"bad target", "x/m arm-none llvm-dev,native-dev stdout" + digest, "", nil, 2, "", "", ""},
		{"bad mode", "x/m " + host + " llvm-dev,native-release stdout" + digest, "", nil, 2, "", "", ""},
		{"modes out of order", "x/m " + host + " native-dev,llvm-dev stdout" + digest, "", nil, 2, "", "", ""},
		{"one mode", "x/m " + host + " llvm-dev stdout" + digest, "", nil, 2, "", "", ""},
		{"bad kind", "x/m " + host + " llvm-dev,native-dev colour" + digest, "", nil, 2, "", "", ""},
		{"no case", "x " + host + " llvm-dev,native-dev stdout" + digest, "", nil, 2, "", "", ""},
		{"unknown dogfood", "y/m " + host + " llvm-dev,native-dev stdout" + digest, "", nil, 2, "", "", ""},
		{"listed twice", entry + entry, "", nil, 2, "", "", ""},
		{"no exits", "x/m " + host + " llvm-dev,native-dev stdout\n", "", nil, 2, "", "", ""},
		{"bad exits", "x/m " + host + " llvm-dev,native-dev exit 0-3\n", "", nil, 2, "", "", ""},
		{"bad exit", "x/m " + host + " llvm-dev,native-dev exit 0/crashed\n", "", nil, 2, "", "", ""},
		{"no digest", "x/m " + host + " llvm-dev,native-dev stdout 0/0\n", "", nil, 2, "", "", ""},
		{"exit line with a digest", "x/m " + host + " llvm-dev,native-dev exit 0/3 0123456789abcdef\n", "native-dev=code", nil, 1, "fail", "stale", "lists exit 0/3 0123456789abcdef, and the modes now differ in exit 0/3:"},
		{"bad digest", "x/m " + host + " llvm-dev,native-dev stdout 0/0 0123\n", "", nil, 2, "", "", ""},
		{"too many fields", "x/m " + host + " llvm-dev,native-dev stdout" + strings.TrimSuffix(digest, "\n") + " extra\n", "", nil, 2, "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeEnv(t, "DFH_DIVERGE", tc.diverge)
			code, rep, out := runCross(t, cases, tc.known, tc.args...)
			if code != tc.code {
				t.Fatalf("exit %d, want %d\n%s", code, tc.code, out)
			}
			if code == 2 {
				if !strings.Contains(out, "-known") {
					t.Errorf("the error does not name -known:\n%s", out)
				}
				return
			}
			d := rep.Dogfoods[0]
			if tc.native != "" {
				c := d.run(t, "native-dev").caseOf(t, "m")
				if c.Status != tc.native {
					t.Errorf("native-dev case: %s %q, want %s", c.Status, c.Diffs, tc.native)
				}
				if tc.detail != "" && !strings.Contains(strings.Join(append(c.Diffs, d.Problems...), "\n"), tc.detail) {
					t.Errorf("diffs %q, problems %q: want %q", c.Diffs, d.Problems, tc.detail)
				}
				if tc.native == "known" && (!strings.Contains(c.Reason, "known") || len(c.Diffs) == 0) {
					t.Errorf("a tolerated case keeps its diffs and says why: %q %q", c.Reason, c.Diffs)
				}
			}
			got := ""
			for _, x := range d.CrossModes {
				if slices.Equal(x.Modes, []string{"llvm-dev", "native-dev"}) {
					got = x.Status
				}
			}
			if got != tc.cross {
				t.Errorf("cross-mode report %+v: native-dev status %q, want %q", d.CrossModes, got, tc.cross)
			}
		})
	}
}

// TestCrossModeFlags: -modes takes llvm-dev, native-dev and llvm-release,
// runs them in that order and defaults to all three; -profile is the
// LLVM modes' spelling; anything else, or both flags, is a usage error.
func TestCrossModeFlags(t *testing.T) {
	cases := map[string]string{"cases/m.args": "mode\n", "cases/m.out": "same\n"}
	for _, tc := range []struct {
		args  []string
		code  int
		modes []string // the runs, or the substring of the error
	}{
		{nil, 0, allModeNames},
		{[]string{"-modes", "llvm-release,llvm-dev"}, 0, []string{"llvm-dev", "llvm-release"}},
		{[]string{"-modes", "native-dev"}, 0, []string{"native-dev"}},
		{[]string{"-modes", " llvm-dev , llvm-dev "}, 0, []string{"llvm-dev"}},
		{[]string{"-profile", "dev"}, 0, []string{"llvm-dev"}},
		{[]string{"-profile", "release"}, 0, []string{"llvm-release"}},
		{[]string{"-profile", "dev,release"}, 0, []string{"llvm-dev", "llvm-release"}},
		{[]string{"-modes", "native-release"}, 2, []string{"-modes \"native-release\""}},
		{[]string{"-modes", "bogus"}, 2, []string{"-modes \"bogus\""}},
		{[]string{"-modes", ","}, 2, []string{"-modes"}},
		{[]string{"-profile", "debug"}, 2, []string{"-profile \"debug\""}},
		{[]string{"-modes", "llvm-dev", "-profile", "dev"}, 2, []string{"-modes or -profile"}},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			fakeEnv(t)
			code, rep, out := runCross(t, cases, "", tc.args...)
			if code != tc.code {
				t.Fatalf("exit %d, want %d\n%s", code, tc.code, out)
			}
			if code == 2 {
				if !strings.Contains(out, tc.modes[0]) {
					t.Errorf("error %q, want %q", out, tc.modes[0])
				}
				return
			}
			if got := rep.Dogfoods[0].runModes(); !slices.Equal(got, tc.modes) {
				t.Errorf("runs %q, want %q", got, tc.modes)
			}
		})
	}
}

// TestCrossModeFreestanding: the native backend emits only hosted x86-64
// objects, so a freestanding dogfood runs in the LLVM modes, and a run
// left with no mode on its targets is a usage error.
func TestCrossModeFreestanding(t *testing.T) {
	cases := map[string]string{
		"pkg.mk":      strings.Replace(fmt.Sprintf(dfhPkg, `pkg.Bin(name: "x", root: "src", link_script: "k.ld", cpu: "", subsystem: "console")`), "targets: []", `targets: ["x86_64-freestanding"]`, 1),
		"cases/m.out": "same\n",
	}
	fakeEnv(t, "MK_DOGFOOD_QEMU", "none")
	_, rep, out := runCross(t, cases, "", "-target", targetFree)
	if len(rep.Dogfoods) != 1 {
		t.Fatalf("no report\n%s", out)
	}
	if got := rep.Dogfoods[0].runModes(); !slices.Equal(got, []string{"llvm-dev", "llvm-release"}) {
		t.Errorf("freestanding runs %q, want llvm-dev and llvm-release", got)
	}
	code, _, out := runCross(t, cases, "", "-target", targetFree, "-modes", "native-dev")
	if code != 2 || !strings.Contains(out, "native-dev") {
		t.Errorf("-modes native-dev on x86_64-freestanding alone: exit %d, want 2\n%s", code, out)
	}
}

// TestCrossModeLinuxBatch: a Windows host runs the Linux cases of every
// mode in one batch under the WSL lock, each mode with executables and
// budgets of its own, and compares their results as the host's.
func TestCrossModeLinuxBatch(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("a Linux host runs its Linux cases itself, not in a batch through wsl.exe")
	}
	tmp := t.TempDir()
	files := dogfoodFiles("x")
	files["cases/m.args"], files["cases/m.out"] = "mode\n", "same\n"
	write(t, filepath.Join(tmp, "x"), files)
	d, err := loadDogfood(filepath.Join(tmp, "x"), nil)
	if err != nil {
		t.Fatal(err)
	}
	fakeEnv(t)
	h := testHarness(t, filepath.Join(tmp, "work"))
	h.targets, h.modes, h.pwsh = []string{targetLinux}, allModes, "pwsh-stub"
	var got []Job
	h.lockedRunner = func(_ *Dogfood, jobs []Job) (*JobResults, error) {
		got = jobs
		res := &JobResults{}
		for _, j := range jobs {
			out := "same\n"
			if strings.Contains(j.Suite, "native-dev") {
				out = "other\n"
			}
			res.Results = append(res.Results, JobResult{Stdout: []byte(out)})
		}
		return res, nil
	}
	h.runAll([]*Dogfood{d})
	if len(got) != 3 {
		t.Fatalf("%d jobs, want one per mode: %+v", len(got), got)
	}
	for i, m := range allModeNames {
		j := got[i]
		if j.Suite != targetLinux+" "+m || j.Case != targetLinux+" "+m+" m" || !strings.Contains(strings.Join(j.Argv, " "), "x86_64-linux-"+m) {
			t.Errorf("job %d: suite %q case %q argv %q, want %s's own", i, j.Suite, j.Case, j.Argv, m)
		}
	}
	dr := h.rep.Dogfoods[0]
	if dr.Compared != 2 || len(dr.CrossModes) != 1 || dr.CrossModes[0].Modes[1] != "native-dev" || dr.CrossModes[0].Status != "fail" {
		t.Fatalf("compared %d, mismatches %+v", dr.Compared, dr.CrossModes)
	}
	for _, rr := range dr.Runs {
		c := rr.Cases[0]
		cross := slices.ContainsFunc(c.Diffs, func(s string) bool {
			return strings.HasPrefix(s, "differs from llvm-dev: stdout differs at byte 0 (line 1): llvm-dev \"same\\n\", native-dev \"other\\n\"")
		})
		if (rr.Mode == "native-dev") != cross || (rr.Mode == "native-dev") != (rr.Status == "fail") {
			t.Errorf("%s: %s, diffs %q", rr.Mode, rr.Status, c.Diffs)
		}
	}
}

// TestCrossModeState: a whole-folder run records each mode's pass under
// its own key, and -changed runs a dogfood again for a mode it has not
// passed in.
func TestCrossModeState(t *testing.T) {
	tmp := t.TempDir()
	dogs := filepath.Join(tmp, "Dogfoods")
	files := dogfoodFiles("x")
	files["cases/m.args"], files["cases/m.out"] = "mode\n", "same\n"
	write(t, filepath.Join(dogs, "x"), files)
	work := filepath.Join(tmp, "work")
	fakeEnv(t)
	common := []string{"run", "-dir", dogs, "-work", work, "-mk", selfExe(t), "-target", hostTarget()}
	var out bytes.Buffer
	if code := run(append(common, "-modes", "llvm-dev,native-dev"), &out, &out); code != 0 {
		t.Fatalf("run: exit %d\n%s", code, out.String())
	}
	b, err := os.ReadFile(filepath.Join(work, "dogfood-state", "x.json"))
	if err != nil {
		t.Fatal(err)
	}
	var st State
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for k := range st.Passed {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if want := []string{"x " + hostTarget() + " llvm-dev", "x " + hostTarget() + " native-dev"}; !slices.Equal(keys, want) {
		t.Errorf("state keys %q, want %q", keys, want)
	}
	out.Reset()
	if code := run(append(common, "-changed", "-modes", "native-dev"), &out, &out); code != 0 || !strings.Contains(out.String(), "unchanged since its last pass") {
		t.Errorf("-changed in a mode that passed: exit %d\n%s", code, out.String())
	}
	out.Reset()
	if code := run(append(common, "-changed"), &out, &out); code != 0 || strings.Contains(out.String(), "unchanged since") || !strings.Contains(out.String(), "llvm-release") {
		t.Errorf("-changed with a mode not yet passed: exit %d\n%s", code, out.String())
	}
}
