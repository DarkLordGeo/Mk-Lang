// Why: a generic whose body writes a type parameter as an error (`if E is
// E | A`) has no instance for a type that is no set. A compile-time
// evaluation can reach such an instance where no check reads the generic's
// body: through another generic, through a generic of another module, or
// in a generator's run. The build must report E0701 there, never an
// internal error.
// What: TestSetParamArgumentEval (consts, a global, a reader const, a
// helper, a const value parameter, a struct field written W[T] in the
// body, an array length and const generic arguments, a requires predicate,
// gen lines), TestSetParamArgumentEvalFacts (the message, facts and trace
// of one, and check's rendering against eval's at a gen line),
// TestSetParamArgumentEvalWarm (cache-backed edit cycles of the generic's
// body and of the struct fields that name the parameter in a set, for
// consts and a gen line) and TestSetParamArgumentCheckWarm (the field
// edits that invalidate a written type argument's check) and
// TestSetParamArgumentNarrowingWarm (field reads during generic narrowing).
// How: one package per case on disk, checked by Session.Check; each case
// pins every diagnostic as path:line:col:code.

package driver

import (
	"slices"
	"strings"
	"testing"

	"mk/internal/diag"
	"mk/internal/types"
)

// setEvalLib is module src.lib: V's body alone writes E as an error, and
// Outer, Add and OuterW reach V or UseW from their bodies.
const setEvalLib = `export error A

export struct W[E] {
    f: fn(): E!int
}

export V[E: Plain](x: E): int {
    if E is E | A {
        return 1
    }
    return 0
}

export Outer[T: Plain](x: T): int {
    return V(x) + 10
}

export Add[T: Plain](const k: int, x: T): int {
    return V(x) + k
}

export UseW[T: Plain](x: T): int {
    w: ?W[T] = none
    _ = w
    return 0
}

export OuterW[T: Plain](x: T): int {
    return UseW(x) + 1
}
`

// setEvalHelper is an exported non-generic function that reaches V[int].
const setEvalHelper = "\nexport Helper(): int {\n    return Outer(1)\n}\n"

const setEvalMain = `
export Main(sys: &System): WriteError!void {
    try sys.Print("x\n", ())
}
`

// setEvalCheck checks a package of src/lib/lib.mk (setEvalLib then libMore)
// and src/main.mk (main then a Main).
func setEvalCheck(t *testing.T, libMore, main string) Result {
	t.Helper()
	return check(t, Config{Root: writeTree(t, pkgFiles(map[string]string{
		"src/lib/lib.mk": setEvalLib + libMore,
		"src/main.mk":    main + setEvalMain,
	}))})
}

func TestSetParamArgumentEval(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, lib, main string
		want            []string
	}{
		{"imported direct", "", "import src.lib\n\nconst N: int = lib.V(1)\n",
			[]string{"src/main.mk:3:7:E0701"}},
		{"imported nested", "", "import src.lib\n\nconst N: int = lib.Outer(1)\n",
			[]string{"src/main.mk:3:7:E0701"}},
		{"global", "", "import src.lib\n\nvar G: int = lib.Outer(1)\n",
			[]string{"src/main.mk:3:5:E0701"}},
		{"reader const", "", "import src.lib\n\nconst N: int = lib.Outer(1)\nconst M: int = N + 1\n",
			[]string{"src/main.mk:3:7:E0701"}},
		// The instance walk also reaches Helper's call; N's evaluation is
		// refused at N.
		{"non-generic helper", "", "import src.lib\n\nHelper(): int {\n    return lib.Outer(1)\n}\n\nconst N: int = Helper()\n",
			[]string{"src/main.mk:4:12:E0701", "src/main.mk:7:7:E0701"}},
		{"const value parameter", "", "import src.lib\n\nconst N: int = lib.Add(3, 1)\n",
			[]string{"src/main.mk:3:7:E0701"}},
		{"field in the body", "", "import src.lib\n\nconst N: int = lib.UseW(1)\n",
			[]string{"src/main.mk:3:7:E0701"}},
		{"field in a nested body", "", "import src.lib\n\nconst N: int = lib.OuterW(1)\n",
			[]string{"src/main.mk:3:7:E0701"}},
		// A declaration's type folds N's initializer in stage 5, a call
		// of a non-generic function (a generic one is E0705 there), and
		// that call's evaluation is refused at it. The library's own call
		// is the instance walk's.
		{"array length", setEvalHelper, "import src.lib\n\nconst N: int = lib.Helper()\n\nstruct S {\n    a: [N]u8\n}\n",
			[]string{"src/lib/lib.mk:33:12:E0701", "src/main.mk:3:7:E0701", "src/main.mk:3:16:E0701"}},
		{"const generic argument", setEvalHelper, "import src.lib\n\nconst N: int = lib.Helper()\n\nstruct Buf[const K: int] {\n    a: [K]u8\n}\n\nstruct S {\n    b: Buf[N]\n}\n",
			[]string{"src/lib/lib.mk:33:12:E0701", "src/main.mk:3:16:E0701"}},
		{"const argument", "", "import src.lib\n\nconst N: int = lib.Outer(1)\n\nWidth(const w: int): int {\n    return w\n}\n\nexport F(): int {\n    return Width(N)\n}\n",
			[]string{"src/main.mk:3:7:E0701"}},
		{"requires predicate", "\nPred(k: int): bool {\n    return Outer(k) > 0\n}\n\nexport Lane(const k: int): int\n    requires Pred(k)\n{\n    return k\n}\n",
			"import src.lib\n\nexport F(): int {\n    return lib.Lane(3)\n}\n",
			[]string{"src/lib/lib.mk:33:12:E0701", "src/main.mk:4:12:E0701"}},
		{"generator body", "\nexport Gen1(g: mut Gen, t: Type) {\n    n := Outer(1)\n    _ = n\n}\n",
			"import src.lib\n\nstruct P {\n    x: int\n}\n\ngen lib.Gen1(P)\n",
			[]string{"src/lib/lib.mk:33:10:E0701", "src/main.mk:7:1:E0701"}},
		{"gen const argument", "\nexport const NC: int = Outer(1)\n\nexport Gen2(g: mut Gen, t: Type, n: int) {\n}\n",
			"import src.lib\n\nstruct P {\n    x: int\n}\n\ngen lib.Gen2(P, lib.NC)\n",
			[]string{"src/lib/lib.mk:32:14:E0701"}},
		{"gen fuel", "\nexport const NC: int = Outer(1)\n\nexport Gen2(g: mut Gen, t: Type) {\n}\n",
			"import src.lib\n\nstruct P {\n    x: int\n}\n\ngen lib.Gen2(P) fuel lib.NC\n",
			[]string{"src/lib/lib.mk:32:14:E0701"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			expectLines(t, setEvalCheck(t, c.lib, c.main), c.want...)
		})
	}
}

// TestSetParamArgumentEvalFacts: a same-module const that reaches the
// instance through another generic gets E0701 at its name, naming the
// instance and the type, with the evaluation's trace innermost first.
func TestSetParamArgumentEvalFacts(t *testing.T) {
	t.Parallel()
	r := checkText(t, `error A

V[E: Plain](x: E): int {
    if E is E | A {
        return 1
    }
    return 0
}

Outer[T: Plain](x: T): int {
    return V(x) + 10
}

const N: int = Outer(1)

export Main(sys: &System): WriteError!void {
    try sys.Print("{N}\n", (N))
}
`)
	if got := lines(r); len(got) != 1 || !strings.HasSuffix(got[0], ":14:7:E0701") {
		t.Fatalf("want one E0701 at 14:7, got %q:\n%s", got, r.Report.Text(r.Sources))
	}
	d := r.Report.Diags[0].Diag
	if d.Message != "main.V[int] puts `int` where its body has an error set" ||
		fact(d, "type") != "int" || fact(d, "instance") != "main.V[int]" {
		t.Errorf("message %q type %q instance %q", d.Message, fact(d, "type"), fact(d, "instance"))
	}
	tr, _ := d.FactValue("trace")
	var names []string
	for _, f := range tr.List {
		names = append(names, f.List[0].Str)
	}
	if !slices.Equal(names, []string{"V", "Outer", "N"}) {
		t.Errorf("trace %q, want [V Outer N]", names)
	}
	if len(d.Alternatives) != 1 || d.Alternatives[0] != "give the parameter an error set" {
		t.Errorf("alternatives %q", d.Alternatives)
	}
	// A gen line's refusal is rendered by eval.Render, a const's by check:
	// the two give the same message, facts and alternative.
	g := setEvalCheck(t, "\nexport Gen1(g: mut Gen, t: Type) {\n    n := Outer(1)\n    _ = n\n}\n",
		"import src.lib\n\nstruct P {\n    x: int\n}\n\ngen lib.Gen1(P)\n")
	var gd *diag.Diagnostic
	for _, e := range g.Report.Diags {
		if e.Diag.Code == diag.E0701 && strings.HasPrefix(diag.Location(g.Sources, e.Diag.At), "src/main.mk:") {
			gd = e.Diag
		}
	}
	if gd == nil {
		t.Fatalf("no E0701 at the gen line:\n%s", g.Report.Text(g.Sources))
	}
	keys := func(d *diag.Diagnostic) []string {
		var ks []string
		for _, f := range d.Facts {
			ks = append(ks, f.Key)
		}
		return ks
	}
	if gd.Message != "src.lib.V[int] puts `int` where its body has an error set" || !slices.Equal(keys(gd), keys(d)) ||
		!slices.Equal(gd.Alternatives, d.Alternatives) {
		t.Errorf("gen line: %q facts %q alternatives %q; const: facts %q alternatives %q",
			gd.Message, keys(gd), gd.Alternatives, keys(d), d.Alternatives)
	}
}

// setEvalNested is In, whose field writes E as an error, reached by UseIn
// only through W2's field.
const setEvalNested = `
export struct In[E] {
    h: fn(): E!int
}

export struct W2[E] {
    i: In[E]
}

export UseIn[T: Plain](x: T): int {
    w: ?W2[T] = none
    _ = w
    return 0
}
`

// setEvalPrivate is PW, a struct lib does not export whose field names E
// in no set, reached by UsePW, and Unused, a body no evaluation enters.
const setEvalPrivate = `
struct PW[E] {
    f: fn(): ?E
}

export UsePW[T: Plain](x: T): int {
    w: ?PW[T] = none
    _ = w
    return 0
}

Unused(): int {
    return 1
}
`

// TestSetParamArgumentEvalHits: the fields reads of an evaluation's
// instance are answered from the cache. With N's instance judged by W's
// field (refused or built) or by the field of PW, which lib does not
// export, a check with no edit and one after an edit of Unused's body
// serve src/main.mk from the cache, with the cold result.
func TestSetParamArgumentEvalHits(t *testing.T) {
	t.Parallel()
	noSetField := strings.Replace(setEvalLib, "    f: fn(): E!int\n", "    f: fn(): ?E\n", 1)
	for _, c := range []struct {
		name, lib, main string
		want            []string
	}{
		{"exported refused", setEvalLib + setEvalPrivate, "const N: int = lib.UseW(1)\n", []string{"src/main.mk:3:7:E0701"}},
		{"exported built", noSetField + setEvalPrivate, "const N: int = lib.UseW(1)\n", nil},
		{"private built", setEvalLib + setEvalPrivate, "const N: int = lib.UsePW(1)\n", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			cache := t.TempDir()
			dir := writeTree(t, pkgFiles(map[string]string{
				"src/lib/lib.mk": c.lib,
				"src/main.mk":    "import src.lib\n\n" + c.main + setEvalMain,
			}))
			for i, lib := range []string{c.lib, c.lib, strings.Replace(c.lib, "    return 1\n}\n", "    return 2\n}\n", 1)} {
				writeFileAt(t, dir, "src/lib/lib.mk", lib)
				r := check(t, Config{Root: dir, CacheDir: cache})
				if got := lines(r); !slices.Equal(got, c.want) {
					t.Fatalf("step %d: got %q, want %q:\n%s", i, got, c.want, r.Report.Text(r.Sources))
				}
				if i > 0 && !slices.Contains(r.Trace.ModulesFromCache, "src") {
					t.Fatalf("step %d: modules from cache %q, not stored %q, want src (src/main.mk) served", i, r.Trace.ModulesFromCache, r.Trace.NotStored)
				}
			}
		})
	}
}

// setEvalGen is a generator whose body reaches UseW[int].
const setEvalGen = "\nexport Gen1(g: mut Gen, t: Type) {\n    n := UseW(1)\n    _ = n\n}\n"

// setEvalFieldsLoop reaches Make through the hidden generic parameter of
// the fields loop, whose substitution gives W a concrete argument.
const setEvalFieldsLoop = `
/// Returns an empty W.
export Make[T: Plain](x: T): ?W[T] {
    return none
}

/// A record with one field for UseLoop to visit.
export struct P {
    export a: int
}

/// Checks that each of x's fields can be passed to Make.
export UseLoop[T: Fields[Plain] + Plain](x: T): int {
    for name, value in fields(&x) {
        r := Make(*value)
        _ = r
        _ = name
    }
    return 0
}
`

// TestSetParamArgumentEvalWarm: with one cache, an edit that drops the set
// makes the refused evaluation clean, and an edit that puts it back gives
// E0701 again, from a cached E0701 and from a cached clean result: an edit
// of the generic's body, of the field of the struct its body names, of the
// field of a struct that struct's field names, of the field a generator's
// run reaches, and of the field of a struct lib does not export. Each step
// is also checked with no cache, and the two agree.
func TestSetParamArgumentEvalWarm(t *testing.T) {
	t.Parallel()
	noSet := strings.Replace(setEvalLib, "    if E is E | A {\n        return 1\n    }\n", "", 1)
	noSetField := strings.Replace(setEvalLib, "    f: fn(): E!int\n", "    f: fn(): ?E\n", 1)
	nested := setEvalLib + setEvalNested
	noSetNested := setEvalLib + strings.Replace(setEvalNested, "    h: fn(): E!int\n", "    h: fn(): ?E\n", 1)
	privSet := strings.Replace(setEvalPrivate, "    f: fn(): ?E\n", "    f: fn(): E!int\n", 1)
	atN := []string{"src/main.mk:3:7:E0701"}
	genMain := "struct P {\n    x: int\n}\n\ngen lib.Gen1(P)\n"
	atGen := []string{"src/lib/lib.mk:33:10:E0701", "src/main.mk:7:1:E0701"}
	type step struct {
		lib string // src/lib/lib.mk
		set bool   // the lib gives the instance's parameter an error set: want the case's E0701s
	}
	for _, c := range []struct {
		name, main string // main: src/main.mk after its import
		want       []string
		steps      []step
	}{
		{"generic body", "const N: int = lib.Outer(1)\n", atN, []step{{setEvalLib, true}, {noSet, false}, {setEvalLib, true}}},
		{"field", "const N: int = lib.UseW(1)\n", atN, []step{{setEvalLib, true}, {noSetField, false}, {setEvalLib, true}}},
		{"field from clean", "const N: int = lib.UseW(1)\n", atN, []step{{noSetField, false}, {setEvalLib, true}}},
		{"nested field", "const N: int = lib.UseIn(1)\n", atN, []step{{nested, true}, {noSetNested, false}, {nested, true}}},
		{"nested field from clean", "const N: int = lib.UseIn(1)\n", atN, []step{{noSetNested, false}, {nested, true}}},
		{"generator field", genMain, atGen, []step{{setEvalLib + setEvalGen, true}, {noSetField + setEvalGen, false}, {setEvalLib + setEvalGen, true}}},
		{"generator field from clean", genMain, atGen, []step{{noSetField + setEvalGen, false}, {setEvalLib + setEvalGen, true}}},
		{"private field", "const N: int = lib.UsePW(1)\n", atN, []step{{setEvalLib + privSet, true}, {setEvalLib + setEvalPrivate, false}, {setEvalLib + privSet, true}}},
		{"fields loop", "const N: int = lib.UseLoop(lib.P(a: 1))\n", atN, []step{{setEvalLib + setEvalFieldsLoop, true}, {noSetField + setEvalFieldsLoop, false}}},
		{"fields loop from clean", "const N: int = lib.UseLoop(lib.P(a: 1))\n", atN, []step{{noSetField + setEvalFieldsLoop, false}, {setEvalLib + setEvalFieldsLoop, true}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			cache := t.TempDir()
			dir := writeTree(t, pkgFiles(map[string]string{
				"src/lib/lib.mk": c.steps[0].lib,
				"src/main.mk":    "import src.lib\n\n" + c.main + setEvalMain,
			}))
			for i, s := range c.steps {
				var want []string
				if s.set {
					want = c.want
				}
				writeFileAt(t, dir, "src/lib/lib.mk", s.lib)
				for _, cfg := range []Config{{Root: dir, CacheDir: cache}, {Root: dir, NoCache: true}} {
					r := check(t, cfg)
					if got := lines(r); !slices.Equal(got, want) {
						t.Fatalf("step %d (no cache %v): got %q, want %q:\n%s", i, cfg.NoCache, got, want, r.Report.Text(r.Sources))
					}
				}
			}
		})
	}
}

// TestSetParamArgumentCheckWarm compares warm and cold checks when a
// private field starts or stops naming an error set. A declaration-only
// use has no borrow pass to record reads of the type's fields.
func TestSetParamArgumentCheckWarm(t *testing.T) {
	t.Parallel()
	const structLib = `/// Holds a callback parameterized by E.
export struct W[E] {
    f: fn(): E!int
}
`
	const nestedLib = `enum Payload[E] {
    Empty
    Callback(f: fn(): E!int)
}

/// Holds a callback that can return a payload.
export struct W[E] {
    f: fn(): ?Payload[E]
}
`
	const unrelated = `
struct Other {
    unused: int
}
`
	const body = `Helper(): int {
    w: ?lib.W[int] = none
    _ = w
    return 0
}
`
	const declaration = "type Value = ?lib.W[int]\n"
	const sibling = "\nSibling(): int {\n    return 1\n}\n"
	for _, c := range []struct {
		name, lib, main, want string
		functionCache         bool
	}{
		{"body", structLib, body, "src/main.mk:4:9:E0701", false},
		{"declaration", structLib, declaration, "src/main.mk:3:15:E0701", false},
		{"nested enum", nestedLib, declaration, "src/main.mk:3:15:E0701", false},
		{"function cache", structLib, body, "src/main.mk:4:9:E0701", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, d := range []struct {
				name     string
				startSet bool
			}{
				{"remove set", true},
				{"add set", false},
			} {
				t.Run(d.name, func(t *testing.T) {
					t.Parallel()
					cache := t.TempDir()
					main := "import src.lib\n\n" + c.main + setEvalMain + sibling
					withSet := c.lib + unrelated
					withoutSet := strings.Replace(withSet, "fn(): E!int", "fn(): ?E", 1)
					before, after := withSet, withoutSet
					if !d.startSet {
						before, after = after, before
					}
					dir := writeTree(t, pkgFiles(map[string]string{
						"src/lib/lib.mk": before,
						"src/main.mk":    main,
					}))
					for i, lib := range []string{
						before,
						strings.Replace(before, "    unused: int", "    spare: int", 1),
						strings.Replace(after, "    unused: int", "    spare: int", 1),
					} {
						writeFileAt(t, dir, "src/lib/lib.mk", lib)
						if i == 2 && c.functionCache {
							writeFileAt(t, dir, "src/main.mk", strings.Replace(main, "    return 1\n", "    return 2\n", 1))
						}
						set := d.startSet != (i == 2)
						var want []string
						if set {
							want = []string{c.want}
						}
						cold := check(t, Config{Root: dir, NoCache: true, Jobs: 2})
						if got := lines(cold); !slices.Equal(got, want) {
							t.Fatalf("step %d: cold %q, want %q:\n%s", i, got, want, cold.Report.Text(cold.Sources))
						}
						warm := check(t, Config{Root: dir, CacheDir: cache, Jobs: 2})
						if got := lines(warm); !slices.Equal(got, want) {
							t.Errorf("step %d: warm %q, cold %q (modules from cache %q)", i, got, want, warm.Trace.ModulesFromCache)
						}
						var hits int
						for _, m := range warm.Trace.ModulesFromCache {
							if m == "src" {
								hits++
							}
						}
						wantHits := 0
						// An error in a declaration prevents the module
						// from being stored. A body error can be cached.
						if i == 1 && (!set || c.main == body) {
							wantHits = 1
						}
						if hits != wantHits {
							t.Errorf("step %d: importer cache hits %d, want %d", i, hits, wantHits)
						}
						if i == 2 && c.functionCache && !slices.Contains(warm.Trace.ItemsChecked, types.ItemKey("src", "Helper")) {
							t.Errorf("step %d: did not recheck src.Helper (items from cache %v)", i, warm.Trace.ItemsFromCache)
						}
					}
				})
			}
		})
	}
}

// TestSetParamArgumentNarrowingWarm checks that an imported private field
// can change whether the branch narrows, and whether E0701 lands on the
// narrowing or on a type argument inside the branch.
func TestSetParamArgumentNarrowingWarm(t *testing.T) {
	t.Parallel()
	const lib = `/// Holds a callback parameterized by E.
export struct W[E] {
    f: fn(): E!int
}

struct Other {
    unused: int
}
`
	const badArgument = `struct Bad[T] {
    f: fn(): T!int
}

F[E](w: &lib.W[E]): int {
    if E is int {
        bad: ?Bad[E] = none
        _ = bad
    }
    return 0
}
`
	const plainBranch = `F[E](w: &lib.W[E]): int {
    if E is int {
        return 1
    }
    return 0
}
`
	const chained = `F[T, E](): int {
    if T is &lib.W[E] {
        if E is int {
            return 1
        }
    }
    return 0
}
`
	const sibling = "\nSibling(): int {\n    return 1\n}\n"
	const atArgument = "src/main.mk:9:15:E0701"
	const atNarrowing = "src/main.mk:8:10:E0701"
	const atPlain = "src/main.mk:4:10:E0701"
	const atChained = "src/main.mk:5:14:E0701"
	for _, c := range []struct {
		name, main, before, after string
		startSet, functionCache   bool
	}{
		{"moves to narrowing", badArgument, atArgument, atNarrowing, false, false},
		{"moves to argument", badArgument, atNarrowing, atArgument, true, false},
		{"appears", plainBranch, "", atPlain, false, false},
		{"clears", plainBranch, atPlain, "", true, false},
		{"chained narrowing", chained, "", atChained, false, false},
		{"function cache", badArgument, atArgument, atNarrowing, false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			cache := t.TempDir()
			main := "import src.lib\n\n" + c.main + setEvalMain
			before, after := strings.Replace(lib, "fn(): E!int", "fn(): ?E", 1), lib
			if c.startSet {
				before, after = after, before
			}
			dir := writeTree(t, pkgFiles(map[string]string{
				"src/lib/lib.mk": before,
				"src/main.mk":    main + sibling,
			}))
			for i, s := range []struct{ lib, diagnostic string }{
				{before, c.before},
				{strings.Replace(before, "unused: int", "spare: int", 1), c.before},
				{strings.Replace(after, "unused: int", "spare: int", 1), c.after},
			} {
				writeFileAt(t, dir, "src/lib/lib.mk", s.lib)
				if i == 2 && c.functionCache {
					writeFileAt(t, dir, "src/main.mk", main+strings.Replace(sibling, "return 1", "return 2", 1))
				}
				var want []string
				if s.diagnostic != "" {
					want = []string{s.diagnostic}
				}
				cold := check(t, Config{Root: dir, NoCache: true, Jobs: 2})
				if got := lines(cold); !slices.Equal(got, want) {
					t.Fatalf("step %d: cold %q, want %q:\n%s", i, got, want, cold.Report.Text(cold.Sources))
				}
				warm := check(t, Config{Root: dir, CacheDir: cache, Jobs: 2})
				if got := lines(warm); !slices.Equal(got, want) {
					t.Errorf("step %d: warm %q, cold %q (modules from cache %q)", i, got, want, warm.Trace.ModulesFromCache)
				}
				if hit := slices.Contains(warm.Trace.ModulesFromCache, "src"); hit != (i == 1) {
					t.Errorf("step %d: importer cache hit %v, want %v", i, hit, i == 1)
				}
				if i == 2 && c.functionCache && !slices.Contains(warm.Trace.ItemsChecked, types.ItemKey("src", "F")) {
					t.Errorf("step %d: did not recheck src.F (items from cache %v)", i, warm.Trace.ItemsFromCache)
				}
			}
		})
	}
}
