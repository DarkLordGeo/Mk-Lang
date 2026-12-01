// Why: post-integration audit requires 4-angle verification of private flow
// SCCs, Freeze/into boundaries, 3-scrutinee linear match guards, layout/niche
// parity, and Stage 4a->4b doc-tag metaprogramming invalidation.
//
// What: End-to-end driver, eval (const), native execution, incremental cache,
// and mk fmt idempotency tests in package driver.
//
// How: Compiles small packages with Session, buildProgram/runExe, CacheVerify,
// compile-time const evaluation, and format.Source.

package driver

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mk/internal/format"
	"mk/internal/source"
	"mk/internal/types"
)

func TestSlice1Audit_FourFnMutualArenaGraphAndOver64Params(t *testing.T) {
	t.Parallel()

	t.Run("four_fn_mutual_arena_graph_zero_annotations", func(t *testing.T) {
		t.Parallel()
		dir := writeTree(t, map[string]string{
			"pkg.mk": manifest(map[string]string{
				"bins": `[pkg.Bin(name: "graph", root: ".", link_script: "", cpu: "", subsystem: "console")]`,
			}),
			"main.mk": `struct Node {
    id: int
    next: int
    label: str
}

struct Holder {
    latest: str
    nodes: List[Node]
}

BuildA(a: &Arena, n: int, prefix: str, h: mut Holder): str {
    if n <= 0 {
        return "root"
    }
    lbl := a.Fmt("{p}:{k}", (p: prefix, k: n)).Must()
    h.nodes.Push(Node(id: n, next: n - 1, label: lbl)).Must()
    h.latest = lbl
    _ = BuildB(a, n - 1, prefix, h)
    return lbl
}

BuildB(a: &Arena, n: int, prefix: str, h: mut Holder): str {
    if n <= 0 {
        return "done"
    }
    return BuildC(a, n, prefix, h)
}

BuildC(a: &Arena, n: int, prefix: str, h: mut Holder): str {
    lbl := a.Fmt("{p}:{k}", (p: prefix, k: n)).Must()
    h.nodes.Push(Node(id: n, next: n - 1, label: lbl)).Must()
    h.latest = lbl
    return BuildD(a, n - 1, prefix, h)
}

BuildD(a: &Arena, n: int, prefix: str, h: mut Holder): str {
    return BuildA(a, n, prefix, h)
}

export Main(sys: &System): WriteError!void {
    a := sys.arena
    var h := Holder(latest: "init", nodes: List[Node].New(a))
    top := BuildA(a, 4, "v", mut h)
    last := h.nodes[h.nodes.Len() - 1].label
    cnt := h.nodes.Len()
    try sys.Print("{cnt};{top};{latest};{last}\n", (cnt, top, latest: h.latest, last))
}
`,
		})
		host := HostTarget()
		exe := buildProgram(t, filepath.Join(dir, "main.mk"), host, types.Dev, t.TempDir())
		out, errOut, code := runExe(t, host, exe, "")
		if code != 0 || out != "4;v:4;v:1;v:1\n" {
			t.Fatalf("exit=%d stdout=%q stderr=%q, want 4;v:4;v:1;v:1\\n", code, out, errOut)
		}
	})

	t.Run("four_fn_mutual_scc_escape_rejected", func(t *testing.T) {
		t.Parallel()
		src := `RingA(n: int, x: &int): &int {
    if n <= 0 {
        local := 42
        return RingB(n - 1, &local)
    }
    return RingB(n - 1, x)
}

RingB(n: int, x: &int): &int {
    return RingC(n, x)
}

RingC(n: int, x: &int): &int {
    return RingD(n, x)
}

RingD(n: int, x: &int): &int {
    if n <= -2 {
        return x
    }
    return RingA(n - 1, x)
}

export Call(): int {
    base := 1
    return *RingA(1, &base)
}
`
		r := checkText(t, src)
		got := codes(r)
		if len(got) == 0 {
			t.Fatal("expected local escape diagnostic across 4-fn mutual SCC, got clean")
		}
		if !slices.Contains(got, "E0603") && !slices.Contains(got, "E0505") {
			t.Fatalf("expected E0603 or E0505 across SCC escape, got %v\n%s", got, r.Report.Text(r.Sources))
		}
	})

	t.Run("scalar_caller_read_private_flow_invalidation", func(t *testing.T) {
		t.Parallel()
		dir := writeTree(t, map[string]string{
			"pkg.mk": manifest(nil),
			"m/m.mk": `Pick(a: &int, b: &int): &int {
    return a
}

export Measure(outer: &int): int {
    var local := 10
    got := Pick(outer, &local)
    local = 20
    return *got + local
}
`,
		})
		cfg := Config{Root: dir, CacheDir: t.TempDir(), Target: HostTarget(), BuildID: source.HashString("test", "mk")}
		cold := frontCheck(t, cfg)
		clean(t, cold)

		// Change private Pick so its inferred flow flips from param a to param b (&local).
		// Measure returns scalar int, so ReadPrivateFlow must invalidate Measure and catch E0502.
		mPath := filepath.Join(dir, "m", "m.mk")
		raw, err := os.ReadFile(mPath)
		if err != nil {
			t.Fatal(err)
		}
		edited := strings.Replace(string(raw), "return a", "return b", 1)
		if err := os.WriteFile(mPath, []byte(edited), 0o644); err != nil {
			t.Fatal(err)
		}
		warm := frontCheck(t, cfg)
		got := codes(warm)
		if !slices.Contains(got, "E0502") && !slices.Contains(got, "E0505") {
			t.Fatalf("expected E0502/E0505 after private callee flow edit, got %v\n%s", got, warm.Report.Text(warm.Sources))
		}
	})

	t.Run("over_64_params_private_and_export", func(t *testing.T) {
		t.Parallel()
		var params strings.Builder
		var argsSafe strings.Builder
		var argsEscape strings.Builder
		for i := 1; i <= 66; i++ {
			if i > 1 {
				params.WriteString(", ")
				argsSafe.WriteString(", ")
				argsEscape.WriteString(", ")
			}
			fmt.Fprintf(&params, "p%d: &int", i)
			if i == 1 {
				argsSafe.WriteString("&tmp")
				argsEscape.WriteString("outer")
			} else if i == 66 {
				argsSafe.WriteString("outer")
				argsEscape.WriteString("&tmp")
			} else {
				argsSafe.WriteString("outer")
				argsEscape.WriteString("outer")
			}
		}

		safeSrc := fmt.Sprintf(`PickLastPriv(%s): &int {
    return p66
}

export PickLastExport(%s): &int from p66 {
    return p66
}

export Main(sys: &System): WriteError!void {
    outer_val := 99
    outer := &outer_val
    var res: &int = outer
    var res2: &int = outer
    if true {
        tmp := 1
        res = PickLastPriv(%s)
        res2 = PickLastExport(%s)
    }
    try sys.Print("{a} {b}\n", (a: *res, b: *res2))
}
`, params.String(), params.String(), argsSafe.String(), argsSafe.String())

		dir := writeTree(t, map[string]string{
			"pkg.mk": manifest(map[string]string{
				"bins": `[pkg.Bin(name: "p66", root: ".", link_script: "", cpu: "", subsystem: "console")]`,
			}),
			"main.mk": safeSrc,
		})
		host := HostTarget()
		exe := buildProgram(t, filepath.Join(dir, "main.mk"), host, types.Dev, t.TempDir())
		out, errOut, code := runExe(t, host, exe, "")
		if code != 0 || out != "99 99\n" {
			t.Fatalf("66-param safe exit=%d stdout=%q stderr=%q", code, out, errOut)
		}

		badSrc := fmt.Sprintf(`PickLastPriv(%s): &int {
    return p66
}

export Escape(outer: &int): int {
    var r := outer
    if true {
        tmp := 7
        r = PickLastPriv(%s)
    }
    return *r
}
`, params.String(), argsEscape.String())

		rBad := checkText(t, badSrc)
		if got := codes(rBad); !slices.Contains(got, "E0505") {
			t.Fatalf("expected E0505 when 66th param escapes inner block, got %v\n%s", got, rBad.Report.Text(rBad.Sources))
		}
	})
}

func TestSlice1Audit_PrivateCallerSoundnessRejections(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		src      string
		wantCode []string
	}{
		{
			name: "private_cell_field_escape_x16_style",
			src: `struct Boxed {
    c: Cell[?&int]
}

StoreCell(b: &Boxed, p: &int) {
    b.c.Store(some(p))
}

export Driver(): int {
    b := Boxed(c: Cell.New(none))
    if true {
        x := 11
        StoreCell(&b, &x)
    }
    _ = b.c.Load()
    return 0
}
`,
			wantCode: []string{"E0505"},
		},
		{
			name: "private_local_escape_h23_style",
			src: `WrapPriv(p: &int): &int {
    return p
}

export Driver(): int {
    holder := 1
    var r := &holder
    if true {
        x := 5
        r = WrapPriv(&x)
    }
    return *r
}
`,
			wantCode: []string{"E0505"},
		},
		{
			name: "private_alloc_other_r11_style",
			src: `struct Holder {
    items: List[&int]
}

AddFromArena(h: mut Holder, p: &int) {
    h.items.Push(p).Must()
}

export Main(sys: &System): int {
    var h := Holder(items: List[&int].New(sys.arena))
    if true {
        x := 3
        AddFromArena(mut h, &x)
    }
    return h.items.Len()
}
`,
			wantCode: []string{"E0505"},
		},
		{
			name: "private_mutex_behind_shared_d654_style",
			src: `struct Entry {
    m: Mutex[int]
}

struct Outer {
    e: Entry
}

ReadMutex(o: &Outer): &Mutex[int] {
    return &o.e.m
}

export Driver(): int {
    var mref: ?&Mutex[int] = none
    if true {
        o := Outer(e: Entry(m: Mutex.New(5)))
        mref = some(ReadMutex(&o))
    }
    return match mref {
        some(_) { 1 }
        none { 0 }
    }
}
`,
			wantCode: []string{"E0505"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := checkText(t, tc.src)
			got := codes(r)
			matched := false
			for _, w := range tc.wantCode {
				if slices.Contains(got, w) {
					matched = true
				}
			}
			if !matched {
				t.Fatalf("got %v, want one of %v\n%s", got, tc.wantCode, r.Report.Text(r.Sources))
			}
		})
	}
}

func TestSlice1Audit_ThreeScrutineeLinearOrGuardAndFormatParity(t *testing.T) {
	t.Parallel()

	src := `linear struct Tok {
    val: int
}

enum OptTok {
    Has(t: Tok)
    Alt(t: Tok)
    Empty
}

enum Mode {
    Fast
    Safe
}

GuardCheck(t: &Tok, probes: mut int): bool {
    *probes += 1
    return t.val >= 10
}

ConsumeTok(t: Tok): int {
    Tok(val) := t
    return val
}

EvalCase(opt: OptTok, code: int, mode: Mode): int {
    var probes := 0
    res := match opt, code, mode {
        OptTok.Has(t) | OptTok.Alt(t), 1, Mode.Fast if GuardCheck(&t, mut probes) {
            ConsumeTok(t) + probes * 100
        }
        OptTok.Has(t) | OptTok.Alt(t), _, _ {
            ConsumeTok(t) + probes * 100
        }
        OptTok.Empty, _, _ {
            probes * 100
        }
    }
    return res
}

export RunEval(): int {
    a := EvalCase(OptTok.Has(t: Tok(val: 5)), 1, Mode.Fast)
    b := EvalCase(OptTok.Alt(t: Tok(val: 12)), 1, Mode.Fast)
    c := EvalCase(OptTok.Empty, 1, Mode.Fast)
    return a * 10000 + b * 100 + c
}

const EvalPacked: int = RunEval()

export Main(sys: &System): WriteError!void {
    r := RunEval()
    try sys.Print("{e} {r}\n", (e: EvalPacked, r))
}
`
	// Verify mk fmt idempotency on source text.
	fmt1, err := format.Source("match.mk", []byte(src))
	if err != nil {
		t.Fatalf("format.Source(1): %v", err)
	}
	fmt2, err := format.Source("match.mk", fmt1)
	if err != nil {
		t.Fatalf("format.Source(2): %v", err)
	}
	if !bytes.Equal(fmt1, fmt2) {
		t.Fatalf("format.Source not idempotent:\n--- 1 ---\n%s\n--- 2 ---\n%s", fmt1, fmt2)
	}

	dir := writeTree(t, map[string]string{
		"pkg.mk": manifest(map[string]string{
			"bins": `[pkg.Bin(name: "match", root: ".", link_script: "", cpu: "", subsystem: "console")]`,
		}),
		"main.mk": string(fmt2),
	})
	host := HostTarget()
	exe := buildProgram(t, filepath.Join(dir, "main.mk"), host, types.Dev, t.TempDir())
	// a = 5 + 1*100 = 105; b = 12 + 1*100 = 112 => 105*10000 + 112*100 + 0 = 1061200
	out, errOut, code := runExe(t, host, exe, "")
	if code != 0 || out != "1061200 1061200\n" {
		t.Fatalf("eval vs native mismatch: exit=%d stdout=%q stderr=%q", code, out, errOut)
	}

	// Negative checks: | binding mismatches (missing, type, BorrowKind, var) + E0605 on ?str, [2]str, nested struct str payloads.
	negCases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "alt_missing_binding",
			src: `enum E { A(v: int), B }
F(e: E): int {
    return match e {
        .A(v: x) | .B { x }
    }
}
`,
			want: "E0301",
		},
		{
			name: "alt_mismatched_type",
			src: `enum E { A(v: int), B(v: str) }
F(e: E): int {
    return match e {
        .A(v: x) | .B(v: x) { 0 }
    }
}
`,
			want: "E0301",
		},
		{
			name: "alt_mismatched_borrow_kind",
			src: `enum E { A(v: int), B(v: int) }
F(e: &E): int {
    return match e {
        &.A(v: &x) | &.B(v: x) { x }
    }
}
`,
			want: "E0301",
		},
		{
			name: "alt_mismatched_var",
			src: `enum E { A(v: int), B(v: int) }
F(e: E): int {
    return match e {
        .A(v: var x) | .B(v: x) { x }
    }
}
`,
			want: "E0301",
		},
		{
			name: "error_payload_opt_str_nonstatic_e0605",
			src: `error OptMsg(m: ?str)
F(s: str): OptMsg!int {
    fail OptMsg(m: some(s))
}
`,
			want: "E0605",
		},
		{
			name: "error_payload_array_str_nonstatic_e0605",
			src: `error PairMsg(m: [2]str)
F(s: str): PairMsg!int {
    fail PairMsg(m: [s, "ok"])
}
`,
			want: "E0605",
		},
		{
			name: "error_payload_nested_struct_str_nonstatic_e0605",
			src: `struct Wrap {
    s: str
}
error WrapMsg(w: Wrap)
F(s: str): WrapMsg!int {
    fail WrapMsg(w: Wrap(s: s))
}
`,
			want: "E0605",
		},
	}

	for _, tc := range negCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := checkText(t, tc.src)
			got := codes(r)
			if len(got) == 0 {
				t.Fatalf("expected error containing %s, got clean", tc.want)
			}
			if tc.want == "E0605" && !slices.Contains(got, "E0605") {
				t.Fatalf("expected E0605, got %v\n%s", got, r.Report.Text(r.Sources))
			}
			if tc.want == "E0301" && !slices.Contains(got, "E0301") && !slices.Contains(got, "E0101") && !slices.Contains(got, "E0201") {
				t.Fatalf("expected pattern mismatch error (%s), got %v\n%s", tc.want, got, r.Report.Text(r.Sources))
			}
		})
	}
}

func TestSlice1Audit_NichesAndTagWidthsParity(t *testing.T) {
	t.Parallel()

	src := `enum SmallTag : u8 {
    One(v: u8)
    Empty
}

enum NicheEmptyFirst {
    Empty
    Ptr(p: &int)
}

enum NicheEmptySecond {
    Ptr(p: &int)
    Empty
}

CheckOptStr(): int {
    a: ?str = some("")
    b: ?str = some("mk")
    c: ?str = none
    var ok := 0
    if SizeOf[?str]() == 16 {
        ok += 1
    }
    match a {
        some(s) {
            if s == "" && s.Len() == 0 {
                ok += 2
            }
        }
        none {
        }
    }
    match b {
        some(s) {
            if s == "mk" && s.Len() == 2 {
                ok += 4
            }
        }
        none {
        }
    }
    match c {
        some(_) {
        }
        none {
            ok += 8
        }
    }
    return ok
}

CheckOptSlice(): int {
    arr2: [2]int = [7, 9]
    empty_sl: []int = arr2[0..0]
    full_sl: []int = arr2[..]
    a: ?[]int = some(empty_sl)
    b: ?[]int = some(full_sl)
    c: ?[]int = none
    var ok := 0
    if SizeOf[?[]int]() == 16 {
        ok += 1
    }
    match a {
        some(xs) {
            if xs.Len() == 0 {
                ok += 2
            }
        }
        none {
        }
    }
    match b {
        some(xs) {
            if xs.Len() == 2 && xs[0] == 7 && xs[1] == 9 {
                ok += 4
            }
        }
        none {
        }
    }
    match c {
        some(_) {
        }
        none {
            ok += 8
        }
    }
    return ok
}

CheckU8AndNiches(): int {
    var ok := 0
    if SizeOf[SmallTag]() == 2 {
        ok += 1
    }
    if SizeOf[NicheEmptyFirst]() == 8 && SizeOf[NicheEmptySecond]() == 8 {
        ok += 2
    }
    t1 := SmallTag.One(v: 0)
    t2 := SmallTag.One(v: 255)
    t3 := SmallTag.Empty
    match t1, t2, t3 {
        SmallTag.One(v: 0), SmallTag.One(v: 255), SmallTag.Empty {
            ok += 4
        }
        _, _, _ {
        }
    }
    v := 77
    f1 := NicheEmptyFirst.Empty
    f2 := NicheEmptyFirst.Ptr(p: &v)
    s1 := NicheEmptySecond.Ptr(p: &v)
    s2 := NicheEmptySecond.Empty
    match f1 {
        NicheEmptyFirst.Empty {
            ok += 8
        }
        NicheEmptyFirst.Ptr(p: _) {
        }
    }
    match f2 {
        NicheEmptyFirst.Empty {
        }
        NicheEmptyFirst.Ptr(p) {
            if *p == 77 {
                ok += 16
            }
        }
    }
    match s1 {
        NicheEmptySecond.Empty {
        }
        NicheEmptySecond.Ptr(p) {
            if *p == 77 {
                ok += 32
            }
        }
    }
    match s2 {
        NicheEmptySecond.Empty {
            ok += 64
        }
        NicheEmptySecond.Ptr(p: _) {
        }
    }
    return ok
}

export CheckAll(): int {
    return CheckOptStr() * 10000 + CheckOptSlice() * 100 + CheckU8AndNiches()
}

const EvalAll: int = CheckAll()

export Main(sys: &System): WriteError!void {
    r := CheckAll()
    try sys.Print("{e} {r}\n", (e: EvalAll, r))
}
`
	dir := writeTree(t, map[string]string{
		"pkg.mk": manifest(map[string]string{
			"bins": `[pkg.Bin(name: "niches", root: ".", link_script: "", cpu: "", subsystem: "console")]`,
		}),
		"main.mk": src,
	})
	host := HostTarget()
	exe := buildProgram(t, filepath.Join(dir, "main.mk"), host, types.Dev, t.TempDir())
	// CheckOptStr = 1+2+4+8 = 15
	// CheckOptSlice = 1+2+4+8 = 15
	// CheckU8AndNiches = 1+2+4+8+16+32+64 = 127
	// => 15*10000 + 15*100 + 127 = 151627
	out, errOut, code := runExe(t, host, exe, "")
	if code != 0 || out != "151627 151627\n" {
		t.Fatalf("niches/tags parity exit=%d stdout=%q stderr=%q, want 151627 151627\\n", code, out, errOut)
	}
}

func TestSlice1Audit_DocTagInvalidationConstArgsAndFields(t *testing.T) {
	t.Parallel()

	t.Run("json_doc_tag_incremental_invalidation_and_run", func(t *testing.T) {
		t.Parallel()
		lib1 := `import std.json

export struct Packet {
    /// json: "alpha"
    export code: int
}

gen json.Codec(Packet)
`
		mainSrc := `import lib

export Main(sys: &System): WriteError!void {
    p := lib.Packet(code: 42)
    var w := sys.Stdout()
    try p.FormatJson(mut w)
    try w.Str("\n")
}
`
		dir := writeTree(t, map[string]string{
			"pkg.mk": manifest(map[string]string{
				"bins": `[pkg.Bin(name: "japp", root: "app", link_script: "", cpu: "", subsystem: "console")]`,
			}),
			"lib/lib.mk":  lib1,
			"app/main.mk": mainSrc,
		})
		host := HostTarget()
		cfg := Config{Root: dir, CacheDir: t.TempDir(), Target: host, BuildID: source.HashString("test", "mk"), GenView: true}
		cold := frontCheck(t, cfg)
		clean(t, cold)

		viewPath := filepath.Join(dir, "lib", "gen", host.Name, "gen.mk")
		vb1, err := os.ReadFile(viewPath)
		if err != nil || !strings.Contains(string(vb1), `"alpha"`) {
			t.Fatalf("expected alpha in cold gen view (%v):\n%s", err, vb1)
		}

		// Edit ONLY the /// json doc comment tag -> must invalidate lib and regenerate "beta".
		lib2 := strings.Replace(lib1, `"alpha"`, `"beta"`, 1)
		if err := os.WriteFile(filepath.Join(dir, "lib", "lib.mk"), []byte(lib2), 0o644); err != nil {
			t.Fatal(err)
		}
		warm := frontCheck(t, cfg)
		clean(t, warm)
		vb2, err := os.ReadFile(viewPath)
		if err != nil || !strings.Contains(string(vb2), `"beta"`) || strings.Contains(string(vb2), `"alpha"`) {
			t.Fatalf("expected beta (and no alpha) after doc-tag edit (%v):\n%s", err, vb2)
		}

		vcfg := cfg
		vcfg.CacheVerify = true
		clean(t, frontCheck(t, vcfg))

		fresh := cfg
		fresh.CacheDir = t.TempDir()
		if wj, cj := jsonOf(t, warm), jsonOf(t, frontCheck(t, fresh)); !bytes.Equal(wj, cj) {
			t.Fatalf("warm --json != fresh cold --json:\nwarm: %s\ncold: %s", wj, cj)
		}

		// Native run confirms generated FormatJson outputs {"beta":42}.
		tools := needTools(t)
		s, err := NewSession(cfg)
		if err != nil {
			t.Fatal(err)
		}
		s.cfg.Tools = tools
		outPath := filepath.Join(t.TempDir(), "japp"+exeSuffix(host))
		br, paths, err := s.Build(outPath)
		if err != nil || len(br.Report.Diags) > 0 || len(paths) != 1 {
			t.Fatalf("Build failed (%v, %v):\n%s", err, paths, br.Report.Text(br.Sources))
		}
		stdout, stderr, exitCode := runExe(t, host, paths[0], "")
		if exitCode != 0 || stdout != `{"beta":42}`+"\n" {
			t.Fatalf("exit=%d stdout=%q stderr=%q, want {\"beta\":42}\\n", exitCode, stdout, stderr)
		}
	})

	t.Run("freeze_r16_generic_wrappers", func(t *testing.T) {
		t.Parallel()
		src := `mut view struct MutBox {
    x: &int
}

HoldFreeze[T: Freeze](x: T): T {
    return x
}

export BadCell(c: Cell[int]): Cell[int] {
    return HoldFreeze(c)
}

export BadMutex(m: Mutex[int]): Mutex[int] {
    return HoldFreeze(m)
}

export BadMutView(v: MutBox): MutBox {
    return HoldFreeze(v)
}
`
		r := checkText(t, src)
		got := codes(r)
		e0701Count := 0
		for _, c := range got {
			if c == "E0701" {
				e0701Count++
			}
		}
		if e0701Count < 3 {
			t.Fatalf("expected 3x E0701 for Cell, Mutex, and mut view violating [T: Freeze], got %v\n%s", got, r.Report.Text(r.Sources))
		}
	})

	t.Run("stage4a_4b_const_struct_slice_args_and_fields", func(t *testing.T) {
		t.Parallel()
		dir := writeTree(t, map[string]string{
			"pkg.mk": manifest(map[string]string{
				"bins": `[pkg.Bin(name: "chain", root: "app", link_script: "", cpu: "", subsystem: "console")]`,
			}),
			"specs/specs.mk": `export struct Entry {
    export name: str
    export weight: int
}

export const Defaults: Entry = Entry(name: "Base", weight: 3)
export const Weights: []int = [10, 20]
`,
			"gens/gens.mk": `import specs

export MakeType(g: mut Gen, d: specs.Entry, ws: []int) {
    nm := g.Ident(d.name)
    w := d.weight
    var sum := 0
    for x in &ws {
        sum += *x
    }
    total := w + sum
    g.Emit(quote {
        export struct $nm {
            export val: int
        }
        export const TotalWeight: int = $total
    })
}

export WrapMethod(g: mut Gen, t: Type) {
    g.Emit(quote {
        export $(t.Name()).Double(&self): int {
            return self.val * 2
        }
    })
}
`,
			"app/main.mk": `import specs
import gens

gen gens.MakeType(specs.Defaults, specs.Weights)
gen gens.WrapMethod(Base)

export Main(sys: &System): WriteError!void {
    b := Base(val: TotalWeight)
    try sys.Print("{d}\n", (d: b.Double()))
}
`,
		})
		host := HostTarget()
		tools := needTools(t)
		s, err := NewSession(Config{Root: dir, Target: host, Profile: types.Dev, Tools: tools, CacheDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		outPath := filepath.Join(t.TempDir(), "chain"+exeSuffix(host))
		br, paths, err := s.Build(outPath)
		if err != nil || len(br.Report.Diags) > 0 || len(paths) != 1 {
			t.Fatalf("Build failed (%v, %v):\n%s", err, paths, br.Report.Text(br.Sources))
		}
		out, errOut, code := runExe(t, host, paths[0], "")
		// TotalWeight = 3 + 10 + 20 = 33, Double = 66
		if code != 0 || out != "66\n" {
			t.Fatalf("4a->4b const struct/slice gen failed: exit=%d stdout=%q stderr=%q", code, out, errOut)
		}
	})
}
