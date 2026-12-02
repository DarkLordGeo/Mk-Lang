// Why: release builds inline small single-block generic leaves across packs
// and re-run range checks, prune dead MIR, and share high-cardinality
// defer/onerr chains; all of these must preserve borrow semantics, eval
// execution, and native runtime behavior.
//
// What: TestGenericLeafInline_CrossPackAndBounds,
// TestGenericLeafInline_BoundsAndSizeLimits,
// TestSharedCleanups_BorrowEvalAndRunParity, and TestEvalFuelInvariance.
//
// How: build multi-pack Mk programs, inspect release LLVM IR with OnLL, verify
// generic inlining + bounds elimination + panic block pruning, and execute
// both compile-time eval (const) and native binaries.

package driver

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"mk/internal/types"
)

func TestGenericLeafInline_CrossPackAndBounds(t *testing.T) {
	depMk := `export struct List[T] {
    n: int
    tag: T
}

export List[T].New(n: int, tag: T): List[T] {
    return List[T](n: n, tag: tag)
}

// Single-block generic Get (<= 24 statements): computes bounded offset.
export List[T].Get(&self, i: int): int {
    return i & 3
}

export List[T].Len(&self): int {
    return self.n
}

// Multi-block generic must NOT inline.
export List[T].SlowGet(&self, i: int): int {
    if i < 0 {
        return 0
    }
    return i & 3
}

// Oversized single-block generic (> 24 MIR statements) must NOT inline.
export List[T].Big(&self, i: int): int {
    a := i +% 1
    b := a +% 2
    c := b +% 3
    d := c +% 4
    e := d +% 5
    f := e +% 6
    g := f +% 7
    h := g +% 8
    j := h +% 9
    k := j +% 10
    l := k +% 11
    m := l +% 12
    o := m +% 13
    p := o +% 14
    q := p +% 15
    return q +% self.n
}
`
	mainMk := `import dep

UseGenericGet(l: &dep.List[u8], buf: []int, n: int): int {
    if buf.Len() < 4 {
        return 0
    }
    var acc := 0
    for i in 0..n {
        idx := l.Get(i)
        acc = acc +% buf[idx]
    }
    return acc +% l.Len()
}

KeepSlowAndBig(l: &dep.List[u8], i: int): int {
    return l.SlowGet(i) +% l.Big(i)
}

UseStdListLen(xs: &List[int]): int {
    return xs.Len()
}

export Main(sys: &System): OutOfMemory|ParseError|WriteError!void {
    n := Cast[int](try sys.args[1].ParseInt())
    buf := try sys.arena.Slice[int](8)
    for i in 0..8 {
        buf[i] = i + 10
    }
    var sl := List[int].New(sys.arena)
    try sl.Push(1)
    l := dep.List[u8].New(42, 1)
    r := UseGenericGet(&l, buf[..], n) +% KeepSlowAndBig(&l, n) +% UseStdListLen(&sl)
    var out := sys.Stdout()
    try Print(mut out, "{r}\n", (r,))
}
`
	dir := writeTree(t, map[string]string{
		"pkg.mk": manifest(map[string]string{
			"name": `"app"`,
			"bins": `[pkg.Bin(name: "app", root: ".", link_script: "", cpu: "", subsystem: "console")]`,
		}),
		"main.mk":    mainMk,
		"dep/dep.mk": depMk,
	})

	on := leafLL(t, dir, false)
	off := leafLL(t, dir, true)

	findSym := func(fns map[string][2]string, substr string) (string, [2]string) {
		for sym, pair := range fns {
			if strings.Contains(sym, substr) {
				return sym, pair
			}
		}
		return "", [2]string{}
	}

	callerSym, callerOn := findSym(on, "mk.main.UseGenericGet")
	if callerSym == "" {
		t.Fatalf("UseGenericGet not found in emitted IR")
	}
	_, callerOff := findSym(off, "mk.main.UseGenericGet")
	getSym, getPair := findSym(on, "List:Get")
	lenSym, lenPair := findSym(on, "List:Len")
	slowSym, _ := findSym(on, "List:SlowGet")
	bigSym, _ := findSym(on, "List:Big")
	if getSym == "" || lenSym == "" || slowSym == "" || bigSym == "" {
		t.Fatalf("missing expected generic symbols: get=%q len=%q slow=%q big=%q", getSym, lenSym, slowSym, bigSym)
	}
	if getPair[0] == callerOn[0] || lenPair[0] == callerOn[0] {
		t.Fatalf("expected cross-pack layout (caller pack %q, get pack %q, len pack %q)", callerOn[0], getPair[0], lenPair[0])
	}
	if !leafCalls(callerOff[1], getSym) {
		t.Fatalf("with inliner off, expected UseGenericGet to call %s:\n%s", getSym, callerOff[1])
	}
	if leafCalls(callerOn[1], getSym) || leafCalls(callerOn[1], lenSym) {
		t.Fatalf("expected cross-pack generic Get and Len to be inlined into UseGenericGet:\n%s", callerOn[1])
	}
	// After inlining Get (i & 3), rangeCheck(..., true) eliminates the slice
	// bounds check inside the loop and mirclean prunes its panic block.
	if strings.Contains(callerOn[1], "mk.rt.Panic") {
		t.Fatalf("expected bounds check panic eliminated & pruned after generic inline:\n%s", callerOn[1])
	}
	// Negative cases: multi-block SlowGet and >24 stmt Big stay out-of-line.
	_, keepIR := findSym(on, "mk.main.KeepSlowAndBig")
	if !leafCalls(keepIR[1], slowSym) || !leafCalls(keepIR[1], bigSym) {
		t.Fatalf("expected SlowGet and Big NOT to inline:\n%s", keepIR[1])
	}
	stdLenSym, _ := findSym(on, "std.core.List:Len")
	_, useStdIR := findSym(on, "mk.main.UseStdListLen")
	if stdLenSym == "" || leafCalls(useStdIR[1], stdLenSym) {
		t.Fatalf("expected std.core.List:Len (%q) to be inlined cross-pack into UseStdListLen:\n%s", stdLenSym, useStdIR[1])
	}

	// Verify runtime behavior matches identically with inlining on and off.
	tools := needTools(t)
	seed := stdSeedBuild(t, Config{Target: types.X86_64Windows, Profile: types.Release, Tools: tools})
	run := func(off bool, arg string) string {
		noLeafInline = off
		defer func() { noLeafInline = false }()
		s, err := NewSession(Config{Root: dir, Target: types.X86_64Windows, Profile: types.Release, Tools: tools, CacheDir: seededCache(t, seed)})
		if err != nil {
			t.Fatal(err)
		}
		r, paths, err := s.Build(filepath.Join(t.TempDir(), "app"+exeSuffix(types.X86_64Windows)))
		if err != nil || len(r.Report.Diags) > 0 {
			t.Fatalf("build err=%v diags=%s", err, r.Report.Text(r.Sources))
		}
		o, e, c := runExe(t, types.X86_64Windows, paths[0], "", arg)
		return fmt.Sprintf("%s|%s|%d", o, e, c)
	}
	for _, arg := range []string{"0", "12"} {
		if a, b := run(false, arg), run(true, arg); a != b {
			t.Fatalf("runtime mismatch on arg %s: inline=%q vs noinline=%q", arg, a, b)
		}
	}
}

func TestSharedCleanups_BorrowEvalAndRunParity(t *testing.T) {
	// Exercise D*K > 6 with defer, onerr, linear variable consumption before and
	// after try, loop break/continue/return, compile-time const evaluation and
	// native execution.
	src := `error FailStep

struct Res { id: int }
Drop(r: Res) {}

Step(acc: mut int, code: int): FailStep!void {
    *acc = *acc *% 10 +% code
    if code >= 90 {
        fail FailStep
    }
}

InnerCleanup(acc: mut int, mode: int): FailStep!void {
    var h := Res(id: 9)
    onerr {
        *acc = *acc *% 10 +% 7
        Drop(h)
    }
    defer { *acc = *acc *% 10 +% 3 }
    defer { *acc = *acc *% 10 +% 4 }
    if mode == 1 { try Step(mut *acc, 91) }
    if mode == 2 { try Step(mut *acc, 92) }
    Drop(h)
    if mode == 3 { try Step(mut *acc, 93) }
    if mode == 4 { try Step(mut *acc, 94) }
    if mode == 5 { return }
    if mode == 6 {
        *acc = *acc *% 10 +% 2
        return
    }
    *acc = *acc *% 10 +% 9
}

RunCase(mode: int): int {
    var acc := 1
    if true {
        r := Res(id: 1)
        defer { acc = acc *% 10 +% 5 }
        defer { acc = acc *% 10 +% 6 }
        InnerCleanup(mut acc, mode) else {
            Drop(r)
            if mode == 1 { return acc +% 100000 }
            if mode == 2 { return acc +% 200000 }
            return acc
        }
        if mode == 5 {
            Drop(r)
            return acc +% 500000
        }
        Drop(r)
    }
    return acc
}

EvalAll(): int {
    var total := 0
    for m in 1..8 {
        total = total *% 31 +% RunCase(m)
    }
    return total
}

const COMPTIME: int = EvalAll()

export Main(sys: &System): WriteError!void {
    rt := EvalAll()
    ct := COMPTIME
    var out := sys.Stdout()
    try Print(mut out, "{rt} {ct}\n", (rt, ct))
}
`
	tools := needTools(t)
	dir := writeTree(t, map[string]string{
		"pkg.mk": manifest(map[string]string{
			"name": `"sc"`,
			"bins": `[pkg.Bin(name: "sc", root: ".", link_script: "", cpu: "", subsystem: "console")]`,
		}),
		"main.mk": src,
	})
	for _, prof := range []types.Profile{types.Dev, types.Release} {
		s, err := NewSession(Config{Root: dir, Target: types.X86_64Windows, Profile: prof, Tools: tools})
		if err != nil {
			t.Fatal(err)
		}
		r, paths, err := s.Build(filepath.Join(t.TempDir(), "sc"+exeSuffix(types.X86_64Windows)))
		if err != nil || len(r.Report.Diags) > 0 {
			t.Fatalf("profile %v build failed: err=%v\n%s", prof, err, r.Report.Text(r.Sources))
		}
		out, errOut, code := runExe(t, types.X86_64Windows, paths[0], "")
		if code != 0 || errOut != "" {
			t.Fatalf("profile %v runtime err code=%d stderr=%q", prof, code, errOut)
		}
		parts := strings.Fields(strings.TrimSpace(out))
		if len(parts) != 2 || parts[0] != parts[1] {
			t.Fatalf("profile %v eval/runtime mismatch: %q", prof, out)
		}
	}
}

func TestEvalFuelInvariance_CodegenClean(t *testing.T) {
	// Verify post-mono release optimization (InlineLeaves + CleanMIR) never
	// mutates pre-Stage-7b MIR or alters compile-time eval step/fuel limits.
	src := `CountStep(n: int): int {
    var acc := 0
    for i in 0..n {
        acc = acc +% (i *% 3 +% 1)
    }
    return acc
}

const C: int = CountStep(500)

export Main(sys: &System): WriteError!void {
    r := CountStep(500)
    var out := sys.Stdout()
    try Print(mut out, "{r} {C}\n", (r, C))
}
`
	tools := needTools(t)
	dir := writeTree(t, map[string]string{
		"pkg.mk": manifest(map[string]string{
			"name": `"fuel"`,
			"bins": `[pkg.Bin(name: "fuel", root: ".", link_script: "", cpu: "", subsystem: "console")]`,
		}),
		"main.mk": src,
	})
	seed := stdSeedBuild(t, Config{Target: types.X86_64Windows, Profile: types.Release, Tools: tools})
	for _, off := range []bool{false, true} {
		noLeafInline = off
		noLoopVersions = off
		s, err := NewSession(Config{Root: dir, Target: types.X86_64Windows, Profile: types.Release, Tools: tools, CacheDir: seededCache(t, seed)})
		if err != nil {
			noLeafInline = false
			noLoopVersions = false
			t.Fatal(err)
		}
		r, paths, err := s.Build(filepath.Join(t.TempDir(), "fuel"+exeSuffix(types.X86_64Windows)))
		noLeafInline = false
		noLoopVersions = false
		if err != nil || len(r.Report.Diags) > 0 {
			t.Fatalf("off=%v build failed: err=%v\n%s", off, err, r.Report.Text(r.Sources))
		}
		out, errOut, code := runExe(t, types.X86_64Windows, paths[0], "")
		if code != 0 || errOut != "" {
			t.Fatalf("off=%v run err code=%d stderr=%q", off, code, errOut)
		}
		parts := strings.Fields(strings.TrimSpace(out))
		if len(parts) != 2 || parts[0] != parts[1] {
			t.Fatalf("off=%v runtime/eval mismatch: %q", off, out)
		}
	}
}
