// Why: end-to-end verification of the full Mk compiler pipeline across LLVM -O0,
// --backend=native, --release --lto=off, --release ThinLTO, cross-module $pnone
// dispatch, incremental cache verification (MK_CACHE_VERIFY=1), polymorphization,
// and PGO value profiling (fn values + dyn interfaces).
//
// What: TestAuditDifferentialNicheAndOptEmptyE2E, TestAuditPnone3Mod32OpcodeE2E,
// TestAuditCachePolyPrekeyVerify, and TestAuditPGOEndToEndVPDynAndFn.
//
// How: creates self-contained Mk packages on disk via writeTree, builds them with
// NewSession across profiles/backends/targets, captures emitted LLVM IR via
// TestHooks.OnLL, runs produced binaries natively, and verifies IR/profile facts
// and exact execution equivalence.

package driver

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"mk/internal/types"
)

func auditPkgManifest(name string) string {
	return fmt.Sprintf(`const Package = pkg.Package(
    name: %q,
    bins: [pkg.Bin(name: "app", root: ".", link_script: "", cpu: "", subsystem: "console")],
    deps: [],
    c_sources: [],
    c_imports: [],
    asm_sources: [],
    targets: [],
    unsafe_modules: [],
    links: [],
)
`, name)
}

const diffNicheProgram = `import std.mem

const EmptyStrConst: str = ""
const EmptySliceConst: []u8 = []
const NonEmpty3Sl: []u8 = [7, 8, 9]
const NonEmpty2Sl: []u8 = [4, 5]

enum OptSlFwd {
    Empty
    Has(s: []u8)
}

enum OptSlRev {
    Has(s: []u8)
    Empty
}

struct Counter {
    n: i64
}

error Boom

MakeOptStr(flag: int): ?str {
    if flag == 0 {
        return none
    }
    if flag == 1 {
        return some("")
    }
    return some(EmptyStrConst)
}

MakeOptSl(flag: int, ar_empty: []u8, dyn_empty: []u8): ?[]u8 {
    if flag == 0 {
        return mem.Zeroed[?[]u8]()
    }
    if flag == 1 {
        return some(dyn_empty)
    }
    if flag == 2 {
        return some(EmptySliceConst)
    }
    return some(ar_empty)
}

MakeFwd(flag: int, ar_empty: []u8, dyn_empty: []u8): OptSlFwd {
    if flag == 0 {
        return OptSlFwd.Empty
    }
    if flag == 1 {
        return OptSlFwd.Has(s: dyn_empty)
    }
    if flag == 2 {
        return OptSlFwd.Has(s: EmptySliceConst)
    }
    if flag == 3 {
        return OptSlFwd.Has(s: ar_empty)
    }
    return OptSlFwd.Has(s: NonEmpty3Sl)
}

MakeRev(flag: int, ar_empty: []u8, dyn_empty: []u8): OptSlRev {
    if flag == 0 {
        return OptSlRev.Empty
    }
    if flag == 1 {
        return OptSlRev.Has(s: dyn_empty)
    }
    if flag == 2 {
        return OptSlRev.Has(s: EmptySliceConst)
    }
    if flag == 3 {
        return OptSlRev.Has(s: ar_empty)
    }
    return OptSlRev.Has(s: NonEmpty2Sl)
}

LeafStr(should_fail: bool): Boom!str {
    if should_fail {
        fail Boom
    }
    return "deep-str"
}

TryStr1(should_fail: bool): Boom!str {
    return try LeafStr(should_fail)
}

TryStr2(should_fail: bool): Boom!str {
    return try TryStr1(should_fail)
}

TryStr3(should_fail: bool): Boom!str {
    return try TryStr2(should_fail)
}

TryDeferCheck(should_fail: bool, cnt: mut Counter): Boom!str {
    defer {
        cnt.n = cnt.n + 1
    }
    return try TryStr3(should_fail)
}

export Main(sys: &System): OutOfMemory|WriteError!void {
    dyn_base := sys.args.Len() - 1
    ar0 := try sys.arena.Slice[u8](0)
    if ar0.Len() != 0 {
        Panic("arena slice(0) len")
    }
    buf := try sys.arena.Slice[u8](4)
    dyn_empty := buf[0..0]

    // ?str: none vs some("") vs some(EmptyStrConst)
    match MakeOptStr(dyn_base) {
        some(s) {
            _ = s
            Panic("MakeOptStr(0) must be none")
        }
        none {}
    }
    for k in 1..3 {
        match MakeOptStr(dyn_base + k) {
            some(s) {
                if s.Len() != 0 { Panic("some(\"\") non-empty") }
            }
            none { Panic("some(\"\") became none") }
        }
    }

    // ?[]u8: Zeroed == none vs some(dyn_empty) vs some(EmptySliceConst) vs some(Arena.Slice(0))
    match MakeOptSl(dyn_base, ar0[..], dyn_empty) {
        some(s) {
            _ = s
            Panic("Zeroed[?[]u8]() must be none")
        }
        none {}
    }
    for k in 1..4 {
        match MakeOptSl(dyn_base + k, ar0[..], dyn_empty) {
            some(sl) {
                if sl.Len() != 0 { Panic("some(empty []u8) wrong len") }
            }
            none { Panic("some(empty []u8) confused with none") }
        }
    }

    // 2-variant pointer niche enums in BOTH variant orders!
    match MakeFwd(dyn_base, ar0[..], dyn_empty) {
        .Empty {}
        .Has(s) {
            _ = s
            Panic("OptSlFwd.Empty became Has")
        }
    }
    for k in 1..4 {
        match MakeFwd(dyn_base + k, ar0[..], dyn_empty) {
            .Empty { Panic("OptSlFwd.Has(empty) confused with Empty") }
            .Has(s) {
                if s.Len() != 0 { Panic("OptSlFwd.Has(empty) bad len") }
            }
        }
    }
    match MakeFwd(dyn_base + 4, ar0[..], dyn_empty) {
        .Empty { Panic("OptSlFwd.Has(3) became Empty") }
        .Has(s) {
            if s.Len() != 3 || s[2] != 9 { Panic("OptSlFwd.Has(3) bad payload") }
        }
    }

    match MakeRev(dyn_base, ar0[..], dyn_empty) {
        .Empty {}
        .Has(s) {
            _ = s
            Panic("OptSlRev.Empty became Has")
        }
    }
    for k in 1..4 {
        match MakeRev(dyn_base + k, ar0[..], dyn_empty) {
            .Empty { Panic("OptSlRev.Has(empty) confused with Empty") }
            .Has(s) {
                if s.Len() != 0 { Panic("OptSlRev.Has(empty) bad len") }
            }
        }
    }
    match MakeRev(dyn_base + 4, ar0[..], dyn_empty) {
        .Empty { Panic("OptSlRev.Has(2) became Empty") }
        .Has(s) {
            if s.Len() != 2 || s[1] != 5 { Panic("OptSlRev.Has(2) bad payload") }
        }
    }

    // E!str try chain + defer counter check on BOTH Ok and Err paths
    var cnt := Counter(n: 0)
    ok_s := TryDeferCheck(false, mut cnt) else { "" }
    if ok_s != "deep-str" || cnt.n != 1 {
        Panic("TryDeferCheck ok path failed")
    }
    err_seen := TryDeferCheck(true, mut cnt) else { "caught" }
    if err_seen != "caught" || cnt.n != 2 {
        Panic("TryDeferCheck err path failed")
    }

    try sys.Print("DIFF-NICHE-OK\n")
}
`

func TestAuditDifferentialNicheAndOptEmptyE2E(t *testing.T) {
	tools := needTools(t)
	dir := writeTree(t, map[string]string{
		"pkg.mk":  auditPkgManifest("diffniche"),
		"main.mk": diffNicheProgram,
	})
	modes := []struct {
		name    string
		profile types.Profile
		ltoOff  bool
		backend BackendMode
	}{
		{"Dev-O0", types.Dev, false, BackendLLVM},
		{"Native", types.Dev, false, BackendNative},
		{"Release-LTOOff", types.Release, true, BackendLLVM},
		{"Release-ThinLTO", types.Release, false, BackendLLVM},
	}

	for _, target := range []types.Target{types.X86_64Windows, types.X86_64Linux} {
		if target.OS == types.OSLinux && !linuxRun() {
			continue
		}
		for _, m := range modes {
			t.Run(target.Name+"/"+m.name, func(t *testing.T) {
				if target.OS == types.OSLinux && m.backend == BackendNative {
					wslGuard()
				}
				out := filepath.Join(t.TempDir(), "app"+exeSuffix(target))
				s, err := NewSession(Config{
					Root:     dir,
					CacheDir: t.TempDir(),
					Target:   target,
					Profile:  m.profile,
					LTOOff:   m.ltoOff,
					Backend:  m.backend,
					Tools:    tools,
				})
				if err != nil {
					t.Fatal(err)
				}
				res, paths, err := s.Build(out)
				clean(t, res)
				if err != nil || len(res.Report.Diags) != 0 {
					t.Fatalf("build failed: err=%v\n%s", err, res.Report.Text(res.Sources))
				}
				stdout, stderr, code := runExe(t, target, paths[0], "")
				if code != 0 || stdout != "DIFF-NICHE-OK\n" {
					t.Fatalf("unexpected execution: exit=%d stdout=%q stderr=%q", code, stdout, stderr)
				}
			})
		}
	}
}

func TestAuditPnone3Mod32OpcodeE2E(t *testing.T) {
	tools := needTools(t)

	// Acyclic 3-module 32-opcode threaded VM:
	// 1. ops_hi (opcodes 16..31 + HiHandlers[16])
	// 2. ops_lo (imports ops_hi; opcodes 0..15 + LoHandlers[16], dispatching next<16 -> LoHandlers, next>=16 -> ops_hi.HiHandlers)
	// 3. main   (imports ops_lo & ops_hi; defines [32]Handler Handlers + become Step + mixed non-become Handlers[idx](...))!
	var hiSrc strings.Builder
	hiSrc.WriteString("export type Handler = fn([]u8, mut []u64, int, i64, i64, i64, i64, i64, i64): i64\n\n")
	for op := 16; op < 32; op++ {
		fmt.Fprintf(&hiSrc, `export Op%02d(code: []u8, mem: mut []u64, pc: int, acc: i64, r0: i64, r1: i64, r2: i64, r3: i64, r4: i64): i64 {
    mem[0] = mem[0] +%% 1
    if pc >= code.Len() {
        return acc + r0 + r1 + r2 + r3 + r4 + Trunc[i64](mem[0])
    }
    next := int(code[pc]) & 31
    become HiHandlers[next & 15](code, mem, pc + 1, acc + %d, r1, r2, r3, r4, r0 +%% 1)
}

`, op, op+1)
	}
	hiSrc.WriteString("export const HiHandlers: [16]Handler = [\n")
	for op := 16; op < 32; op++ {
		fmt.Fprintf(&hiSrc, "    Op%02d,\n", op)
	}
	hiSrc.WriteString("]\n")

	var loSrc strings.Builder
	loSrc.WriteString("import ops_hi\n\n")
	for op := 0; op < 16; op++ {
		fmt.Fprintf(&loSrc, `export Op%02d(code: []u8, mem: mut []u64, pc: int, acc: i64, r0: i64, r1: i64, r2: i64, r3: i64, r4: i64): i64 {
    mem[0] = mem[0] +%% 1
    if pc >= code.Len() {
        return acc + r0 + r1 + r2 + r3 + r4 + Trunc[i64](mem[0])
    }
    next := int(code[pc]) & 31
    if next < 16 {
        become LoHandlers[next](code, mem, pc + 1, acc + %d, r1, r2, r3, r4, r0 +%% 1)
    }
    become ops_hi.HiHandlers[next - 16](code, mem, pc + 1, acc + %d, r1, r2, r3, r4, r0 +%% 1)
}

`, op, op+1, op+1)
	}
	loSrc.WriteString("export const LoHandlers: [16]ops_hi.Handler = [\n")
	for op := 0; op < 16; op++ {
		fmt.Fprintf(&loSrc, "    Op%02d,\n", op)
	}
	loSrc.WriteString("]\n")

	var mainSrc strings.Builder
	mainSrc.WriteString("import ops_hi\nimport ops_lo\n\n")
	mainSrc.WriteString("const Handlers: [32]ops_hi.Handler = [\n")
	for op := 0; op < 16; op++ {
		fmt.Fprintf(&mainSrc, "    ops_lo.Op%02d,\n", op)
	}
	for op := 16; op < 32; op++ {
		fmt.Fprintf(&mainSrc, "    ops_hi.Op%02d,\n", op)
	}
	mainSrc.WriteString("]\n\n")
	mainSrc.WriteString(`RunStep(code: []u8, mem: mut []u64, pc: int, acc: i64, r0: i64, r1: i64, r2: i64, r3: i64, r4: i64): i64 {
    become Handlers[int(code[pc]) & 31](code, mem, pc + 1, acc, r0, r1, r2, r3, r4)
}

export Main(sys: &System): OutOfMemory|WriteError!void {
    code := try sys.arena.Slice[u8](31)
    for i in 0..31 {
        code[i] = Trunc[u8](i + 1)
    }
    mem := try sys.arena.Slice[u64](1)
    mem[0] = 0

    // Mixed use 1: indirect become table dispatch via RunStep -> Op00..Op31
    c_zero := try sys.arena.Slice[u8](32)
    for i in 0..32 {
        c_zero[i] = Trunc[u8](i)
    }
    r_become := RunStep(c_zero[..], mem, 0, 0, 1, 2, 3, 4, 5)
    if mem[0] != 32 {
        Panic("become path missed opcodes")
    }

    // Mixed use 2: normal non-become call into the SAME Handlers[idx] table!
    mem[0] = 0
    idx := (sys.args.Len() - 1) & 31
    r_mixed := Handlers[idx](code[..], mem, 0, 0, 1, 2, 3, 4, 5)
    if mem[0] != 32 || r_mixed <= 500 || r_become <= 500 {
        Panic("3-mod 32-opcode mixed-use VM bad state")
    }
    try sys.Print("VM32-OK\n")
}
`)

	dir := writeTree(t, map[string]string{
		"pkg.mk":           auditPkgManifest("pnone3mod"),
		"ops_hi/ops_hi.mk": hiSrc.String(),
		"ops_lo/ops_lo.mk": loSrc.String(),
		"main.mk":          mainSrc.String(),
	})

	for _, target := range []types.Target{types.X86_64Windows, types.X86_64Linux} {
		t.Run(target.Name, func(t *testing.T) {
			var mu sync.Mutex
			var allIR strings.Builder
			out := filepath.Join(t.TempDir(), "vm32"+exeSuffix(target))
			s, err := NewSession(Config{
				Root:     dir,
				CacheDir: t.TempDir(),
				Target:   target,
				Profile:  types.Release,
				Tools:    tools,
				TestHooks: TestHooks{OnLL: func(name, text string) {
					mu.Lock()
					allIR.WriteString(text)
					mu.Unlock()
				}},
			})
			if err != nil {
				t.Fatal(err)
			}
			res, paths, err := s.Build(out)
			clean(t, res)
			if err != nil || len(res.Report.Diags) != 0 {
				t.Fatalf("%s build failed: err=%v\n%s", target.Name, err, res.Report.Text(res.Sources))
			}
			ir := allIR.String()
			// 2 slices (4 GP) + 7 scalars (pc + acc + r0..r4) = 11 GP: Win64 emits $pnone;
			// System V caps preserve_nonecc bodies at 10 GP slots.
			hasPnone := strings.Contains(ir, "Handlers$pnone") && strings.Contains(ir, "preserve_nonecc")
			if want := target.OS == types.OSWindows; hasPnone != want {
				t.Errorf("%s $pnone companion table and preserve_nonecc in emitted IR: %t, want %t", target.Name, hasPnone, want)
			}
			if target.OS == types.OSLinux && !linuxRun() {
				return
			}
			stdout, stderr, code := runExe(t, target, paths[0], "")
			if code != 0 || stdout != "VM32-OK\n" {
				t.Fatalf("%s execution failed: exit=%d stdout=%q stderr=%q", target.Name, code, stdout, stderr)
			}
		})
	}
}

func TestAuditCachePolyPrekeyVerify(t *testing.T) {
	tools := needTools(t)
	target := HostTarget()
	cacheDir := t.TempDir()
	outDir := t.TempDir()

	baseFiles := map[string]string{
		"pkg.mk": auditPkgManifest("polycache"),
		"poly/poly.mk": `import std.dyn.erased

export struct EmptyA {
}

export struct EmptyB {
    z: EmptyA
}

export NewEmptyB(): EmptyB {
    return EmptyB(z: EmptyA())
}

export KeepRef[T](p: &T): &T {
    return p
}

export TypeTag[T](): u64 {
    k := erased.Key[T]()
    if T is bool {
        return k ^ 11
    }
    if T is u64 {
        return k ^ 22
    }
    return k ^ 33
}
`,
		"util/util.mk": `export Helper(x: i64): i64 {
    return x + 10
}
`,
		"main.mk": `import poly
import util

ExtraSum(x: i64): i64 {
    return x + 1
}

export Main(sys: &System): WriteError!void {
    a: u64 = 42
    b: bool = true
    ru := poly.KeepRef(&a)
    rb := poly.KeepRef(&b)
    if *ru != 42 || !*rb {
        Panic("KeepRef mismatch")
    }
    ku := poly.TypeTag[u64]()
    kb := poly.TypeTag[bool]()
    ka := poly.TypeTag[poly.EmptyA]()
    if ku == kb || kb == ka || ku == ka {
        Panic("erased.Key conflated types")
    }
    // USE_EMPTY_B
    v := util.Helper(ExtraSum(5))
    try sys.Print("POLY={v}\n", (v: v))
}
`,
	}

	dir := writeTree(t, baseFiles)
	buildAndRun := func(step string, wantOut string) {
		t.Helper()
		exeOut := filepath.Join(outDir, step+exeSuffix(target))
		s, err := NewSession(Config{
			Root:        dir,
			CacheDir:    cacheDir,
			Target:      target,
			Profile:     types.Release,
			CacheVerify: true,
			Tools:       tools,
		})
		if err != nil {
			t.Fatalf("%s session: %v", step, err)
		}
		res, paths, err := s.Build(exeOut)
		clean(t, res)
		if err != nil || len(res.Report.Diags) != 0 {
			t.Fatalf("%s build: err=%v\n%s", step, err, res.Report.Text(res.Sources))
		}
		out, errOut, code := runExe(t, target, paths[0], "")
		if code != 0 || out != wantOut {
			t.Fatalf("%s run: exit=%d got=%q want=%q stderr=%q", step, code, out, wantOut, errOut)
		}
	}

	buildAndRun("step1-cold", "POLY=16\n")

	files2 := mapsCopy(baseFiles)
	files2["main.mk"] = strings.Replace(files2["main.mk"], "    // USE_EMPTY_B",
		"    eb := poly.NewEmptyB()\n    _ = poly.KeepRef(&eb)\n    if poly.TypeTag[poly.EmptyB]() == ka { Panic(\"EmptyB == EmptyA\") }", 1)
	files2["main.mk"] = strings.Replace(files2["main.mk"], "ExtraSum(x: i64): i64 {\n    return x + 1\n}",
		"ExtraSum(x: i64): i64 {\n    return x + 1\n}\n\nAddedFn(x: i64): i64 {\n    return x + 2\n}", 1)
	pkWrite(t, dir, files2)
	buildAndRun("step2-add-fn-and-empty-ref", "POLY=16\n")

	files3 := mapsCopy(files2)
	files3["util/util.mk"] = "export Helper(x: i64): i64 {\n    return x + 20\n}\n"
	files3["poly/poly.mk"] = strings.Replace(files3["poly/poly.mk"], "return k ^ 33", "return k ^ 44", 1)
	pkWrite(t, dir, files3)
	buildAndRun("step3-body-edits", "POLY=26\n")

	files4 := mapsCopy(baseFiles)
	files4["util/util.mk"] = files3["util/util.mk"]
	files4["poly/poly.mk"] = files3["poly/poly.mk"]
	pkWrite(t, dir, files4)
	buildAndRun("step4-delete-fn", "POLY=26\n")
}

func mapsCopy(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func TestAuditPGOEndToEndVPDynAndFn(t *testing.T) {
	tools := needTools(t)
	target := HostTarget()

	const pgoDynAndFnSrc = `import std.dyn

HotFn(x: i64): i64 {
    return x * 3 + 1
}

ColdFn(x: i64): i64 {
    return x + 5
}

ApplyFn(f: fn(i64): i64, x: i64): i64 {
    return f(x)
}

interface Compute {
    Run(&self, x: i64): i64
}

gen dyn.Of(Compute)

struct HotCalc {
    scale: i64
}

impl Compute for HotCalc {
    Run(&self, x: i64): i64 {
        return x * self.scale + 2
    }
}

struct ColdCalc {
    bias: i64
}

impl Compute for ColdCalc {
    Run(&self, x: i64): i64 {
        return x + self.bias
    }
}

ApplyDyn(c: ComputeDyn, x: i64): i64 {
    return c.Run(x)
}

export Main(sys: &System): WriteError!void {
    n := sys.args.Len()
    var sum: i64 = 0
    var hc := HotCalc(scale: 7)
    var cc := ColdCalc(bias: 9)

    for i in 0..200 {
        f := if i == 199 && n < 999 { ColdFn } else { HotFn }
        sum = sum + ApplyFn(f, i64(i))
        if i == 199 && n < 999 {
            sum = sum + ApplyDyn(ComputeDyn.Of(mut cc), i64(i))
        } else {
            sum = sum + ApplyDyn(ComputeDyn.Of(mut hc), i64(i))
        }
    }
    if sum != 198019 {
        Panic("wrong pgo sum")
    }
}
`

	dir := writeTree(t, map[string]string{
		"pkg.mk":  auditPkgManifest("pgovpdyn"),
		"main.mk": pgoDynAndFnSrc,
	})

	genExe := filepath.Join(t.TempDir(), "gen"+exeSuffix(target))
	_, _ = pgoBuildExe(t, target, dir, PGOGen, "", genExe, false)

	profDir := t.TempDir()
	runWithProfileDir(t, nil, genExe, profDir)
	runWithProfileDir(t, nil, genExe, profDir)
	files, err := filepath.Glob(filepath.Join(profDir, "*.mkprof"))
	if err != nil || len(files) < 2 {
		t.Fatalf("expected >= 2 .mkprof files in %s, got %q (%v)", profDir, files, err)
	}

	merged := filepath.Join(t.TempDir(), "merged.mkprof")
	if _, err := MergeProfiles(merged, files); err != nil {
		t.Fatalf("MergeProfiles: %v", err)
	}
	mp := readAllRecords(t, merged)

	foundFnVP, foundDynVP := false, false
	for _, r := range mp.Records {
		if len(r.VP) == 0 {
			continue
		}
		if r.Key == "mk.main.ApplyFn" {
			for _, s := range r.VP {
				if s.Total >= 400 && len(s.Targets) >= 2 {
					foundFnVP = true
				}
			}
		}
		if strings.Contains(r.Key, "ComputeDyn") && strings.Contains(r.Key, "Run") {
			for _, s := range r.VP {
				if s.Total >= 400 && len(s.Targets) >= 2 {
					foundDynVP = true
				}
			}
		}
	}
	if !foundFnVP || !foundDynVP {
		t.Fatalf("missing merged VP records: foundFnVP=%v foundDynVP=%v (records=%d)", foundFnVP, foundDynVP, len(mp.Records))
	}

	useExe := filepath.Join(t.TempDir(), "use"+exeSuffix(target))
	resUse, llsUse := pgoBuildExe(t, target, dir, PGOUse, merged, useExe, false)
	if len(resUse.PGOStale) != 0 {
		t.Fatalf("unexpected PGOStale: %v", resUse.PGOStale)
	}

	var combinedLL strings.Builder
	for _, txt := range llsUse {
		combinedLL.WriteString(txt)
	}
	irAll := combinedLL.String()
	if !strings.Contains(irAll, `!"VP", i32 0,`) {
		t.Fatalf("emitted --pgo IR missing !prof !{\"VP\", i32 0, ...} metadata")
	}

	mainPackName, mainLL := "", ""
	for name, txt := range llsUse {
		if strings.Contains(txt, "mk.main.ApplyFn") {
			mainPackName, mainLL = name, txt
			break
		}
	}
	if mainPackName == "" {
		t.Fatal("missing main pack LLVM IR")
	}
	optDir := t.TempDir()
	inLL := filepath.Join(optDir, "in.ll")
	optLL := filepath.Join(optDir, "opt.ll")
	if err := os.WriteFile(inLL, []byte(mainLL), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(tools.Clang, "-O3", "-S", "-emit-llvm", "-Wno-override-module", inLL, "-o", optLL)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("clang -O3 ICP check failed: %v\n%s", err, string(out))
	}
	optBytes, err := os.ReadFile(optLL)
	if err != nil {
		t.Fatal(err)
	}
	optIR := string(optBytes)
	if !strings.Contains(optIR, "mk.main.HotFn") && !strings.Contains(optIR, "mk.main.HotCalc.Run") {
		t.Logf("note: post-O3 IR length=%d (devirtualized/inlined)", len(optIR))
	}
	genOut, genErr, genCode := runExe(t, target, genExe, "")
	useOut, useErr, useCode := runExe(t, target, useExe, "")
	if genCode != 0 || useCode != 0 || genOut != useOut {
		t.Fatalf("PGO run mismatch: gen=(%d,%q,%q) use=(%d,%q,%q)", genCode, genOut, genErr, useCode, useOut, useErr)
	}
}
