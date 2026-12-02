// Why: the generator's profile gen draws module-private fn values, their
// composites, spawned module-private functions and const dyn.SharedRef
// values, each a form whose unsound version the checker must reject and
// whose sound version must run clean; either property could be lost by a
// checker or generator change without a test that judges the forms.
//
// What: TestSoundGen_FormRejections, with genFormFnOf, genFormKey and
// genFormWant, and TestSoundGen_GenStream, which pins the profile's text.
//
// How: generates programs of profile gen, checks each, maps every
// diagnostic to the top-level function it falls in (topFuncs), and runs the
// accepted programs and the rejected ones whose diagnostics all fall in
// hole functions in the tagged evaluator.

package corpus

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"mk/internal/driver"
)

// genFormFn is one generated function of a profile gen shape.
type genFormFn struct {
	shape   int
	variant string
	hole    bool
}

// genFormKey names one (shape, variant, hole) form.
type genFormKey struct {
	variant string
	hole    bool
}

// genFormFnOf classifies the top-level function name with body text; ok is
// false for a function of no profile gen shape. A hole function's
// diagnostics must all be E0505.
func genFormFnOf(name, body string) (f genFormFn, ok bool) {
	pre := strings.TrimRight(name, "0123456789")
	if pre == name {
		return f, false
	}
	switch pre {
	case "Pf":
		v := "result"
		switch {
		case strings.Contains(body, " := Pv"):
			v = "exact"
		case strings.Contains(body, "(Pv"):
			v = "arg"
		case strings.Contains(body, ": fn(dst:"):
			v = "typed"
		}
		return genFormFn{shape: 90, variant: "Pf " + v, hole: strings.Contains(body, ", &z)")}, true
	case "Pc":
		v := "record"
		switch {
		case strings.Contains(body, "]fn("):
			v = "array"
		case strings.Contains(body, "?fn("):
			v = "optional"
		}
		return genFormFn{shape: 91, variant: "Pc " + v, hole: strings.Contains(body, ", &z)")}, true
	case "Tg":
		v := "direct"
		switch {
		case strings.Contains(body, "s.go f("):
			v = "local"
		case strings.Contains(body, "s.go Th"):
			v = "forwarded"
		}
		return genFormFn{shape: 92, variant: "Tg " + v, hole: strings.Contains(body, ", &short)")}, true
	case "Pv", "Ps", "Pa", "Tw", "Th":
		return genFormFn{variant: pre}, true
	}
	return f, false
}

// genFormUse matches a line that uses a form: a call of Pfn, Pcn or Tgn,
// or a const SharedRef Rdn.
var genFormUse = regexp.MustCompile(`\b(?:Pf|Pc|Tg)[0-9]+\(|\bRd[0-9]+\b`)

// genFormWant is every form the profile must draw.
func genFormWant() []genFormKey {
	var want []genFormKey
	for _, v := range []string{"Pf exact", "Pf typed", "Pf arg", "Pf result", "Pc array", "Pc optional", "Pc record", "Tg direct", "Tg local", "Tg forwarded"} {
		want = append(want, genFormKey{v, true}, genFormKey{v, false})
	}
	for _, v := range []string{"Pv", "Ps", "Pa", "Tw", "Th"} {
		want = append(want, genFormKey{v, false})
	}
	return want
}

// TestSoundGen_FormRejections: among MK_SOUND_GEN_N (default 1,500)
// programs of profile gen from the default base, every hole function is
// rejected with E0505 inside it and nothing else, no benign one has a
// diagnostic inside it, no form's use (genFormUse) has an E0505, no
// program is a defect, every form occurs, each of
// S90 to S93 is in an accepted program, every accepted program runs clean
// in the tagged evaluator, and each hole form's dead read is seen by a
// tagged run of a program rejected only inside its hole functions.
func TestSoundGen_FormRejections(t *testing.T) {
	t.Parallel()
	prof, ok := ParseProfile("gen")
	if !ok {
		t.Fatal("no profile gen: the generator draws none of the module-private fn value, composite, spawn and const SharedRef forms")
	}
	s := soundSess(t)
	n := soundInt(t, "MK_SOUND_GEN_N", 1500)
	seen := map[genFormKey]int{}
	acc := map[int]int{}
	caught := map[string]int{}
	runs, clean := 0, 0
	progs, useRejected := 0, 0
	var bad []string
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i := range n {
		p := GenerateSound(prof, ProgramSeed(DefaultSoundBase, i))
		if !slices.ContainsFunc(p.Shapes, func(id uint16) bool { return id >= 90 }) {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			name := fmt.Sprintf("sound/genforms%d", soundUnitN.Add(1))
			defer s.Forget([]string{name})
			out := s.CheckUnit(driver.UnitInput{Name: name, Files: []driver.UnitFile{{Path: "sound.mk", Text: p.Text}}})
			class, _ := classifySoundProg(p, out.Report)
			lines := strings.Split(p.Text, "\n")
			var ds []int
			var codes []string
			for _, e := range out.Report.Diags {
				pos := out.Sources.Position(e.Diag.At.StartPos())
				if filepath.Base(pos.Path) == "sound.mk" {
					ds = append(ds, int(pos.Line))
					codes = append(codes, e.Diag.Code.String())
				}
			}
			type found struct {
				f    genFormFn
				name string
				in   []string
			}
			var fns []found
			inHoles := 0
			for fn, sp := range topFuncs(p.Text) {
				f, ok := genFormFnOf(fn, strings.Join(lines[sp[0]-1:sp[1]], "\n"))
				if !ok {
					continue
				}
				var in []string
				for j, l := range ds {
					if l >= sp[0] && l <= sp[1] {
						in = append(in, codes[j])
					}
				}
				if f.hole {
					inHoles += len(in)
				}
				fns = append(fns, found{f, fn, in})
			}
			// A form's use (a call of Pfn, Pcn or Tgn, a read of Rdn) takes
			// its argument as every shape of Run does, so it may meet Run's
			// own conflicts (a live loan, a name not yet initialized), but
			// the loan it stores never outlives its owner there (E0505).
			var atUse, wrongAtUse []string
			for j, l := range ds {
				if !genFormUse.MatchString(lines[l-1]) {
					continue
				}
				at := fmt.Sprintf("%s at line %d: %s", codes[j], l, strings.TrimSpace(lines[l-1]))
				atUse = append(atUse, at)
				if codes[j] == "E0505" {
					wrongAtUse = append(wrongAtUse, at)
				}
			}
			// The tagged runs: an accepted program must run clean; one
			// rejected only inside its hole functions, run as rejected,
			// shows the hole's dead read on some seed.
			var holeRun []string
			var viol []string
			ran := 0
			if class == "accepted" || class == "rejected" && inHoles == len(ds) && len(ds) == len(out.Report.Diags) {
				for _, k := range RunSeeds(p.Seed, 4) {
					r := SoundRunOn(s, SoundRunSpec{Unit: name, Fn: "Run", Args: []uint64{k}, Tag: &SoundTag{Seed: k, Rejected: class != "accepted"}})
					if r.Skipped != "" || r.ErrKind != "" {
						continue
					}
					ran++
					if len(r.Violations) > 0 {
						viol = append(viol, r.Violations[0].Text)
					}
				}
				if class == "rejected" && len(viol) > 0 {
					for _, x := range fns {
						if x.f.hole {
							holeRun = append(holeRun, x.f.variant)
						}
					}
				}
			}
			mu.Lock()
			defer mu.Unlock()
			progs++
			if len(atUse) > 0 {
				useRejected++
			}
			if len(wrongAtUse) > 0 {
				bad = append(bad, fmt.Sprintf("program %d (seed %#x): a form's use stores a loan past its owner: %v", i, p.Seed, wrongAtUse))
			}
			switch class {
			case "accepted":
				for _, id := range p.Shapes {
					acc[int(id)]++
				}
				runs += ran
				if len(viol) > 0 {
					bad = append(bad, fmt.Sprintf("program %d (seed %#x): accepted, but a tagged run reads a dead value: %s", i, p.Seed, viol[0]))
				} else {
					clean += ran
				}
			case "rejected":
				for _, v := range holeRun {
					caught[v]++
				}
			default:
				bad = append(bad, fmt.Sprintf("program %d (seed %#x): %s", i, p.Seed, class))
				return
			}
			for _, x := range fns {
				seen[genFormKey{x.f.variant, x.f.hole}]++
				switch {
				case x.f.hole && (len(x.in) == 0 || slices.ContainsFunc(x.in, func(c string) bool { return c != "E0505" })):
					bad = append(bad, fmt.Sprintf("program %d: hole function %s (%s) has not exactly E0505 inside it (codes inside: %v)", i, x.name, x.f.variant, x.in))
				case !x.f.hole && len(x.in) > 0:
					bad = append(bad, fmt.Sprintf("program %d: benign function %s (%s) has diagnostics %v inside it", i, x.name, x.f.variant, x.in))
				}
			}
		}()
	}
	wg.Wait()
	for _, b := range bad[:min(len(bad), 20)] {
		t.Error(b)
	}
	if len(bad) > 20 {
		t.Errorf("... and %d more", len(bad)-20)
	}
	want := genFormWant()
	for _, k := range want {
		t.Logf("%-14s hole=%-5v %5d functions", k.variant, k.hole, seen[k])
		if seen[k] == 0 {
			t.Errorf("%s hole=%v: no function of that form in %d programs", k.variant, k.hole, n)
		}
		if k.hole {
			t.Logf("%-14s hole runs with a dead read: %d", k.variant, caught[k.variant])
			if caught[k.variant] == 0 {
				t.Errorf("%s: no tagged run of a program rejected only by its holes reads the dead value", k.variant)
			}
		}
	}
	if len(seen) != len(want) {
		t.Errorf("%d forms seen, %d expected: %v", len(seen), len(want), seen)
	}
	for id := 90; id <= 93; id++ {
		if acc[id] == 0 {
			t.Errorf("S%02d is in no accepted program of %d", id, n)
		}
	}
	t.Logf("programs with a form's use meeting a conflict of Run's: %d of %d", useRejected, progs)
	t.Logf("accepted programs' tagged runs: %d clean of %d", clean, runs)
	if runs == 0 {
		t.Error("no accepted program ran")
	}
}

// TestSoundGen_GenStream: profile gen's first 200 programs from the default
// base and their twins give the same text on every generation, the pinned
// digest's (soundStreamDigest). A change to the profile's text writes the
// new digest.
func TestSoundGen_GenStream(t *testing.T) {
	t.Parallel()
	const want = "39bbb43eb9bb81e5709fbbd7690cab8d823db7a7ecb41342c095e00f6ebbf808"
	got := soundStreamDigest(ProfileGen, 200)
	if again := soundStreamDigest(ProfileGen, 200); again != got {
		t.Fatalf("two generations of profile gen differ (digests %s and %s)", got, again)
	}
	t.Logf("gen 200: %s", got)
	if got != want {
		t.Errorf("profile gen's first 200 programs differ from the pinned stream (digest %s, want %s)", got, want)
	}
}
