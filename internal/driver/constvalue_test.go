// Why: a const that reads a const whose check failed should report the
// first failure alone, never an internal error, and never stop the rest of
// the module from building.
// What: tests that lower's E0000 on a body that reads a const with no value
// (checker.Body.PoisonReads) is dropped when that const accounts for it
// (accounting), and that an untyped const typed in stage 5 that names an
// early const (a repeat count, a const argument) gets that const's value
// from the evaluator, as typeConsts runs after initEarly. The cache test
// also checks a failed const used as a type argument inside a body.
// How: case tables of small programs, checked and run cold and warm (the
// front cache and the function cache) and across edits; each test is the
// witness of one mechanism.

package driver

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mk/internal/diag"
	"mk/internal/source"
	"mk/internal/types"
)

// d695Run runs root with the cache at cache, and returns the report's
// "path:line:col:code" lines and the exit code (-1 when it did not run).
func d695Run(t *testing.T, root, cache string) ([]string, int) {
	t.Helper()
	s, err := NewSession(Config{Root: root, CacheDir: cache})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	r, code, err := s.Run(nil, RunIO{Stdout: &out, Stderr: &out})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Report.Diags) > 0 {
		return baseLines(r), -1
	}
	return nil, code
}

// TestFailedConstColdWarmEdits: `const A = 1 + true`, `const B = A`,
// Main returning B gives A's E0301 alone, cold and warm; fixing A runs (3,
// warm), and breaking A again gives the E0301 alone (warm), so no poisoned
// body or function result of one build leaks into the next.
func TestFailedConstColdWarmEdits(t *testing.T) {
	t.Parallel()
	needTools(t)
	bad := "const A = 1 + true\nconst B = A\n\nexport Main(sys: &System): int {\n\treturn B\n}\n"
	good := "const A = 1 + 2\nconst B = A\n\nexport Main(sys: &System): int {\n\treturn B\n}\n"
	file := filepath.Join(t.TempDir(), "main.mk")
	cache := t.TempDir()
	want := []string{"main.mk:1:15:E0301"}
	step := func(name, src string, wantLines []string, wantCode int) {
		t.Helper()
		if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		got, code := d695Run(t, file, cache)
		if !slices.Equal(got, wantLines) || code != wantCode {
			t.Errorf("%s: diagnostics %q exit %d, want %q exit %d", name, got, code, wantLines, wantCode)
		}
	}
	step("cold", bad, want, -1)
	step("warm", bad, want, -1)
	step("fixed", good, nil, 3)
	step("broken again", bad, want, -1)
	step("broken again, warm", bad, want, -1)
}

// TestCheckColdWarm: each program's `mk check`, cold then warm, is
// exactly its own diagnostics, with no E0000.
func TestCheckColdWarm(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, src, want, text string }{
		// f14: the rest of the module lowers, so the unrelated E0901 stays.
		{"f14", "const A = 1 + true\n\nDiv(a: int, b: int): int {\n\treturn a / b\n}\n\nconst Z: int = Div(1, 0)\n\nexport Main(sys: &System): int {\n\treturn Z\n}\n",
			"main.mk:1:15:E0301 main.mk:7:7:E0901", ""},
		// c26: F reads A only in a branch lower folds, so F lowers
		// and Z's evaluation reports its E0901.
		{"c26", "const A = 1 + true\n\nF(): int {\n\tif false {\n\t\treturn A\n\t}\n\treturn 1\n}\n\nDiv(a: int, b: int): int {\n\treturn a / b\n}\n\nconst Z: int = Div(F(), 0)\n\nexport Main(sys: &System): int {\n\treturn Z\n}\n",
			"main.mk:1:15:E0301 main.mk:14:7:E0901", ""},
		// f20: a fn literal held in a const reads A; the walk treats Main,
		// which reads the const, as a leaf.
		{"f20", "const A = 1 + true\nconst F = fn(x: int): int { return x + A }\n\nexport Main(sys: &System): int {\n\treturn F(1)\n}\n",
			"main.mk:1:15:E0301", ""},
		// d1: B's count names N, whose evaluation fails (E0901);
		// N's failure accounts for the E0000s on B and Main.
		{"d1", "import std.math\n\nconst J = 1\nconst N = J + 10 / (math.OnesCount64(7) - 3)\nconst B = [7; N]\n\nexport Main(sys: &System): int {\n\treturn B[0] + 10\n}\n",
			"main.mk:4:7:E0901", ""},
		// e18: the early const K's Prepared body reads N, whose evaluation
		// fails; lower's E0000 on K (held in Prepare) and on Main are N's.
		{"e18", "import std.math\n\nconst N = 10 / (math.OnesCount64(7) - 3)\nconst K = [1; N][0]\n\nexport Main(sys: &System): int {\n\tvar a: [K]int = [2; K]\n\treturn a[0]\n}\n",
			"main.mk:3:7:E0901", ""},
		// h1: Main reads A, whose E0301 explains nothing about
		// T's step-4 Poison, so lower's E0000 at the binding t, which is not
		// at A's read, is reported.
		{"h1", "import std.math\n\nconst A = 1 + true\nconst M = math.OnesCount64(7)\nconst N = [1; M][0]\n\ntype T = [N]int\n\nexport Main(sys: &System): int {\n\tvar t: T = [4; N]\n\treturn t[0] + M + A\n}\n",
			"main.mk:3:15:E0301 main.mk:10:6:E0000", "binding t of no type"},
		// r1: A's failure is its own stage-7 E0402, which accounts
		// for the E0000s at B's count and at Main's read of B.
		{"r1", "linear struct L {\n\tx: int\n}\n\nconst A = L(x: 1).x\nconst B = [0; A]\n\nexport Main(sys: &System): int {\n\treturn B[0]\n}\n",
			"main.mk:5:11:E0402", ""},
		// r2: A is early, so its E0402 comes from Prepare.
		{"r2", "linear struct L {\n\tx: int\n}\n\nconst A = L(x: 1).x\n\nexport Main(sys: &System): int {\n\tvar a: [A]int = [0; A]\n\treturn a[0]\n}\n",
			"main.mk:5:11:E0402", ""},
		// The binding a's declared type reads K: lower's E0000 at the
		// binding is that read's (PoisonAt holds the statement).
		{"bind", "import std.math\n\nconst N = 10 / (math.OnesCount64(7) - 3)\nconst K = [1; N][0]\n\nexport Main(sys: &System): int {\n\tvar b := [2, 3]\n\tvar a: [K]int = b\n\treturn a[0]\n}\n",
			"main.mk:3:7:E0901", ""},
		// cy10: Main reads C, a member of A's E0909 cycle.
		{"cy10", "const A: int = B + 1\nconst B: int = C + 1\nconst C: int = A + 1\n\nexport Main(sys: &System): int {\n\tvar x: [C]int = [0; C]\n\treturn x[0]\n}\n",
			"main.mk:1:7:E0909", ""},
		// A typing cycle through an early const's initializer names it.
		{"cycle", "const C = [1; N][0]\nconst N = C\n\nexport Main(sys: &System): int {\n\treturn C\n}\n",
			"main.mk:1:7:E0909", "C -> N -> C"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dir := writeTree(t, map[string]string{"main.mk": c.src})
			cache := t.TempDir()
			for _, run := range []string{"cold", "warm"} {
				r := check(t, Config{Root: filepath.Join(dir, "main.mk"), CacheDir: cache})
				if got := strings.Join(baseLines(r), " "); got != c.want {
					t.Errorf("%s: %q, want %q\n%s", run, got, c.want, r.Report.Text(r.Sources))
				}
				if c.text != "" && !strings.Contains(r.Report.Text(r.Sources), c.text) {
					t.Errorf("%s: report does not say %q\n%s", run, c.text, r.Report.Text(r.Sources))
				}
			}
		})
	}
}

// TestFailedTypeConstArgumentColdWarm checks that a failed type argument
// has no secondary error, even when its dependency loads from cache and
// the body with the failed argument is checked again.
func TestFailedTypeConstArgumentColdWarm(t *testing.T) {
	const fixture = "../../tests/conformance/codes/E0701_failed_type_const_arg"
	const withError = `
WithError() {
    var b: Buf[Bad]
    _ = b
    var n: int = true
    _ = n
}
`
	for _, tc := range []struct {
		name, extra string
		want        []string
	}{
		{"const failure", "", []string{"main.mk:8:7:E0701"}},
		{"independent type error", withError, []string{"main.mk:8:7:E0701", "main.mk:27:18:E0301"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{}
			for _, path := range []string{"pkg.mk", "main.mk", "lib/lib.mk"} {
				raw, err := os.ReadFile(filepath.Join(fixture, path))
				if err != nil {
					t.Fatal(err)
				}
				files[path] = string(raw)
			}
			files["main.mk"] += tc.extra
			cfg := Config{Root: writeTree(t, files), CacheDir: t.TempDir()}
			cold := frontCheck(t, cfg)
			warm := frontCheck(t, cfg)
			if !slices.Contains(cold.Trace.ModulesResolved, "lib") || !slices.Contains(cold.Trace.ModulesResolved, "main") {
				t.Errorf("cold check resolved %q, want lib and main", cold.Trace.ModulesResolved)
			}
			if !slices.Contains(warm.Trace.ModulesFromCache, "lib") || !slices.Contains(warm.Trace.ModulesResolved, "main") {
				t.Errorf("warm check loaded %q and resolved %q, want lib loaded and main resolved", warm.Trace.ModulesFromCache, warm.Trace.ModulesResolved)
			}
			for _, run := range []struct {
				name string
				res  Result
			}{{"cold", cold}, {"warm", warm}} {
				if got := baseLines(run.res); !slices.Equal(got, tc.want) {
					t.Errorf("%s diagnostics = %q, want %q", run.name, got, tc.want)
				}
			}
			if !bytes.Equal(jsonOf(t, cold), jsonOf(t, warm)) {
				t.Error("cold and warm JSON reports differ")
			}
		})
	}
}

func TestFailedTypeConstArgument_InitializerDependency(t *testing.T) {
	const libPath = "../../tests/conformance/codes/E0701_failed_type_const_arg/lib/lib.mk"
	lib, err := os.ReadFile(libPath)
	if err != nil {
		t.Fatal(err)
	}
	const start = `import lib

const Bad: int = lib.Outer(1)
`
	for _, tc := range []struct {
		name, src string
	}{
		{"typed alias in array length", `const N: int = Bad

Use() {
    var b: [N]int
    _ = b
}
`},
		{"forward computed chain in generic body", `const N: int = Count + 1
const Count: int = Bad + 1

struct Buf[const K: int] {
    data: [K]int
}

Use[T: Plain]() {
    var b: Buf[N]
    _ = b
}
`},
		{"reused failure in a selected branch", `const N: int = if lib.Count() == 2 { Bad } else { 3 }

Use() {
    var first: [Bad]int
    _ = first
    var second: [N + 1]int
    _ = second
}
`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := writeTree(t, pkgFiles(map[string]string{
				"main.mk":    start + tc.src,
				"lib/lib.mk": string(lib) + "\nexport Count(): int { return 2 }\n",
			}))
			checkTypeConstArgumentModes(t, root, []string{"main.mk:3:7:E0701"})
		})
	}
}

// TestFailedTypeConstArgument_DependencyColdWarm checks both a reader
// of a local alias chain and a reader of a failed module's const.
func TestFailedTypeConstArgument_DependencyColdWarm(t *testing.T) {
	lib, err := os.ReadFile("../../tests/conformance/codes/E0701_failed_type_const_arg/lib/lib.mk")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, main, libTail, want string
	}{
		{"local chain", `const Bad: int = lib.Outer(1)
const M: int = Bad
const N: int = M
`, "", "main.mk:3:7:E0701"},
		{"imported chain", "const N: int = lib.M\n", `
const Bad: int = Outer(1)
export const M: int = Bad
`, "lib.mk:19:7:E0701"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := writeTree(t, pkgFiles(map[string]string{
				"lib/lib.mk": string(lib) + tc.libTail,
				"main.mk": "import lib\n\n" + tc.main + `
Use() {
    var b: [N]int
    _ = b
}
`,
			}))
			cfg := Config{Root: root, Jobs: 2, CacheDir: t.TempDir()}
			cold, warm := frontCheck(t, cfg), frontCheck(t, cfg)
			for _, run := range []struct {
				name string
				res  Result
			}{{"cold", cold}, {"warm", warm}} {
				if got := baseLines(run.res); !slices.Equal(got, []string{tc.want}) {
					t.Errorf("%s diagnostics = %q, want %q", run.name, got, tc.want)
				}
			}
			if !slices.Contains(cold.Trace.ModulesResolved, "lib") || !slices.Contains(warm.Trace.ModulesFromCache, "lib") ||
				!slices.Contains(warm.Trace.ModulesResolved, "main") {
				t.Errorf("want cold lib miss and warm lib hit with main rechecked; cold resolved %q, warm loaded %q and resolved %q",
					cold.Trace.ModulesResolved, warm.Trace.ModulesFromCache, warm.Trace.ModulesResolved)
			}
			if !bytes.Equal(jsonOf(t, cold), jsonOf(t, warm)) {
				t.Error("cold and warm JSON reports differ")
			}
		})
	}
}

func TestFailedTypeConstArgument_TransitiveDependencyColdWarm(t *testing.T) {
	const leaf = `// Why: this const fails in the borrow pass.
// What: Bad is an int with a conflicting mutable borrow.
// How: both references must stay live for the addition.
/// Holds the result.
export const Bad: int = if true {
    var n := 1
    a := mut n
    b := mut n
    *a + *b
} else {
    0
}
`
	const middle = `import leaf

/// Forwards the leaf value.
export const M: int = leaf.Bad
`
	for _, tc := range []struct {
		name, main, bridge string
	}{
		{"array length", `// Why: the root needs a const from a transitive import.
// What: Use names the value as an array length.
// How: N reads the intermediate module's const.
import middle

const N: int = middle.M

Use() {
    var b: [N]int
    _ = b
}
`, ""},
		{"computed argument in generic body", `import bridge

const N: int = bridge.Count + 1

struct Buf[const K: int] {
    data: [K]int
}

Use[T: Plain]() {
    var b: Buf[N]
    _ = b
}
`, `import middle

/// Computes a count using the forwarded value.
export const Count: int = middle.M + 1
`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := pkgFiles(map[string]string{
				"leaf/leaf.mk":     leaf,
				"middle/middle.mk": middle,
				"main.mk":          tc.main,
			})
			modules := []string{"leaf", "middle", "main"}
			if tc.bridge != "" {
				files["bridge/bridge.mk"] = tc.bridge
				modules = append(modules, "bridge")
			}
			cfg := Config{Root: writeTree(t, files), Jobs: 2, CacheDir: t.TempDir()}
			noCache := cfg
			noCache.NoCache = true
			uncached := frontCheck(t, noCache)
			cold := frontCheck(t, cfg)
			warm := frontCheck(t, cfg)
			for _, run := range []struct {
				name string
				res  Result
			}{{"no cache", uncached}, {"cold", cold}, {"warm", warm}} {
				if got := lines(run.res); !slices.Equal(got, []string{"leaf/leaf.mk:8:5:E0501"}) {
					t.Errorf("%s diagnostics = %q, want only leaf/leaf.mk:8:5:E0501\n%s",
						run.name, got, run.res.Report.Text(run.res.Sources))
				}
			}
			if !bytes.Equal(jsonOf(t, uncached), jsonOf(t, cold)) || !bytes.Equal(jsonOf(t, cold), jsonOf(t, warm)) {
				t.Error("uncached, cold and warm JSON reports differ")
			}
			for _, m := range modules {
				if !slices.Contains(cold.Trace.ModulesResolved, m) {
					t.Errorf("cold check did not resolve %s", m)
				}
				if m == "leaf" {
					if !slices.Contains(warm.Trace.ModulesFromCache, m) {
						t.Error("warm check did not reuse the diagnostic owner's cache entry")
					}
				} else if !slices.Contains(warm.Trace.ModulesResolved, m) {
					t.Errorf("warm check did not resolve %s", m)
				}
			}
		})
	}
}

func TestFailedTypeConstArgument_ImportedOwners(t *testing.T) {
	const bad = `export const Bad: int = if true {
    var n := 1
    a := mut n
    b := mut n
    *a + *b
} else {
    0
}
`
	const leafDead = bad + `
export F(): int {
    if false {
        var b: [Bad]int = [0; 2]
        return b.Len()
    }
    return 2
}
`
	const helper = `export Helper(): int {
    var n := 1
    a := mut n
    b := mut n
    return *a + *b
}

export const Bad: int = Helper()
`
	const privHelper = `Helper(): int {
    var n := 1
    a := mut n
    b := mut n
    return *a + *b
}

export F(): int {
    return Helper()
}
`
	const genLive = bad + `
export G[T: Plain](): int {
    var b: [Bad]int
    return b.Len()
}
`
	const genHelper = `export Helper[T: Plain](): int {
    var n := 1
    a := mut n
    b := mut n
    return *a + *b
}
`
	const leafG = bad + `
export G(): int {
    return Bad
}
`
	const leafH = `export H(): int {
    var n := 1
    a := mut n
    b := mut n
    return *a + *b
}
`
	const dead = `
Use(): int {
    if false {
        var b: [N]int = [0; 2]
        return b.Len()
    }
    return 3
}
`
	const live = `
Use(): int {
    var b: [N]int = [0; 2]
    return b.Len()
}
`
	const buf = `struct Buf[const K: int] {
    data: [K]int
}

`
	const declField = `struct Box {
    data: [N]int
}

Use(): int {
    var b: Box
    _ = b
    return 3
}
`
	const declParam = `Take(b: [N]int): int {
    return b.Len()
}

Use(): int {
    return 3
}
`
	const declRet = `Give(): [N]int {
    var b: [N]int
    return b
}

Use(): int {
    return Give().Len()
}
`
	const declAlias = `type A = [N]int

Use(): int {
    var b: A
    return b.Len()
}
`
	const declGlobal = `var Gl: [N]int = [0; N]

Use(): int {
    return 3
}
`
	for _, tc := range []struct {
		name, leaf, mid, main string
		leafHit, mainHit      bool
	}{
		{"fd live", leafDead, "", "const N: int = leaf.F()\n" + live, false, true},
		{"fd dead", leafDead, "", "const N: int = leaf.F()\n" + dead, false, true},
		{"fn dead", helper, "", "const N: int = leaf.Bad\n" + dead, true, true},
		{"fn live", helper, "", "const N: int = leaf.Bad\n" + live, true, false},
		{"imported length", bad, "", strings.ReplaceAll(live, "[N]", "[leaf.Bad]"), true, false},
		{"imported computed length", bad, "", strings.ReplaceAll(live, "[N]", "[leaf.Bad + 1]"), true, false},
		{"imported generic argument", bad, "", buf + "Use[T: Plain]() {\n    var b: Buf[leaf.Bad]\n    _ = b\n}\n", true, false},
		{"imported repeat", bad, "", "Use(): int {\n    b := [0; leaf.Bad]\n    return b.Len()\n}\n", true, false},
		{"imported field length", bad, "", "struct Box {\n    data: [leaf.Bad]int\n}\n\nUse(b: Box): int {\n    return 3\n}\n", true, false},
		{"fo-direct-live", helper, "", "const N: int = leaf.Helper()\n" + live, true, false},
		{"fo-direct-dead", helper, "", "const N: int = leaf.Helper()\n" + dead, true, true},
		{"fo-priv-live", privHelper, "", "const N: int = leaf.F()\n" + live, true, false},
		{"fo-chain-live", helper, "", "const M: int = leaf.Helper()\nconst N: int = M + 1\n" + live, true, false},
		{"midconst-live", helper, "import leaf\n\nexport const M: int = leaf.Helper()\n", strings.ReplaceAll(live, "[N]", "[mid.M]"), true, false},
		{"gen-live-live", genLive, "", "const N: int = leaf.G[int]()\n" + live, false, false},
		{"genfo-2lvl-live", genHelper, "import leaf\n\nexport G[T: Plain](): int {\n    return leaf.Helper[T]()\n}\n", "const N: int = mid.G[int]()\n" + live, true, false},
		{"imported call length", helper, "", strings.ReplaceAll(live, "[N]", "[leaf.Helper()]"), true, false},
		{"decl field via leaf.G", leafG, "", "const N: int = leaf.G()\n\n" + declField, true, false},
		{"decl param via leaf.G", leafG, "", "const N: int = leaf.G()\n\n" + declParam, true, false},
		{"decl ret via leaf.G", leafG, "", "const N: int = leaf.G()\n\n" + declRet, true, false},
		{"decl alias via leaf.G", leafG, "", "const N: int = leaf.G()\n\n" + declAlias, true, false},
		{"decl field via leaf.H", leafH, "", "const N: int = leaf.H()\n\n" + declField, true, false},
		{"decl param via leaf.H", leafH, "", "const N: int = leaf.H()\n\n" + declParam, true, false},
		{"decl ret via leaf.H", leafH, "", "const N: int = leaf.H()\n\n" + declRet, true, false},
		{"decl alias via leaf.H", leafH, "", "const N: int = leaf.H()\n\n" + declAlias, true, false},
		{"decl global via leaf.H", leafH, "", "const N: int = leaf.H()\n\n" + declGlobal, true, false},
		{"decl field via direct leaf.H", leafH, "", strings.ReplaceAll(declField, "[N]", "[leaf.H()]"), true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{
				"leaf/leaf.mk": tc.leaf,
			}
			imp := "import leaf\n\n"
			if tc.mid != "" {
				files["mid/mid.mk"] = tc.mid
				imp = "import mid\n\n"
			}
			files["main.mk"] = imp + tc.main
			root := writeTree(t, pkgFiles(files))
			cfg := Config{Root: root, CacheDir: t.TempDir(), Jobs: 2}
			cold, warm := frontCheck(t, cfg), frontCheck(t, cfg)
			for _, run := range []struct {
				name string
				res  Result
			}{{"cold", cold}, {"warm", warm}} {
				if got := lines(run.res); !slices.Equal(got, []string{"leaf/leaf.mk:4:5:E0501"}) {
					t.Errorf("%s diagnostics = %q, want only leaf/leaf.mk:4:5:E0501\n%s", run.name, got, run.res.Report.Text(run.res.Sources))
				}
			}
			if !bytes.Equal(jsonOf(t, cold), jsonOf(t, warm)) {
				t.Error("cold and warm JSON reports differ")
			}
			if tc.leafHit && (!slices.Contains(cold.Trace.ModulesResolved, "leaf") || !slices.Contains(warm.Trace.ModulesFromCache, "leaf")) {
				t.Errorf("want cold leaf miss and warm leaf hit; cold resolved %q, warm loaded %q (not stored: %q)",
					cold.Trace.ModulesResolved, warm.Trace.ModulesFromCache, cold.Trace.NotStored)
			}
			if tc.mainHit && (!slices.Contains(cold.Trace.ModulesResolved, "main") || !slices.Contains(warm.Trace.ModulesFromCache, "main")) {
				t.Errorf("want cold main miss and warm main hit; cold resolved %q, warm loaded %q (not stored: %q)",
					cold.Trace.ModulesResolved, warm.Trace.ModulesFromCache, cold.Trace.NotStored)
			}
		})
	}
}

func TestTypeConstArgument_NestedAlias(t *testing.T) {
	const start = `import lib

const N: int = lib.Count()

type Buf[const K: int] = [K]int

struct Wrap[T: Plain] {
    data: T
}

`
	for _, tc := range []struct {
		name, src string
	}{
		{"dead branch", `Use() {
    if false {
        var b: Wrap[Buf[N]]
        _ = b
    }
}
`},
		{"live branch", `Use(): int {
    var b: Wrap[Buf[N]] = Wrap(data: [4, 5])
    return b.data.Len()
}
`},
		{"nested alias in generic body", `Use[T: Plain]() {
    var b: Wrap[Wrap[Buf[N]]] = Wrap(data: Wrap(data: [4, 5]))
    _ = b
}
`},
		{"qualified alias in generic body", `Use[T: Plain]() {
    var b: Wrap[Wrap[lib.Buf[N]]] = Wrap(data: Wrap(data: [4, 5]))
    _ = b
}
`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := writeTree(t, pkgFiles(map[string]string{
				"main.mk":    start + tc.src,
				"lib/lib.mk": "export Count(): int { return 2 }\n\nexport type Buf[const K: int] = [K]int\n",
			}))
			checkTypeConstArgumentModes(t, root, nil)
		})
	}
}

func checkTypeConstArgumentModes(t *testing.T, root string, want []string) {
	t.Helper()
	for _, mode := range []struct {
		name    string
		backend BackendMode
		profile types.Profile
	}{
		{"llvm dev", BackendLLVM, types.Dev},
		{"llvm release", BackendLLVM, types.Release},
		{"native dev", BackendNative, types.Dev},
	} {
		t.Run(mode.name, func(t *testing.T) {
			r := frontCheck(t, Config{Root: root, CacheDir: t.TempDir(), Jobs: 2, Backend: mode.backend, Profile: mode.profile})
			if got := baseLines(r); !slices.Equal(got, want) {
				t.Errorf("diagnostics = %q, want %q\n%s", got, want, r.Report.Text(r.Sources))
			}
		})
	}
}

// TestRunsColdWarm: programs whose consts are typed through early
// consts run, cold then warm, with the result each program is written to
// give.
func TestRunsColdWarm(t *testing.T) {
	t.Parallel()
	needTools(t)
	cases := []struct {
		name, src string
		code      int
	}{
		// t03d: B's count is an imported call's value (initEarly before
		// typeConsts).
		{"t03d", "import std.math\n\nconst N = math.OnesCount64(7)\nconst B = [7; N]\n\nexport Main(sys: &System): int {\n\treturn B[2] + N\n}\n", 10},
		// e06: N's initializer reads J, declared after it: J is typed on
		// demand in N's early check and Prepared before N is evaluated.
		{"e06", "import std.math\n\nconst B = [7; N]\nconst N = J + math.OnesCount64(7)\nconst J = 1\n\nexport Main(sys: &System): int {\n\treturn B[2] + N\n}\n", 11},
		// c02: K is first typed for T in step 4, before the early
		// set exists, and typed again (untypeProvisional).
		{"c02", "import std.math\n\nconst B = [7; N]\nconst N = 1 + math.OnesCount64(7)\nconst K = B[0]\n\ntype T = [K]int\n\nexport Main(sys: &System): int {\n\treturn N\n}\n", 4},
		// c25: K's initializer reads B in a branch lower folds.
		{"c25", "import std.math\n\nconst Debug = false\nconst B = [7; N]\nconst N = 1 + math.OnesCount64(7)\nconst K: int = [if Debug { B[0] } else { 3 }][0]\n\nexport Main(sys: &System): int {\n\tvar a: [K]int = [2; K]\n\treturn a[0] + K + 10\n}\n", 15},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			file := filepath.Join(writeTree(t, map[string]string{"main.mk": c.src}), "main.mk")
			cache := t.TempDir()
			for _, run := range []string{"cold", "warm"} {
				if got, code := d695Run(t, file, cache); got != nil || code != c.code {
					t.Errorf("%s: diagnostics %q exit %d, want exit %d", run, got, code, c.code)
				}
			}
		})
	}
}

// d695Pkg is a package with an untyped const whose repeat count names an
// early const holding an imported function's value.
func d695Pkg(n string) map[string]string {
	return pkgFiles(map[string]string{
		"src/lib/lib.mk":   "export Three(): int {\n\treturn " + n + "\n}\n",
		"src/main/main.mk": "import src.lib\n\nconst N = lib.Three()\nconst B = [7; N]\n\nexport Main(sys: &System): int {\n\treturn B[1] + N\n}\n",
	})
}

// TestEarlyConstCountColdWarm: d695Pkg runs (7 + 3), cold and warm; after
// lib.Three is edited to return 4, the warm run equals a cold run of the
// edited tree (7 + 4): B's type, which reads lib's value, is not stale.
func TestEarlyConstCountColdWarm(t *testing.T) {
	t.Parallel()
	needTools(t)
	files := d695Pkg("3")
	files["pkg.mk"] = manifest(map[string]string{"bins": `[pkg.Bin(name: "p01", root: "src/main", link_script: "", cpu: "", subsystem: "console")]`})
	dir := writeTree(t, files)
	cache := t.TempDir()
	for _, run := range []string{"cold", "warm"} {
		if got, code := d695Run(t, dir, cache); got != nil || code != 10 {
			t.Errorf("%s: diagnostics %q exit %d, want exit 10", run, got, code)
		}
	}
	edited := d695Pkg("4")
	if err := os.WriteFile(filepath.Join(dir, "src", "lib", "lib.mk"), []byte(edited["src/lib/lib.mk"]), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, code := d695Run(t, dir, cache); got != nil || code != 11 {
		t.Errorf("warm after the edit: diagnostics %q exit %d, want exit 11", got, code)
	}
	edited["pkg.mk"] = files["pkg.mk"]
	if got, code := d695Run(t, writeTree(t, edited), t.TempDir()); got != nil || code != 11 {
		t.Errorf("cold of the edited tree: diagnostics %q exit %d, want exit 11", got, code)
	}
}

// TestTestCommandColdWarm: `mk test` over a package with an early
// const's count in a module with a test) passes cold and warm; with a
// failed untyped const read by the test, it reports the E0301 alone.
func TestTestCommandColdWarm(t *testing.T) {
	t.Parallel()
	needTools(t)
	lib := "import std.math\n\nconst N = math.OnesCount64(7)\nconst B = [7; N]\n\nexport Get(): int {\n\treturn N\n}\n\ntest \"get\" {\n\tAssert(Get() == 3)\n}\n"
	files := pkgFiles(map[string]string{
		"src/lib/lib.mk":   lib,
		"src/main/main.mk": "import src.lib\n\nexport Main(sys: &System): int {\n\treturn lib.Get()\n}\n",
	})
	files["pkg.mk"] = manifest(map[string]string{"bins": `[pkg.Bin(name: "p03", root: "src/main", link_script: "", cpu: "", subsystem: "console")]`})
	dir := writeTree(t, files)
	cache := t.TempDir()
	for _, run := range []string{"cold", "warm"} {
		rep := mkTest(t, Config{Root: dir, CacheDir: cache}, TestOptions{})
		if got := results(rep); got != "src.lib get pass" {
			t.Errorf("%s: %q, want src.lib get pass", run, got)
		}
	}
	bad := filepath.Join(t.TempDir(), "main.mk")
	src := "const A = 1 + true\n\ntest \"t\" {\n\tAssert(A == 2)\n}\n\nexport Main(sys: &System): int {\n\treturn 0\n}\n"
	if err := os.WriteFile(bad, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	cache = t.TempDir()
	for _, run := range []string{"cold", "warm"} {
		s, err := NewSession(Config{Root: bad, CacheDir: cache})
		if err != nil {
			t.Fatal(err)
		}
		r, rep, err := s.Test(TestOptions{})
		if err != nil || rep != nil {
			t.Fatalf("%s: mk test: %v report %v", run, err, rep)
		}
		if got := baseLines(r); !slices.Equal(got, []string{"main.mk:1:15:E0301"}) {
			t.Errorf("%s: %q, want the E0301 alone\n%s", run, got, r.Report.Text(r.Sources))
		}
	}
}

// baseLines is lines with each path cut to its last element: a file root's
// diagnostics name its absolute path.
func baseLines(r Result) []string {
	out := lines(r)
	for i, l := range out {
		out[i] = l[strings.LastIndex(l, "/")+1:]
	}
	return out
}

// TestAccounting checks that a held E0000 requires an owning diagnostic.
// An actual failed eval read can lead to a diagnostic in another module.
// A read that leaves lowering unblocked, a missing diagnosis at the end
// of a chain, or a cycle with no diagnostic does not account for it.
func TestAccounting(t *testing.T) {
	t.Parallel()
	const (
		a types.ItemID = iota + 1 // E0301 in its own unit
		b                         // evaluation stopped at a diagnosed imported const
		c                         // no diagnostic anywhere
		d                         // evaluation stopped at c, despite a read of a
		e                         // evaluation failed
		x                         // cycle with y
		y
		z // reported nothing, but another unit did
	)
	units := []types.ItemID{a, b, c, d, e, x, y, z}
	held := diag.New(diag.E0000, source.Span{}, "")
	res := []unitResult{
		{diags: []*diag.Diagnostic{diag.New(diag.E0301, source.Span{}, "")}},
		{},
		{},
		{held: held, poisonReads: []types.ItemID{a}},
		{},
		{held: held, poisonReads: []types.ItemID{y}},
		{held: held, poisonReads: []types.ItemID{x}},
		{poisonReads: []types.ItemID{a}},
	}
	acct := newAccounting(units, nil, nil, res, map[types.ItemID]bool{e: true}, nil)
	const reportedImport = types.ItemID(98)
	deps := map[types.ItemID]types.ItemID{b: reportedImport, d: c}
	acct.evalCause = func(id types.ItemID) types.ItemID { return deps[id] }
	acct.imported = func(id types.ItemID) bool { return id == reportedImport }
	for _, tc := range []struct {
		reads []types.ItemID
		want  bool
	}{
		{[]types.ItemID{a}, true},
		{[]types.ItemID{b}, true},
		{[]types.ItemID{e}, true},
		{[]types.ItemID{a, e}, true},
		{[]types.ItemID{c}, false},
		{[]types.ItemID{d}, false},
		{[]types.ItemID{a, c}, false},
		{[]types.ItemID{x}, false},
		{[]types.ItemID{z}, false},
		{[]types.ItemID{99}, false},
		{nil, false},
	} {
		if got := acct.covers(tc.reads); got != tc.want {
			t.Errorf("covers(%v) = %v, want %v", tc.reads, got, tc.want)
		}
	}
}

// TestUnaccountedHeldReported: a const left with no type and no
// diagnostic anywhere (a check gap, simulated by TestHooks.UntypeConst)
// does not account for lower's E0000 at a read of it, so that E0000 is
// reported: the build never ends with a body unlowered in silence.
func TestUnaccountedHeldReported(t *testing.T) {
	t.Parallel()
	src := "const A = 2\n\nexport Main(sys: &System): int {\n\tvar a: [A]int = [0; A]\n\treturn a[0] + A\n}\n"
	file := filepath.Join(writeTree(t, map[string]string{"main.mk": src}), "main.mk")
	r := check(t, Config{Root: file, NoCache: true, TestHooks: TestHooks{UntypeConst: "main.A"}})
	if got := strings.Join(baseLines(r), " "); got != "main.mk:5:16:E0000" {
		t.Errorf("%q, want lower's E0000 at the read of A\n%s", got, r.Report.Text(r.Sources))
	}
}
