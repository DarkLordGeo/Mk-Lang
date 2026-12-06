// Why: the shape programs are only worth their builds if each emits every
// form it claims, the checker accepts it, a planted change inside a form
// reaches the oracle's comparison, and the known-defect list stays true.
//
// What: TestOracleShape_Forms, TestOracleShape_FormPrograms,
// TestOracleShape_KnownListParse, TestOracleShape_Planted,
// TestOracleShape_PnoneRelease and TestOracleShape_Known, with
// shapeFormChecks, the test's own description of every form, and
// oracleShapeQuick, the quick set's shape batches.
//
// How: the form descriptions are regular expressions over the program text
// written here, apart from the generator. The planted test plants each
// program of a set's batches on every side it runs on in turn, the
// evaluator included, and expects that side alone out of line on every
// seed. The known-defect test runs each
// listed form's program alone on the four sides and fails for a listed
// failure that no longer happens and for any failure the list does not
// name.

package corpus

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"mk/internal/driver"
	"mk/internal/types"
)

// shapeFormChecks describes each form: the program text holds it when every
// expression matches (and every "!" one does not).
var shapeFormChecks = map[string][]string{
	"swap/slice-dyn":         {`\(mut s\.a\[\.\.\]\)\.Swap\(i, j\)`, `SwTwice\(mut sw, swi, swj\)`},
	"swap/slice-param":       {`SwSl\(xs: mut \[\]i64, i: int, j: int\) \{\n    xs\.Swap\(i, j\)`, `SwSl\(mut s\.a\[\.\.\], j, i\)`},
	"swap/mem-field":         {`Swap\(mut s\.a\[i\], mut s\.n\)`},
	"swap/reborrow":          {`SwTwice\(s: mut Sw, i: int, j: int\) \{\n    SwStep\(s, i, j\)\n    SwStep\(s, j, i\)`},
	"swap/nested":            {`SwTwice\(mut swo\.inner, swj, swi\)`, `for v in swo\.inner\.a`},
	"swap/same-index":        {`SwTwice\(mut sw, swj, swj\)`},
	"pnone/table10":          {`const PnT10: \[3\]fn\((i64, ){9}i64\): i64 = \[PnA10, PnB10, PnC10\]`, `become PnT10\[int\(a0 % 3\)\]\(`},
	"pnone/table11":          {`const PnT11: \[3\]fn\((i64, ){10}i64\): i64 = \[PnA11, PnB11, PnC11\]`, `become PnT11\[int\(a0 % 3\)\]\(`},
	"pnone/direct11":         {`PnD\((a\d+: i64, ){10}a10: i64\): i64`, `become PnE\(`, `become PnD\(`},
	"pnone/big-helper":       {`PnBig\(a0\)`, `var buf: \[(5[2-9]\d|6[0-4]\d)\]i64`},
	"pnone/big-frame":        {`var loc: \[(5[2-9]\d|6\d\d)\]i64`, `\+% got\)`},
	"pnone/call-table":       {`PnT10\[int\(k & 1\)\]\(k & \d+, k, `, `PnT11\[int\(k & 1\)\]\(k & \d+, k, `},
	"enum/to-tag":            {`t0 := i8\(e0\)\n`, `\n        h = h \*% 31 \+% i64\(t0\)\n`, `\n        h = h \*% 31 \+% Trunc\[i64\]\(t7\)\n`, `Min = -9223372036854775808`, `Max = 18446744073709551615`},
	"enum/widen":             {`\+% i64\(e0\) \*% \d+`, `\+% i64\(e5\) \*% \d+`, `!i64\(e7\)`},
	"enum/trunc-u8":          {`i64\(Trunc\[u8\]\(t0\)\)`, `i64\(Trunc\[u8\]\(t7\)\)`},
	"enum/match-variant":     {`match e1 \{`, `match e3 \{`, `match e5 \{`, `\.Max \{`},
	"enum/match-variant-neg": {`match e0 \{`, `match e2 \{`, `match e4 \{`, `\.Neg \{`},
	"enum/match-variant64":   {`match e6 \{`, `match e7 \{`},
	"enum/match-tag":         {`match t0 \{`, `\n            -128 \{ \d+ \}`, `\n            255 \{ \d+ \}`, `\n            18446744073709551615 \{ \d+ \}`, `\n            -9223372036854775808 \{ \d+ \}`, `\n            -1 \{ \d+ \}`},
	"enum/cast-back":         {`Cast\[EnU8\]\(t1\)`, `Cast\[EnU64\]\(t7\)`, `Cast\[EnI8\]\(t0\)`},
	"enum/cast-back-neg":     {`Cast\[EnI8\]\(t0\)`, `Cast\[EnI64\]\(t6\)`, `!if t0 >= 0`},
	"byval/16":               {`Bv16F\(s: Bv16, x: i64, y: i32, z: u8, v: i64\): i64`, `Bv16F\(Bv16\(a: k, b: k >> 3\)`},
	"byval/24":               {`Bv24F\(s: Bv24, x: i64, y: i64, z: i16, u: u32, v: i64\): i64`, `Bv24F\(Bv24\(`},
	"byval/40":               {`Bv40F\(s: Bv40, x: i64, y: i8, z: i64\): i64`, `Bv40F\(Bv40\(`},
	"byval/two-structs":      {`BvTwo\(s: Bv40, t: Bv24, x: i64, y: u8, z: i64\): i64`, `BvTwoB\(s: Bv40, t: Bv24,`},
	"byval/regs-first":       {`BvMid\(x: i64, y: i32, s: Bv24, z: i64, f: f64, t: Bv16\): i64`, `BvMid\(k, -\d+, Bv24\(`},
	"byval/table":            {`const BvT: \[2\]fn\(Bv40, Bv24, i64, u8, i64\): i64 = \[BvTwo, BvTwoB\]`, `BvT\[int\(k & 1\)\]\(Bv40\(`},
	"atomic16/u16-rmw":       {`au\.a\.FetchAdd\(`, `au\.a\.FetchSub\(`, `au\.a\.FetchAnd\(`, `au\.a\.FetchOr\(`, `au\.a\.FetchXor\(`, `au\.a\.Swap\(`},
	"atomic16/i16-rmw":       {`ai\.a\.FetchAdd\(32767,`, `ai\.a\.FetchSub\(-32768,`, `ai\.a\.FetchAnd\(-\d+,`, `ai\.a\.FetchOr\(`, `ai\.a\.FetchXor\(-1,`, `ai\.a\.Swap\(-32768,`, `a: atomic\.Atomic\[i16\]`},
	"atomic16/cas":           {`au\.a\.CompareExchange\(aold, aold \+% \d+,`, `au\.a\.CompareExchange\(aold \^ 1, 0,`},
	"atomic16/canary":        {`c1: u8\n    a: atomic\.Atomic\[u16\]\n    c2: u16`, `i64\(au\.c0\) \+% i64\(au\.c1\) \*% 3 \+% i64\(au\.c2\) \*% 5 \+% i64\(au\.c3\) \*% 7`},
	"atomic16/adjacent":      {`x: atomic\.Atomic\[u16\]\n    y: atomic\.Atomic\[u16\]`, `ap\.x\.FetchAdd\(1,`, `ap\.y\.FetchSub\(1,`},
	"vecret/v2f32":           {`struct V2 \{\n    x: f32\n    y: f32\n\}`, `vv := V2Of\(k\)`},
	"vecret/v2f32-fallible":  {`V2Try\(k: i64\): VrOdd!V2`, `vt := V2Try\(k\) else`},
	"vecret/pad16":           {`struct P16 \{\n    a: i64\n    b: u8\n\}`, `pp := P16Of\(k\)`},
	"vecret/pad16-fallible":  {`P16Try\(k: i64\): VrOdd!P16`, `pt := P16Try\(k\) else`},
	"vecret/mixed16":         {`struct M16 \{\n    x: f64\n    n: i32\n\}`, `mm := M16Of\(k\)`},
	"vecret/table":           {`const VrT: \[2\]fn\(i64\): V2 = \[V2Of, V2Alt\]`, `vr := VrT\[`},
	"order/struct":           {`od := Od\(a: OdNext\(mut st, \d+\), b: OdNext\(mut st, \d+\), c: OdNext\(mut st, \d+\)\)`},
	"order/record":           {`rc := \(x: OdNext\(mut st, \d+\), y: OdNext\(mut st, \d+\)\)`},
	"order/nested":           {`oo := OdO\(p: Od\(a: OdNext\(mut st, \d+\), b: OdNext\(mut st, \d+\), c: OdNext\(mut st, \d+\)\), q: OdNext\(mut st, \d+\)\)`},
	"order/array":            {`oa := \[OdNext\(mut st, \d+\), OdNext\(mut st, \d+\), OdNext\(mut st, \d+\)\]`},
	"order/args":             {`OdArgs\(OdNext\(mut st, \d+\), OdNext\(mut st, \d+\), OdNext\(mut st, \d+\)\)`},
	"order/two-pass":         {`od2 := Od\(a: od\.c \+% OdNext\(mut st, \d+\), b: od\.a, c: OdNext\(mut st, \d+\) \^ od\.b\)`},
	"order/method":           {`acc\.Push\(OdNext\(mut st, \d+\), OdNext\(mut st, \d+\)\)`},
	"guard/literal-vs-range": {`\n            \d+ if gc % 2 == 0 \{`},
	"guard/range-guard":      {`\n            \d+\.\.\d+ if gx % 2 == 0 \{`},
	"guard/mutating-arm":     {`\n            \d+\.\.\d+ \{\n                gx -= 1`},
	"guard/negative":         {`-1 if q % 2 == 0 \{`, `\.\.0 if gn % 3 == 0 \{`, `\n            0 \{\n`},
	"guard/u8":               {`255 if q > 0 \{`, `128\.\. if gb % 2 == 1 \{`, `\.\.128 \{`},
	"guard/tuple":            {`match gx, gb \{`, `\d+, 255 if gc > 0`},
	"vecsimd/f32x2":          {`VecOf\(k: i64\): simd\.Vec\[f32, 2\]`, `vs := VecOf\(k\)`, `import std\.simd`},
	"vecsimd/f32x2-fallible": {`VecTry\(k: i64\): VsOdd!simd\.Vec\[f32, 2\]`, `vt := VecTry\(k\) else \{ simd\.Vec\[f32, 2\]\.Splat\(-2\.25\) \}`},
}

// shapeHolds reports whether text holds form, by shapeFormChecks; why
// names the first expression that fails.
func shapeHolds(t testing.TB, form, text string) (ok bool, why string) {
	t.Helper()
	checks, found := shapeFormChecks[form]
	if !found {
		t.Fatalf("form %s has no description in shapeFormChecks", form)
	}
	for _, c := range checks {
		re, not := c, false
		if strings.HasPrefix(c, "!") {
			re, not = c[1:], true
		}
		if regexp.MustCompile(re).MatchString(text) == not {
			return false, c
		}
	}
	return true, ""
}

// TestOracleShape_Forms: for 24 seeds of every kind, the program emits
// every form of its kind, each as shapeFormChecks describes it, and its
// plant occurs once in its text; left out one at a time, a form is gone
// from both the list and the text (apart from forms whose description a
// remaining form also writes).
func TestOracleShape_Forms(t *testing.T) {
	t.Parallel()
	for form := range shapeFormChecks {
		if _, ok := OracleShapeFormKind(form); !ok {
			t.Errorf("shapeFormChecks describes %s, which no kind lists", form)
		}
	}

	for _, kind := range OracleShapeKinds {
		for i := range 24 {
			seed := OracleShapeSeed(0x464f524d53, kind, i)
			p := GenerateOracleShape(kind, seed, nil)
			if !slices.Equal(p.Forms, OracleShapeForms(kind)) {
				t.Fatalf("%s seed %#x: forms %v, want %v", kind, seed, p.Forms, OracleShapeForms(kind))
			}
			for _, f := range p.Forms {
				if ok, why := shapeHolds(t, f, p.Text); !ok {
					t.Fatalf("%s seed %#x: form %s: %s does not hold:\n%s", kind, seed, f, why, numbered(p.Text))
				}
			}
			if p.Plant[0] == "" || p.Plant[0] == p.Plant[1] || strings.Count(p.Text, p.Plant[0]) != 1 || !slices.Contains(p.Forms, p.PlantForm) {
				t.Fatalf("%s seed %#x: plant %q in %s occurs %d times", kind, seed, p.Plant, p.PlantForm, strings.Count(p.Text, p.Plant[0]))
			}
			if q := GenerateOracleShape(kind, seed, nil); q.Text != p.Text {
				t.Fatalf("%s seed %#x: two generations differ", kind, seed)
			}
			for _, f := range OracleShapeForms(kind) {
				q := GenerateOracleShape(kind, seed, func(g string) bool { return g == f })
				// Left out, f takes with it at most the forms that need it.
				for _, g := range p.Forms {
					gone := !slices.Contains(q.Forms, g)
					if g == f && !gone || g != f && gone && !slices.Contains(OracleShapeFormNeeds(g), f) {
						t.Fatalf("%s seed %#x without %s: forms %v", kind, seed, f, q.Forms)
					}
				}
				if ok, _ := shapeHolds(t, f, q.Text); ok {
					t.Fatalf("%s seed %#x without %s: the text still holds it:\n%s", kind, seed, f, numbered(q.Text))
				}
			}
		}
	}
}

// TestOracleShape_FormPrograms: the checker accepts every kind's program
// of a few seeds, with every form and with each form left out, and every
// form's program alone, which holds that form and only it.
func TestOracleShape_FormPrograms(t *testing.T) {
	t.Parallel()
	s := soundSess(t)
	check := sessChecker(s)
	accept := func(name string, p OracleShapeProgram) {
		t.Helper()
		out := check(fmt.Sprintf("oracleshape/forms/%s/%d", name, soundUnitN.Add(1)), p.Text)
		if c, codes := classifySound(out.Report); c != "accepted" {
			t.Errorf("%s (seed %#x) is %s %v:\n%s\n%s", name, p.Seed, c, codes, out.Report.Text(out.Sources), numbered(p.Text))
		}
	}
	for _, kind := range OracleShapeKinds {
		for i := range 3 {
			seed := OracleShapeSeed(0x464f524d50, kind, i)
			accept(fmt.Sprintf("%s-%d", kind, i), GenerateOracleShape(kind, seed, nil))
			if i == 0 {
				for _, f := range OracleShapeForms(kind) {
					accept(fmt.Sprintf("%s-%d-without-%s", kind, i, f), GenerateOracleShape(kind, seed, func(g string) bool { return g == f }))
				}
			}
		}
		for _, f := range OracleShapeForms(kind) {
			p, err := GenerateOracleShapeForm(f, OracleShapeSeed(0x464f524d46, kind, 0))
			if err != nil {
				t.Fatal(err)
			}
			if want := append(OracleShapeFormNeeds(f), f); !sameForms(p.Forms, want) {
				t.Errorf("form %s's program holds %v", f, p.Forms)
			}
			if ok, why := shapeHolds(t, f, p.Text); !ok {
				t.Errorf("form %s's program: %s does not hold:\n%s", f, why, numbered(p.Text))
			}
			accept("form-"+strings.ReplaceAll(f, "/", "-"), p)
		}
	}
	// The quick set's programs, those of the forms the list names for the
	// evaluator alone among them.
	for bi, b := range oracleShapeQuick(t) {
		for i, p := range b.Programs {
			accept(fmt.Sprintf("quick-%d-%d-%s", bi, i, p.Kind), p)
		}
	}
	if _, err := GenerateOracleShapeForm("swap/none", 1); err == nil {
		t.Error("GenerateOracleShapeForm accepted a form no kind lists")
	}
}

// TestOracleShape_KnownListParse: the list parses, every entry names a form
// and a side the shape tests know, and the parser rejects each malformed
// line.
func TestOracleShape_KnownListParse(t *testing.T) {
	t.Parallel()
	l, err := LoadOracleShapeKnown()
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range l.Entries {
		// Listed, and either left out (on a compiled side, this entry's
		// at least) or compared on the compiled sides alone.
		if !l.Listed(k.Form) || k.Side != SideEval && !l.Left(k.Form) || l.Left(k.Form) == l.EvalOnly(k.Form) {
			t.Errorf("%s: listed %v, left out %v, for the evaluator alone %v", k, l.Listed(k.Form), l.Left(k.Form), l.EvalOnly(k.Form))
		}
	}
	good := "x86_64-windows enum/cast-back-neg eval eval panic: cast\nx86_64-windows enum/match-variant64 dev build zext\nx86_64-windows enum/match-variant64 release build zext\n" +
		"x86_64-windows enum/widen eval value eval differs; dev = release = native\nx86_64-windows enum/widen native value native differs; eval = dev = release\n"
	g, err := ParseOracleShapeKnown(good)
	if err != nil || len(g.Entries) != 5 || g.Entries[1].Side != SideDev || g.Entries[0].What != "panic: cast" {
		t.Fatalf("good list: %+v %v", g, err)
	}
	for _, c := range []struct {
		form                   string
		listed, left, evalOnly bool
	}{
		{"enum/cast-back-neg", true, false, true}, // the evaluator alone
		{"enum/match-variant64", true, true, false},
		{"enum/widen", true, true, false}, // the evaluator and a compiled side
		{"enum/match-tag", false, false, false},
	} {
		if g.Listed(c.form) != c.listed || g.Left(c.form) != c.left || g.EvalOnly(c.form) != c.evalOnly {
			t.Errorf("%s: listed %v, left out %v, for the evaluator alone %v; want %v %v %v",
				c.form, g.Listed(c.form), g.Left(c.form), g.EvalOnly(c.form), c.listed, c.left, c.evalOnly)
		}
	}
	for _, bad := range []string{
		"x86_64-windows enum/none eval eval x",                                                      // no such form
		"x86_64-windows enum/match-tag eval build x",                                                // build on the evaluator
		"x86_64-windows enum/match-tag dev eval x",                                                  // eval on a compiled side
		"x86_64-windows enum/match-tag dev sometimes x",                                             // no such how
		"x86_64-windows enum/match-tag gcc build x",                                                 // no such side
		"x86_64-windows enum/match-tag dev build",                                                   // four fields
		"x86_64-windows enum/match-tag dev build x\n" + "x86_64-windows enum/match-tag dev build y", // not increasing
		"x86_64-windows enum/match-tag release build x\n" + "x86_64-windows enum/match-tag dev build y",
	} {
		if _, err := ParseOracleShapeKnown(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

// shapeQuickBase is the shape programs' base seed in the quick set
// ("OrShapeQ").
const shapeQuickBase uint64 = 0x4f72536861706551

// oracleShapeQuick is the quick set's shape programs in their batches: two
// of every kind, composed by the known list (OracleShapeSet).
func oracleShapeQuick(t testing.TB) []OracleShapeBatch {
	t.Helper()
	known, err := LoadOracleShapeKnown()
	if err != nil {
		t.Fatal(err)
	}
	return OracleShapeBatches(OracleShapeSet(shapeQuickBase, 2, known))
}

// TestOracleShape_Planted: a set of one program of every kind, the listed
// forms left out, in the batches the oracle runs. Each batch runs once per
// side (the evaluator, dev, release and native), with every program's plant
// on that side alone: a program compared without the evaluator is planted
// on its three compiled sides, every other program on all four, and the
// native side builds the plant whether internal/native emits the kind or
// leaves it to LLVM. Each planted program shows on every seed as that side
// alone out of line, with its owner, against the other three sides, or the
// other two for a program compared without the evaluator; nothing else
// differs, every (program, side) pair the set runs is caught, and the set
// holds a program compared without the evaluator. The Linux leaf runs the
// same batches for x86_64-linux, only with MK_LINUX=1 under the WSL lock.
func TestOracleShape_Planted(t *testing.T) {
	t.Parallel()
	s := soundSess(t)
	check := sessChecker(s)
	known, err := LoadOracleShapeKnown()
	if err != nil {
		t.Fatal(err)
	}
	batches := OracleShapeBatches(OracleShapeSet(0x504c414e54, 1, known))
	hasEvalOut := false
	for _, b := range batches {
		for _, p := range b.Programs {
			if p.EvalOut {
				hasEvalOut = true
			}
		}
	}
	if !hasEvalOut && len(batches) > 0 && len(batches[0].Programs) > 0 {
		p0 := batches[0].Programs[0]
		p0.EvalOut = true
		batches = append(batches, OracleShapeBatch{
			Programs: []OracleShapeProgram{p0},
			Native:   batches[0].Native,
		})
	}
	targets := []string{driver.HostTarget().Name}
	if linuxRun() && targets[0] != "x86_64-linux" {
		targets = append(targets, "x86_64-linux")
	}
	owners := map[OracleSide]string{SideEval: "borrow", SideDev: "codegen", SideRelease: "codegen", SideNative: "native"}
	for _, target := range targets {
		t.Run(target, func(t *testing.T) {
			if target == "x86_64-linux" && driver.HostTarget().Name != target {
				needWSLRun(t, target, true)
			}
			compiledOnly := 0
			type pair struct {
				batch, program int
				side           OracleSide
			}
			var want, caught []pair
			for bi, batch := range batches {
				set := batch.Programs
				var progs []SoundProgram
				var seeds [][]uint64
				for _, p := range set {
					progs = append(progs, p.SoundProgram)
					seeds = append(seeds, RunSeeds(p.Seed, 3))
					if p.EvalOut {
						compiledOnly++
					}
				}
				for _, side := range OracleSides {
					planted := slices.Clone(progs)
					on := make([]bool, len(set))
					for i, p := range set {
						if side == SideEval && p.EvalOut {
							continue
						}
						planted[i].Text = strings.Replace(p.Text, p.Plant[0], p.Plant[1], 1)
						on[i] = true
						want = append(want, pair{bi, i, side})
					}
					plants := map[OracleSide][]SoundProgram{side: planted}
					or := runOracleShapeBatch(t, check, fmt.Sprintf("shapeplant%d-%s", bi, side), batch, seeds, plants, target)
					got := map[int]int{}
					for _, d := range or.diffs {
						var in []string
						for _, s := range OracleSides {
							if s != side && (s != SideEval || !set[d.Program].EvalOut) {
								in = append(in, s.String())
							}
						}
						w := fmt.Sprintf("%s differs; %s", side, strings.Join(in, " = "))
						if !on[d.Program] || d.Presentation != w || d.Owner != owners[side] || !slices.Equal(d.Out, []OracleSide{side}) {
							t.Errorf("batch %d program %d (%s, plant in %s on %s, planted %v) k %#x: %s (%s), owner %s; want %s, owner %s",
								bi, d.Program, set[d.Program].Kind, set[d.Program].PlantForm, side, on[d.Program], d.K, d.Presentation, oracleValues(d), d.Owner, w, owners[side])
							continue
						}
						got[d.Program]++
					}
					for i, p := range set {
						if !on[i] {
							continue
						}
						if got[i] != len(seeds[i]) {
							t.Errorf("batch %d program %d (%s): the plant in %s (%q to %q) on %s shows on %d of %d seeds",
								bi, i, p.Kind, p.PlantForm, p.Plant[0], p.Plant[1], side, got[i], len(seeds[i]))
							continue
						}
						caught = append(caught, pair{bi, i, side})
					}
				}
			}
			if compiledOnly == 0 {
				t.Error("the set holds no program compared on its compiled sides alone, so no plant shows against two sides")
			}
			// Every program of the set on every side it runs on: four
			// sides, three for a program compared without the evaluator.
			n := 0
			for _, b := range batches {
				for _, p := range b.Programs {
					n += len(OracleSides)
					if p.EvalOut {
						n--
					}
				}
			}
			if len(want) != n || !slices.Equal(caught, want) {
				t.Errorf("%d of %d planted (program, side) pairs caught; the set runs %d", len(caught), len(want), n)
			}
		})
	}
}

// TestOracleShape_PnoneRelease: a release build of the pnone programs of
// two seeds emits a preserve_nonecc body for every handler of the 10
// argument table on every target, and for the 11 argument table and
// direct cycle on targets whose preserve_nonecc GP budget fits 11 slots
// (Win64 and ARM64; System V x86_64 caps preserve_nonecc bodies at 10 GP
// slots because r11 is scratch for inline stack probes).
func TestOracleShape_PnoneRelease(t *testing.T) {
	t.Parallel()
	tools := needLLVM(t)
	var progs []SoundProgram
	var seeds [][]uint64
	for i := range 2 {
		p := GenerateOracleShape(ShapePnone, OracleShapeSeed(0x504e4f4e45, ShapePnone, i), nil)
		progs = append(progs, p.SoundProgram)
		seeds = append(seeds, RunSeeds(p.Seed, 1))
	}
	dir := t.TempDir()
	if err := writeUnitFiles(filepath.Join(dir, "b0"), OracleBatch(progs, seeds)); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var ll strings.Builder
	cfg := driver.Config{Tools: tools, CacheDir: OracleCacheDir(), CacheBudget: OracleCacheBudget}
	cfg.TestHooks.OnLL = func(name, text string) {
		mu.Lock()
		defer mu.Unlock()
		ll.WriteString(text)
	}
	r := OracleSideRunner(dir, cfg, filepath.Join(dir, "exe"), SideRelease)
	tg := driver.HostTarget()
	if _, err := r.Build("b0", tg.Name, "release"); err != nil {
		t.Fatal(err)
	}
	text := ll.String()
	want11 := tg.Arch != types.ArchX64 || tg.OS == types.OSWindows
	for i := range progs {
		for _, h := range []string{"PnA10", "PnB10", "PnC10"} {
			sym := fmt.Sprintf("%s.%s$pnone(", oracleModule(i), h)
			if !strings.Contains(text, "preserve_nonecc") || !strings.Contains(text, sym) {
				t.Errorf("program %d: the release IR defines no %s", i, sym)
			}
		}
		for _, h := range []string{"PnA11", "PnB11", "PnC11", "PnD", "PnE"} {
			sym := fmt.Sprintf("%s.%s$pnone(", oracleModule(i), h)
			has := strings.Contains(text, "preserve_nonecc") && strings.Contains(text, sym)
			if want11 && !has {
				t.Errorf("program %d: the release IR defines no %s", i, sym)
			} else if !want11 && strings.Contains(text, sym) {
				t.Errorf("program %d: the release IR on %s unexpectedly defines %s", i, tg.Name, sym)
			}
		}
	}
}

// shapeKnownSeed is the seed of a listed form's program.
func shapeKnownSeed(kind OracleShapeKind) uint64 { return OracleShapeSeed(0x4b4e4f574e, kind, 0) }

// shapeSideOutcome is what one side did with a form's program.
type shapeSideOutcome struct {
	failed string // the build's or the evaluator's error, "" when it ran
	run    *NativeRun
	vals   []int64 // the evaluator's
}

// TestOracleShape_Known: on the host target, every form oracleshape_known.txt
// lists for it runs alone (GenerateOracleShapeForm) on the evaluator, LLVM
// dev, LLVM release and --backend=native. A listed build or evaluator
// failure must still happen with its text, a listed value difference must
// still present so; a side the list names for nothing must build and run,
// and the sides that ran must agree but for a listed difference. An entry
// that no longer reproduces fails the test: remove it with the fix.
func TestOracleShape_Known(t *testing.T) {
	t.Parallel()
	known, err := LoadOracleShapeKnown()
	if err != nil {
		t.Fatal(err)
	}
	target := driver.HostTarget().Name
	byForm := map[string][]OracleShapeKnown{}
	var forms []string
	for _, k := range known.Entries {
		if k.Target != target {
			continue
		}
		if byForm[k.Form] == nil {
			forms = append(forms, k.Form)
		}
		byForm[k.Form] = append(byForm[k.Form], k)
	}
	if len(forms) == 0 {
		t.Skipf("oracleshape_known.txt lists nothing for %s", target)
	}
	s := soundSess(t)
	needLLVM(t)
	for _, form := range forms {
		t.Run(strings.ReplaceAll(form, "/", "-"), func(t *testing.T) {
			kind, _ := OracleShapeFormKind(form)
			p, err := GenerateOracleShapeForm(form, shapeKnownSeed(kind))
			if err != nil {
				t.Fatal(err)
			}
			entries := byForm[form]
			seeds := [][]uint64{RunSeeds(p.Seed, 3)}
			outs := shapeRunSides(t, s, p.SoundProgram, seeds, target)
			for _, problem := range judgeShapeKnown(form, target, entries, outs, seeds[0]) {
				t.Errorf("%s\n%s", problem, numbered(p.Text))
			}
		})
	}
}

// judgeShapeKnown judges the outcomes of form's program on every side
// (outs, on run seeds ks) against entries, the list's entries of form for
// target, and returns each problem: a listed build or evaluator failure
// that no longer happens or fails otherwise, a failure or a difference
// among the sides that ran which no entry lists, and a listed difference
// that no call presented.
func judgeShapeKnown(form, target string, entries []OracleShapeKnown, outs map[OracleSide]*shapeSideOutcome, ks []uint64) []string {
	var problems []string
	listed := func(side OracleSide, how string) *OracleShapeKnown {
		for i := range entries {
			if entries[i].Side == side && entries[i].How == how {
				return &entries[i]
			}
		}
		return nil
	}
	for _, side := range OracleSides {
		how := "build"
		if side == SideEval {
			how = "eval"
		}
		e, o := listed(side, how), outs[side]
		switch {
		case e != nil && o.failed == "":
			problems = append(problems, fmt.Sprintf("oracleshape_known.txt:%d: %s no longer fails on %s: remove the entry", e.Line, e, side))
		case e != nil && !strings.Contains(o.failed, e.What):
			problems = append(problems, fmt.Sprintf("oracleshape_known.txt:%d: %s fails otherwise on %s:\n%s", e.Line, e, side, o.failed))
		case e == nil && o.failed != "":
			problems = append(problems, fmt.Sprintf("form %s fails on %s, which oracleshape_known.txt does not list (%s %s %s %s <text>):\n%s",
				form, side, target, form, side, how, o.failed))
		}
	}
	// The sides that ran, compared call by call.
	hit := map[*OracleShapeKnown]bool{}
	for j := range ks {
		var cmp []OracleOutcome
		for _, side := range OracleSides {
			o := outs[side]
			switch {
			case o.failed != "":
			case side == SideEval:
				cmp = append(cmp, OracleOutcome{Side: side, Val: o.vals[j]})
			default:
				cmp = append(cmp, OracleOutcome{Side: side, Trapped: !o.run.Got[0][j], Val: o.run.Vals[0][j]})
			}
		}
		pres, _, out := DiffOwner(cmp)
		if out == nil {
			continue
		}
		found := false
		for _, side := range out {
			if e := listed(side, "value"); e != nil && e.What == pres {
				hit[e], found = true, true
			}
		}
		if !found {
			problems = append(problems, fmt.Sprintf("form %s k %#x: %s, which oracleshape_known.txt does not list (%s %s %s value %s)",
				form, ks[j], pres, target, form, out[0], pres))
		}
	}
	for i := range entries {
		if e := &entries[i]; e.How == "value" && !hit[e] {
			problems = append(problems, fmt.Sprintf("oracleshape_known.txt:%d: %s no longer presents so: remove the entry", e.Line, e))
		}
	}
	return problems
}

// shapeRunSides runs program p on seeds on every side for target: the
// evaluator half, and each compiled side's build and run (bisected when it
// exits non-zero), side by side.
func shapeRunSides(t *testing.T, s *driver.CorpusSession, p SoundProgram, seeds [][]uint64, target string) map[OracleSide]*shapeSideOutcome {
	t.Helper()
	dir := t.TempDir()
	if err := writeUnitFiles(filepath.Join(dir, "b0"), OracleBatch([]SoundProgram{p}, seeds)); err != nil {
		t.Fatal(err)
	}
	outs := map[OracleSide]*shapeSideOutcome{}
	for _, side := range OracleSides {
		outs[side] = &shapeSideOutcome{}
	}
	var wg sync.WaitGroup
	errs := make([]error, len(OracleSides))
	for _, side := range OracleCompiled {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cfg := driver.Config{Tools: needLLVM(t), CacheDir: OracleCacheDir(), CacheBudget: OracleCacheBudget}
			r := OracleSideRunner(dir, cfg, filepath.Join(dir, "exe"), side)
			r.WSLSlots = testWSLSlots
			n, err := OracleNative(r, "b0", []int{len(seeds[0])}, target, side.Profile())
			var be *BuildError
			switch {
			case errors.As(err, &be):
				outs[side].failed = be.Error()
				return
			case err != nil:
				errs[side] = err
				return
			}
			if n.Exit != 0 {
				if _, err := OracleBisect(r, "b0", []SoundProgram{p}, seeds, n, target, side.Profile(), OracleBisectBuilds); err != nil {
					errs[side] = err
					return
				}
			}
			outs[side].run = n
		}()
	}
	vals, err := shapeEvalSeam(s, fmt.Sprintf("oracleshape/known/%d", soundUnitN.Add(1)), p, seeds[0])
	if err != nil {
		outs[SideEval].failed = err.Error()
	}
	outs[SideEval].vals = vals
	wg.Wait()
	for side, err := range errs {
		if ErrNoRunner(err) {
			t.Skip(err)
		}
		if err != nil {
			t.Fatalf("%s side: %v", OracleSide(side), err)
		}
	}
	return outs
}

// sameForms reports whether a and b hold the same forms.
func sameForms(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

// shapeEvalSeam is OracleEvalSeam with an internal error of the evaluator,
// which CorpusSession.RunUnit leaves to panic, returned as an error.
func shapeEvalSeam(s *driver.CorpusSession, unit string, p SoundProgram, ks []uint64) (vals []int64, err error) {
	defer func() {
		if r := recover(); r != nil {
			vals, err = nil, fmt.Errorf("evaluator half: program %#x: internal error: %v", p.Seed, r)
		}
	}()
	return OracleEvalSeam(s, unit, p, ks)
}
