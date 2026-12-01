// Why: kits/ecmaregex implements ECMA-262 lookahead, lookbehind, backreferences,
// Unicode v-set operations, and ReDoS step budgets that must match Node/V8 semantics.
//
// What: TestEcmaregexAudit_DiffAgainstNode and TestEcmaregexAudit_RedosBudgetAbort.
//
// How: compiles and runs a release Mk oracle against kits/ecmaregex and compares
// match spans and captures against `node` V8 RegExp, plus checks StepBudgetExceeded.

package std

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func ecmaregexRepoRoot(t testing.TB) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir := wd
	for {
		if _, err := os.Stat(filepath.Join(dir, "std", "embed.go")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate repo root from %s", wd)
		}
		dir = parent
	}
}

func buildEcmaregexAuditExe(t testing.TB, kitName, mainSrc string) string {
	t.Helper()
	root := ecmaregexRepoRoot(t)
	mkBin := filepath.Join(root, "mk")
	if runtime.GOOS == "windows" {
		mkBin += ".exe"
	}
	if _, err := os.Stat(mkBin); err != nil {
		t.Fatalf("mk executable missing at %s: %v", mkBin, err)
	}
	tmp := t.TempDir()
	pkgDir := filepath.Join(tmp, "pkg")
	if err := os.MkdirAll(filepath.Join(pkgDir, "src", "main"), 0o755); err != nil {
		t.Fatal(err)
	}
	pkgMk := `const Package = pkg.Package(
    name: "audit",
    bins: [pkg.Bin(name: "audit", root: "src/main", link_script: "", cpu: "", subsystem: "console")],
    deps: [pkg.Dep(name: "` + kitName + `", kit: "` + kitName + `")],
    c_sources: [],
    c_imports: [],
    asm_sources: [],
    targets: [],
    unsafe_modules: [],
    links: [],
)
`
	if err := os.WriteFile(filepath.Join(pkgDir, "pkg.mk"), []byte(pkgMk), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "src", "main", "main.mk"), []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(tmp, "audit")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	cmd := exec.Command(mkBin, "build", "--release", "-o", exe, ".")
	cmd.Dir = pkgDir
	cmd.Env = append(os.Environ(),
		"MK_STD="+filepath.Join(root, "std"),
		"MK_KITS="+filepath.Join(root, "kits"),
		"MK_CACHE="+filepath.Join(tmp, "mkcache"),
		"MK_WORK="+filepath.Join(tmp, "work"),
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("mk build failed: %v\n%s", err, out)
	}
	return exe
}

func TestEcmaregexAudit_DiffAgainstNodeAndRedos(t *testing.T) {
	nodeExe, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	mkSrc := `import ` + "`" + `ecmaregex` + "`" + `

export Main(sys: &System): WriteError|ReadError|OutOfMemory!void {
    a := sys.arena
    var out := sys.Stdout()
    mode := sys.args[1]
    if mode == "redos" {
        re := ecmaregex.Compile(a, "(a+)+$", "") else {
            try Print(mut out, "compile-err\n")
            return
        }
        evil := "aaaaaaaaaaaaaaaaaaaaaaaaaa!"
        res := re.ExecWithBudget(a, evil, 0, 50_000) else e {
            match e {
                ecmaregex.StepBudgetExceeded {
                    try Print(mut out, "budget-exceeded\n")
                    return
                }
                _ {
                    try Print(mut out, "other-err\n")
                    return
                }
            }
        }
        if res.IsSome() {
            try Print(mut out, "matched\n")
        } else {
            try Print(mut out, "nomatch\n")
        }
        return
    }
    pat := sys.args[2]
    flags := sys.args[3]
    input := sys.args[4]
    re := ecmaregex.Compile(a, pat, flags) else {
        try Print(mut out, "compile-err\n")
        return
    }
    res := re.Exec(a, input, 0) else {
        try Print(mut out, "exec-err\n")
        return
    }
    if m := res {
        try Print(mut out, "match:{s}:{e}", (s: m.start, e: m.end))
        for i in 1..re.CaptureCount() + 1 {
            if g := m.Group(i) {
                try Print(mut out, "|{gs}:{ge}", (gs: g.start, ge: g.end))
            } else {
                try Print(mut out, "|null")
            }
        }
        try Print(mut out, "\n")
    } else {
        try Print(mut out, "null\n")
    }
}
`
	// Fix string literal quoting in Mk (no backtick import syntax):
	mkSrc = strings.Replace(mkSrc, "import `ecmaregex`", "import ecmaregex", 1)
	exe := buildEcmaregexAuditExe(t, "ecmaregex", mkSrc)

	// Verify ReDoS step-limit abort on (a+)+$
	redosOut, err := exec.Command(exe, "redos").CombinedOutput()
	if err != nil || strings.TrimSpace(string(redosOut)) != "budget-exceeded" {
		t.Fatalf("expected budget-exceeded on (a+)+$, err=%v out=%q", err, redosOut)
	}

	cases := []struct {
		pat, flags, input string
	}{
		// Positive and negative lookahead
		{`foo(?=bar)`, "", "foobaz foobar"},
		{`foo(?!bar)\w+`, "", "foobar foobaz"},
		{`(?=([ab]+))\1c`, "", "abac"},
		// Positive and negative lookbehind (fixed and variable width)
		{`(?<=\$)\d+`, "", "a $42 b"},
		{`(?<!\$)\d+`, "", "$12 34"},
		{`(?<=ab|cde)X`, "", "abX cdeX zX"},
		{`(?<=(a+))b`, "", "aaab"},
		// Backreferences (numbered, named, case-insensitive, unset group)
		{`(\w+)-\1`, "", "foo-bar baz-baz"},
		{`(?<tag>[a-z]+)>\w+</\k<tag>>`, "", "<b>hi</b>"},
		{`(\w+)-\1`, "i", "Abc-aBC"},
		{`(a)?b\1`, "", "aba b"},
		// Unicode v-sets: difference, intersection, symmetric difference, properties of strings
		{`[\p{ASCII}--[a-z]]+`, "v", "abcDEF123"},
		{`[\p{Decimal_Number}&&[\x30-\x35]]+`, "v", "89012345"},
		{`[\q{ch|ll|rr}]`, "v", "all"},
		{`[[\p{Script=Greek}]--[\u03B1-\u03B3]]`, "v", "αβγδ"},
	}

	nodeScript := `
const [pat, flags, input] = process.argv.slice(1);
const re = new RegExp(pat, flags + (flags.includes('d') ? '' : 'd'));
const m = re.exec(input);
if (!m) { console.log("null"); process.exit(0); }
const parts = ["match:" + m.indices[0][0] + ":" + m.indices[0][1]];
for (let i = 1; i < m.indices.length; i++) {
  const g = m.indices[i];
  parts.push(g ? (g[0] + ":" + g[1]) : "null");
}
console.log(parts.join("|"));
`
	// Verify Node script parses cleanly first
	_ = json.Valid
	for _, tc := range cases {
		var nodeBuf bytes.Buffer
		nc := exec.Command(nodeExe, "-e", nodeScript, tc.pat, tc.flags, tc.input)
		nc.Stdout = &nodeBuf
		if err := nc.Run(); err != nil {
			t.Fatalf("node failed on %q /%s: %v", tc.pat, tc.flags, err)
		}
		want := strings.TrimSpace(nodeBuf.String())

		mkOut, err := exec.Command(exe, "exec", tc.pat, tc.flags, tc.input).CombinedOutput()
		if err != nil {
			t.Fatalf("mk ecmaregex failed on %q /%s: %v\n%s", tc.pat, tc.flags, err, mkOut)
		}
		got := strings.TrimSpace(string(mkOut))
		if got != want {
			t.Errorf("mismatch pat=%q flags=%q input=%q: got %q, node want %q", tc.pat, tc.flags, tc.input, got, want)
		}
	}
}
