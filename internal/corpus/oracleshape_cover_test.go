// Why: a shape program compares four executions only when each side builds
// it the way the shape means: internal/native emitting its code itself, and
// the evaluator left out only of a program whose forms it is known to get
// wrong. A form the sets drop, or a program the native side leaves to LLVM,
// compares nothing the other sides do not.
//
// What: TestOracleShape_NativeKinds, TestOracleShape_NativeBatches and
// TestOracleShape_SetForms, with shapeNativePacks and shapeNativeTargets.
//
// How: the native tests build batches on the native side alone, for the
// host and for x86_64-linux, and read every pack's decision
// (TestHooks.OnPack), keyed by the program module of the pack's first
// function; a pack of several modules reports only its first, so a batch
// internal/native emits whole must report no fallback at all. The set test
// reads the programs of the quick and long sets against
// oracleshape_known.txt.

package corpus

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"mk/internal/driver"
)

// shapeNativePacks builds progs (one call each) as one batch on the native
// side for target and returns every pack of a program module, by the index
// of the program whose module leads it.
func shapeNativePacks(t *testing.T, label string, progs []OracleShapeProgram, target string) map[int][]driver.PackEvent {
	t.Helper()
	var sp []SoundProgram
	var seeds [][]uint64
	for _, p := range progs {
		sp = append(sp, p.SoundProgram)
		seeds = append(seeds, RunSeeds(p.Seed, 1))
	}
	dir := t.TempDir()
	if err := writeUnitFiles(filepath.Join(dir, label), OracleBatch(sp, seeds)); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	packs := map[int][]driver.PackEvent{}
	cfg := driver.Config{Tools: needLLVM(t), CacheDir: OracleCacheDir(), CacheBudget: OracleCacheBudget}
	cfg.TestHooks.EmitMissObjects = true
	cfg.TestHooks.OnPack = func(e driver.PackEvent) {
		if !oracleProgramPack.MatchString(e.First) {
			return
		}
		var i int
		if _, err := fmt.Sscanf(e.First, "p%04d.", &i); err != nil {
			t.Errorf("pack %s: first %q names no program", e.Name, e.First)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		packs[i] = append(packs[i], e)
	}
	r := OracleSideRunner(dir, cfg, filepath.Join(dir, "exe"), SideNative)
	if _, err := r.Build(label, target, SideNative.Profile()); err != nil {
		t.Fatal(err)
	}
	return packs
}

// shapeNativeEmitted reports whether internal/native emits every program of
// kind (a kind with no fallback reason).
func shapeNativeEmitted(kind OracleShapeKind) bool { return kind.NativeFallback() == "" }

// shapeNativeTargets is the targets the native tests build for: the host
// and x86_64-linux (a build needs no Linux to run it).
func shapeNativeTargets() []string {
	targets := []string{driver.HostTarget().Name}
	if targets[0] != "x86_64-linux" {
		targets = append(targets, "x86_64-linux")
	}
	return targets
}

// TestOracleShape_NativeKinds: one program of every kind, with every form,
// and every form's program alone of the kinds internal/native emits, built
// for the native side on the host target and x86_64-linux: each program of
// a kind it emits has its packs emitted by internal/native, none falls
// back; a kind it leaves to LLVM falls back for the reason NativeFallback
// gives, and for no other.
func TestOracleShape_NativeKinds(t *testing.T) {
	t.Parallel()
	for _, target := range shapeNativeTargets() {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			shapeNativeKinds(t, target)
		})
	}
}

func shapeNativeKinds(t *testing.T, target string) {
	var whole, forms []OracleShapeProgram
	for _, kind := range OracleShapeKinds {
		whole = append(whole, GenerateOracleShape(kind, OracleShapeSeed(0x4e4b494e44, kind, 0), nil))
		if !shapeNativeEmitted(kind) {
			continue
		}
		for _, f := range OracleShapeForms(kind) {
			p, err := GenerateOracleShapeForm(f, OracleShapeSeed(0x4e464f524d, kind, 0))
			if err != nil {
				t.Fatal(err)
			}
			forms = append(forms, p)
		}
	}
	// The whole programs are few enough that the native side's dev build
	// keeps every module's packs apart from the others': each leads its own.
	packs := shapeNativePacks(t, "kinds", whole, target)
	for i, p := range whole {
		if len(packs[i]) == 0 {
			t.Errorf("%s (seed %#x): no pack of its module", p.Kind, p.Seed)
		}
		why := p.Kind.NativeFallback()
		fell := false
		for _, e := range packs[i] {
			switch {
			case why == "" && !e.Native:
				t.Errorf("%s (seed %#x, forms %v): pack %s (%s) fell back to LLVM: %s", p.Kind, p.Seed, p.Forms, e.Name, e.First, e.FallbackReason)
			case why != "" && !e.Native && e.FallbackReason != why:
				t.Errorf("%s (seed %#x): pack %s (%s) fell back to LLVM for %q, not %q", p.Kind, p.Seed, e.Name, e.First, e.FallbackReason, why)
			case !e.Native:
				fell = true
			}
		}
		if why != "" && !fell {
			t.Errorf("%s (seed %#x): no pack fell back to LLVM, yet NativeFallback gives %q: internal/native emits the kind now, so batch it with the rest", p.Kind, p.Seed, why)
		}
	}
	// The form programs may share packs: none may fall back.
	packs = shapeNativePacks(t, "forms", forms, target)
	for i, evs := range packs {
		for _, e := range evs {
			if !e.Native {
				t.Errorf("form %v (seed %#x): pack %s (%s) fell back to LLVM: %s", forms[i].Forms, forms[i].Seed, e.Name, e.First, e.FallbackReason)
			}
		}
	}
}

// TestOracleShape_NativeBatches: the quick set's shape programs, and a set
// of eight programs of every kind (more modules than the native side's dev
// build keeps one pack each), split into batches as the oracle runs them,
// built for the native side on the host target and x86_64-linux: no batch
// holds both a program internal/native emits and one it leaves to LLVM, a
// batch of programs it emits reports no fallback pack and at least one
// native one, and no pack led by such a program falls back.
func TestOracleShape_NativeBatches(t *testing.T) {
	t.Parallel()
	known, err := LoadOracleShapeKnown()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name    string
		base    uint64
		perKind int
	}{{"quick", shapeQuickBase, 2}, {"eight", 0xdeadbeef, 8}} {
		for _, target := range shapeNativeTargets() {
			t.Run(c.name+"/"+target, func(t *testing.T) {
				t.Parallel()
				batches := OracleShapeBatches(OracleShapeSet(c.base, c.perKind, known))
				for bi, batch := range batches {
					b := batch.Programs
					if len(b) > OracleBatchMax {
						t.Errorf("batch %d holds %d programs, more than %d", bi, len(b), OracleBatchMax)
					}
					var emitted, left []string
					for _, p := range b {
						if shapeNativeEmitted(p.Kind) {
							emitted = append(emitted, p.Kind.String())
						} else {
							left = append(left, p.Kind.String())
						}
					}
					if batch.Native != (len(left) == 0) {
						t.Errorf("batch %d is Native %v but holds %d programs of kinds internal/native leaves to LLVM", bi, batch.Native, len(left))
					}
					if len(emitted) > 0 && len(left) > 0 {
						t.Errorf("batch %d holds programs internal/native emits (%d: %s) beside programs it leaves to LLVM (%d: %s): a pack they share falls back whole",
							bi, len(emitted), strings.Join(slices.Compact(emitted), " "), len(left), strings.Join(slices.Compact(left), " "))
					}
					packs := shapeNativePacks(t, fmt.Sprintf("b%d", bi), b, target)
					native, fallback := 0, map[string]int{}
					for i, evs := range packs {
						for _, e := range evs {
							if e.Native {
								native++
								continue
							}
							fallback[e.FallbackReason]++
							if shapeNativeEmitted(b[i].Kind) {
								t.Errorf("batch %d: pack %s, led by program %d (%s, seed %#x), fell back to LLVM: %s", bi, e.Name, i, b[i].Kind, b[i].Seed, e.FallbackReason)
							}
						}
					}
					if len(left) == 0 && (len(fallback) > 0 || native == 0) {
						t.Errorf("batch %d of %d programs internal/native emits: %d packs emitted natively, fallbacks %v", bi, len(b), native, fallback)
					}
					t.Logf("batch %d: %d programs, %d native packs, fallbacks %v", bi, len(b), native, fallback)
				}
			})
		}
	}
}

// shapeListedEvalOnly reports whether known lists form, and on the
// evaluator alone.
func shapeListedEvalOnly(known OracleShapeKnownList, form string) bool {
	n := 0
	for _, k := range known.Entries {
		if k.Form != form {
			continue
		}
		if k.Side != SideEval {
			return false
		}
		n++
	}
	return n > 0
}

// shapeListedCompiled reports whether known lists form on a compiled side.
func shapeListedCompiled(known OracleShapeKnownList, form string) bool {
	return slices.ContainsFunc(known.Entries, func(k OracleShapeKnown) bool { return k.Form == form && k.Side != SideEval })
}

// TestOracleShape_SetForms: the quick set and the long set's shape programs
// hold every form of every kind but those oracleshape_known.txt lists on a
// compiled side; a form it lists for the evaluator alone is in programs
// compared on their compiled sides alone and in no program the evaluator
// runs, and every other form is in a program the evaluator runs. A program
// compared without the evaluator holds only such forms and what they need.
// Every program has its own seed and a plant, once, inside a form it holds.
func TestOracleShape_SetForms(t *testing.T) {
	t.Parallel()
	known, err := LoadOracleShapeKnown()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name    string
		base    uint64
		perKind int
	}{{"quick", shapeQuickBase, 2}, {"long", DefaultSoundBase, OracleBatchMax / len(OracleShapeKinds)}} {
		set := OracleShapeSet(c.base, c.perKind, known)
		withEval, withoutEval := map[string]int{}, map[string]int{}
		seeds := map[uint64]bool{}
		for _, p := range set {
			if seeds[p.Seed] {
				t.Errorf("%s set: seed %#x twice", c.name, p.Seed)
			}
			seeds[p.Seed] = true
			if p.Plant[0] == "" || p.Plant[0] == p.Plant[1] || strings.Count(p.Text, p.Plant[0]) != 1 || !slices.Contains(p.Forms, p.PlantForm) {
				t.Errorf("%s set: %s program (seed %#x, forms %v): plant %q in %s occurs %d times", c.name, p.Kind, p.Seed, p.Forms, p.Plant, p.PlantForm, strings.Count(p.Text, p.Plant[0]))
			}
			for _, f := range p.Forms {
				if p.EvalOut {
					withoutEval[f]++
					if !shapeListedEvalOnly(known, f) && !slices.ContainsFunc(p.Forms, func(g string) bool {
						return shapeListedEvalOnly(known, g) && slices.Contains(OracleShapeFormNeeds(g), f)
					}) {
						t.Errorf("%s set: program %#x is compared without the evaluator but holds %s, which the list does not name for the evaluator alone", c.name, p.Seed, f)
					}
				} else {
					withEval[f]++
				}
			}
		}
		for _, kind := range OracleShapeKinds {
			for _, f := range OracleShapeForms(kind) {
				switch {
				case shapeListedCompiled(known, f):
					if withEval[f]+withoutEval[f] > 0 {
						t.Errorf("%s set: %s, listed on a compiled side, is in %d programs", c.name, f, withEval[f]+withoutEval[f])
					}
				case shapeListedEvalOnly(known, f):
					if withoutEval[f] < c.perKind || withEval[f] > 0 {
						t.Errorf("%s set: %s, listed for the evaluator alone, is in %d programs compared on their compiled sides alone (want %d) and %d the evaluator runs (want 0)",
							c.name, f, withoutEval[f], c.perKind, withEval[f])
					}
				default:
					if withEval[f] < c.perKind {
						t.Errorf("%s set: %s is in %d programs the evaluator runs, want %d", c.name, f, withEval[f], c.perKind)
					}
				}
			}
		}
	}
}
