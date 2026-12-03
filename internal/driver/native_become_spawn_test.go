// Why: the native backend compiles a function that ends in a become, a
// function a scope spawns and the thunk the spawn makes, each with its own
// line table and unwind data. A panic in a callee reached by become must
// report the file:line LLVM's build reports, a symbolizer must map those
// functions' code to their statements (CodeView and a PDB on Windows, DWARF
// on Linux), and an unwinder stopped at a tail call's jump must find the
// caller.
//
// What: TestNativeBecomeSpawnPanicSite and TestNativeBecomeSpawnLineRows.
//
// How: bsProgram's argument picks a run that ends normally, one that panics
// in Leaf reached through two becomes, and one that panics in a spawned
// Work. The panic test builds it with each backend for the host (and for
// x86_64-linux under MK_LINUX=1), runs each mode and compares stdout,
// stderr and the status. The line test builds it
// natively for x86_64-linux (not run: ld.lld keeps DWARF in a dev link) and,
// on a Windows host, for x86_64-windows, linking that build's own objects
// again with a PDB (a dev link writes none). It disassembles each main
// function and maps every instruction to its line with llvm-symbolizer:
// each function's lines lie within its body and cover its statements, each
// tail jump and panic call is on its statement's line, and each first byte
// on the declaration (the thunk's on its spawn). Every exit after a `leave`
// is ret, jmp rel32 or a REX.W jmp (the Win64 unwinder's epilogue forms),
// and on Linux the .eh_frame row there is CFA = RSP + 8.

package driver

import (
	"context"
	"debug/pe"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"mk/internal/toolchain"
	"mk/internal/types"
)

const bsProgram = `import std.atomic

Leaf(xs: []int, n: int, i: int): int {
    return xs[i] + n
}

Walk(xs: []int, n: int, i: int): int {
    if n == 0 {
        become Leaf(xs, n, i)
    }
    become Walk(xs, n - 1, i + 1)
}

Hop(xs: []int, n: int, i: int): int {
    f := Walk
    become f(xs, n, i)
}

Work(xs: []int, i: int, sum: &atomic.AtomicInt) {
    v := xs[i]
    _ = sum.Add(i64(v))
}

export Main(sys: &System): WriteError!void {
    xs := [1, 2, 3]
    mode := sys.args[1]
    var n := 2
    var at := 1
    if mode == "become" {
        n = 5
    }
    if mode == "spawn" {
        at = 9
    }
    r := Hop(xs[..], n, 0)
    sum := atomic.AtomicInt.New(0)
    scope s := sys.io.Scope() {
        s.go Work(xs[..], at, &sum)
    }
    try sys.Print("{r} {s}\n", (r, s: sum.Load()))
}
`

// bsSpawnLine is the line of bsProgram's s.go, where its thunk is declared.
const bsSpawnLine = 38

// bsFuncs is, per main function of bsProgram, its declaration's line, its
// closing brace's and the statement lines its code must cover.
var bsFuncs = map[string]struct {
	decl, last int
	stmts      []int
}{
	"main.Leaf":    {3, 5, []int{4}},
	"main.Walk":    {7, 12, []int{8, 9, 11}},
	"main.Hop":     {14, 17, []int{15, 16}},
	"main.Work":    {19, 22, []int{20, 21}},
	"main.Main":    {24, 41, []int{25, 26, 27, 28, 29, 30, 32, 33, 35, 36, 37, 38, 40}},
	"main.Work.go": {bsSpawnLine, bsSpawnLine, nil},
}

// bsBuild builds cfg into out and returns the executable and the packs'
// events.
func bsBuild(t *testing.T, cfg Config, out string) (string, types.Target, []PackEvent) {
	t.Helper()
	var mu sync.Mutex
	var events []PackEvent
	cfg.TestHooks.OnPack = func(ev PackEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}
	s, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r, paths, err := s.Build(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Report.Diags) > 0 || len(paths) != 1 {
		skipKnownBlockers(t, r)
		t.Fatalf("build %s: %d paths\n%s", s.cfg.Target.Name, len(paths), r.Report.Text(r.Sources))
	}
	return paths[0], s.cfg.Target, events
}

// bsMainNative fails unless the native backend emitted every pack of
// package main (std packs whose intrinsics it lacks fall back, as designed).
func bsMainNative(t *testing.T, events []PackEvent) {
	t.Helper()
	n := 0
	for _, ev := range events {
		if !strings.HasPrefix(ev.First, "main.") {
			continue
		}
		if !ev.Native || ev.FallbackReason != "" {
			t.Errorf("pack %s (%s) was not emitted natively: %q", ev.Name, ev.First, ev.FallbackReason)
		}
		n++
	}
	if n == 0 {
		t.Fatalf("no pack of package main among %+v", events)
	}
}

// TestNativeBecomeSpawnPanicSite: a panic in Leaf, reached from Hop through
// a become of a fn value and a direct become, and a panic in a spawned Work
// print the same position, backtrace and status from the native build as
// from LLVM's: on the host, and on x86_64-linux under MK_LINUX=1.
func TestNativeBecomeSpawnPanicSite(t *testing.T) {
	tools := needTools(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "main.mk")
	if err := os.WriteFile(src, []byte(bsProgram), 0o644); err != nil {
		t.Fatal(err)
	}
	targets := []types.Target{HostTarget()}
	if HostTarget().OS == types.OSWindows {
		targets = append(targets, types.X86_64Linux)
	}
	for _, target := range targets {
		t.Run(target.Name, func(t *testing.T) {
			if target.OS != HostTarget().OS && !linuxRun() {
				t.Skip(linuxOff)
			}
			bsPanicSite(t, tools, src, target)
		})
	}
}

// bsPanicSite builds src for target with each backend and compares the
// runs of every mode.
func bsPanicSite(t *testing.T, tools *toolchain.Tools, src string, target types.Target) {
	t.Helper()
	modes := []string{"ok", "become", "spawn"}
	got := map[BackendMode][]string{}
	for _, be := range []BackendMode{BackendLLVM, BackendNative} {
		out := filepath.Join(t.TempDir(), "main"+exeSuffix(target))
		exe, _, events := bsBuild(t, Config{Root: src, Target: target, Tools: tools, NoCache: true, Backend: be}, out)
		if be == BackendNative {
			bsMainNative(t, events)
		}
		for _, m := range modes {
			o, e, code := runExe(t, target, exe, "", m)
			got[be] = append(got[be], fmt.Sprintf("%s: status %d\nstdout:\n%s\nstderr:\n%s", m, code, o, strings.ReplaceAll(e, "\r", "")))
		}
	}
	for i, m := range modes {
		if l, n := got[BackendLLVM][i], got[BackendNative][i]; l != n {
			t.Errorf("mode %s: native\n%s\nLLVM\n%s", m, n, l)
		}
	}
	for i, want := range []string{
		"ok: status 0\nstdout:\n3 2\n",
		"become: status 101\nstdout:\n\nstderr:\npanic: bounds at main.mk:4:12\nbacktrace:\n  Leaf (main.mk)\n  Main (main.mk)\n",
		"spawn: status 101\nstdout:\n\nstderr:\npanic: bounds at main.mk:20:10\nbacktrace:\n  Work (main.mk)\n",
	} {
		if target.OS != types.OSWindows {
			// The backtrace is held to LLVM's above; the literal frames
			// are the Windows build's.
			want, _, _ = strings.Cut(want, "backtrace:\n")
		}
		if g := got[BackendNative][i]; !strings.HasPrefix(g, want) {
			t.Errorf("native %s, want it to begin\n%s", g, want)
		}
	}
}

// bsTool runs one of the LLVM tools next to clang.
func bsTool(t *testing.T, bin, name, stdin string, args ...string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	cmd := exec.Command(filepath.Join(bin, name), args...)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %q: %v\n%s", name, args, err, out)
	}
	return strings.ReplaceAll(string(out), "\r", "")
}

// bsFn is a function of the image: its name without the "mk." prefix and
// its address range.
type bsFn struct {
	name   string
	lo, hi uint64
}

// bsImageFuncs lists the image's functions: from llvm-nm on ELF, from the
// PDB's procedure records and the section table on COFF.
func bsImageFuncs(t *testing.T, bin, exe, pdb string) []bsFn {
	t.Helper()
	var fns []bsFn
	if pdb == "" {
		for _, ln := range strings.Split(bsTool(t, bin, "llvm-nm", "", "-S", "--defined-only", exe), "\n") {
			f := strings.Fields(ln)
			if len(f) != 4 || (f[2] != "t" && f[2] != "T") {
				continue
			}
			lo, err1 := strconv.ParseUint(f[0], 16, 64)
			n, err2 := strconv.ParseUint(f[1], 16, 64)
			if err1 == nil && err2 == nil && n > 0 {
				fns = append(fns, bsFn{strings.TrimPrefix(f[3], "mk."), lo, lo + n})
			}
		}
		return fns
	}
	f, err := pe.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	oh, ok := f.OptionalHeader.(*pe.OptionalHeader64)
	if !ok {
		t.Fatal("not a PE32+ image")
	}
	out := bsTool(t, bin, "llvm-pdbutil", "", "dump", "-symbols", pdb)
	re := regexp.MustCompile("S_[GL]PROC32 \\[size = \\d+\\] `([^`]+)`\\s*\\n\\s*parent = \\d+, end = \\d+, addr = (\\d+):(\\d+), code size = (\\d+)")
	for _, m := range re.FindAllStringSubmatch(out, -1) {
		sec, _ := strconv.Atoi(m[2])
		off, _ := strconv.ParseUint(m[3], 10, 64)
		n, _ := strconv.ParseUint(m[4], 10, 64)
		if sec < 1 || sec > len(f.Sections) {
			t.Fatalf("procedure %s in section %d", m[1], sec)
		}
		lo := oh.ImageBase + uint64(f.Sections[sec-1].VirtualAddress) + off
		fns = append(fns, bsFn{strings.TrimPrefix(m[1], "mk."), lo, lo + n})
	}
	return fns
}

// bsIns is one instruction of a disassembly.
type bsIns struct {
	addr     uint64
	bytes    []byte
	mnemonic string
	operands string
}

// bsDisasm disassembles fn's range of exe.
func bsDisasm(t *testing.T, bin, exe string, fn bsFn) []bsIns {
	t.Helper()
	out := bsTool(t, bin, "llvm-objdump", "", "-d", fmt.Sprintf("--start-address=%#x", fn.lo), fmt.Sprintf("--stop-address=%#x", fn.hi), exe)
	var ins []bsIns
	for _, ln := range strings.Split(out, "\n") {
		parts := strings.Split(ln, "\t")
		head := strings.SplitN(parts[0], ":", 2)
		if len(parts) < 2 || len(head) != 2 {
			continue
		}
		a, err := strconv.ParseUint(strings.TrimSpace(head[0]), 16, 64)
		if err != nil || a < fn.lo || a >= fn.hi {
			continue
		}
		var bs []byte
		for _, h := range strings.Fields(head[1]) {
			v, err := strconv.ParseUint(h, 16, 8)
			if err != nil {
				bs = nil
				break
			}
			bs = append(bs, byte(v))
		}
		if len(bs) == 0 {
			continue
		}
		in := bsIns{addr: a, bytes: bs, mnemonic: strings.TrimSpace(parts[1])}
		if len(parts) > 2 {
			in.operands = strings.TrimSpace(strings.Join(parts[2:], " "))
		}
		ins = append(ins, in)
	}
	if len(ins) == 0 {
		t.Fatalf("no instruction of %s in %s:\n%s", fn.name, exe, out)
	}
	return ins
}

// bsTargetRe is a direct call's or jump's target in llvm-objdump's operands.
var bsTargetRe = regexp.MustCompile(`^0x([0-9a-f]+)`)

// bsLoc is where llvm-symbolizer puts an address.
type bsLoc struct {
	fn   string
	file string
	line int
}

// bsSymbolize maps each address to its function and line.
func bsSymbolize(t *testing.T, bin, exe string, addrs []uint64) []bsLoc {
	t.Helper()
	var in strings.Builder
	for _, a := range addrs {
		fmt.Fprintf(&in, "%#x\n", a)
	}
	out := bsTool(t, bin, "llvm-symbolizer", in.String(), "--obj="+exe, "--output-style=JSON", "--no-inlines")
	var locs []bsLoc
	dec := json.NewDecoder(strings.NewReader(out))
	for dec.More() {
		var r struct {
			Symbol []struct {
				FunctionName, FileName string
				Line                   int
			}
		}
		if err := dec.Decode(&r); err != nil {
			t.Fatalf("llvm-symbolizer output: %v\n%s", err, out)
		}
		l := bsLoc{fn: "?", file: "?"}
		if len(r.Symbol) > 0 {
			s := r.Symbol[0]
			l = bsLoc{fn: strings.TrimPrefix(s.FunctionName, "mk."), file: filepath.Base(strings.ReplaceAll(s.FileName, `\`, "/")), line: s.Line}
		}
		locs = append(locs, l)
	}
	if len(locs) != len(addrs) {
		t.Fatalf("llvm-symbolizer gave %d locations for %d addresses", len(locs), len(addrs))
	}
	return locs
}

// TestNativeBecomeSpawnLineRows: in the native build of bsProgram every
// main function, the becomes' and the spawn's included, maps each
// instruction to a line of its own body, covers its statements, puts its
// tail jumps, panic calls and calls on their statements' lines and its first
// byte on its declaration; every exit is an unwinder's epilogue form, and
// on Linux .eh_frame's row at the exit is CFA = RSP + 8.
func TestNativeBecomeSpawnLineRows(t *testing.T) {
	tools := needTools(t)
	bin := filepath.Dir(tools.Clang)
	dir := t.TempDir()
	src := filepath.Join(dir, "main.mk")
	if err := os.WriteFile(src, []byte(bsProgram), 0o644); err != nil {
		t.Fatal(err)
	}
	targets := []types.Target{types.X86_64Linux}
	if runtime.GOOS == "windows" {
		targets = append(targets, types.X86_64Windows)
	}
	for _, target := range targets {
		t.Run(target.Name, func(t *testing.T) {
			work := t.TempDir()
			cfg := Config{Root: src, Target: target, Tools: tools, NoCache: true, Backend: BackendNative}
			var mu sync.Mutex
			var job toolchain.LinkJob
			if target.OS == types.OSWindows {
				// The link's inputs live in the build's work directory, which
				// is gone after it: keep copies for the link with a PDB.
				keep := func(kind string, paths []string) []string {
					var out []string
					for i, p := range paths {
						dst := filepath.Join(work, kind, fmt.Sprintf("%03d", i), filepath.Base(p))
						b, err := os.ReadFile(p)
						if err == nil {
							err = os.MkdirAll(filepath.Dir(dst), 0o755)
						}
						if err == nil {
							err = os.WriteFile(dst, b, 0o644)
						}
						if err != nil {
							t.Errorf("copy %s: %v", p, err)
						}
						out = append(out, dst)
					}
					return out
				}
				cfg.TestHooks.OnLink = func(j toolchain.LinkJob) {
					mu.Lock()
					defer mu.Unlock()
					job = j
					job.Objects, job.Libs, job.Archives = keep("obj", j.Objects), keep("lib", j.Libs), keep("ar", j.Archives)
				}
			}
			exe, _, events := bsBuild(t, cfg, filepath.Join(work, "out", "main"+exeSuffix(target)))
			bsMainNative(t, events)
			pdb := ""
			if target.OS == types.OSWindows {
				mu.Lock()
				job.Output, job.Debug = filepath.Join(work, "dbg", "main.exe"), true
				mu.Unlock()
				if err := os.MkdirAll(filepath.Dir(job.Output), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := tools.Link(context.Background(), job); err != nil {
					t.Fatalf("link with a PDB: %v", err)
				}
				exe, pdb = job.Output, strings.TrimSuffix(job.Output, ".exe")+".pdb"
			}
			bsCheckImage(t, bin, exe, pdb)
		})
	}
}

// bsCheckImage checks exe's main functions (see TestNativeBecomeSpawnLineRows).
func bsCheckImage(t *testing.T, bin, exe, pdb string) {
	t.Helper()
	all := bsImageFuncs(t, bin, exe, pdb)
	at := func(a uint64) string {
		for _, f := range all {
			if a >= f.lo && a < f.hi {
				if a == f.lo {
					return f.name
				}
				return f.name + "+"
			}
		}
		return "?"
	}
	var tabs map[[2]uint64][]bsCFIRow
	if pdb == "" {
		if runtime.GOOS == "windows" {
			if _, err := os.Stat(filepath.Join(bin, "llvm-dwarfdump.exe")); err != nil {
				t.Skipf("llvm-dwarfdump is not in the Windows LLVM install: %v", err)
			}
		}
		tabs = bsCFI(bsTool(t, bin, "llvm-dwarfdump", "", "--eh-frame", exe))
	}
	seen := map[string]bool{}
	tails := 0
	for _, fn := range all {
		want, ok := bsFuncs[fn.name]
		if !ok {
			continue
		}
		seen[fn.name] = true
		ins := bsDisasm(t, bin, exe, fn)
		addrs := make([]uint64, len(ins))
		for i, in := range ins {
			addrs[i] = in.addr
		}
		locs := bsSymbolize(t, bin, exe, addrs)
		lines := map[int]bool{}
		for i, l := range locs {
			if l.fn != fn.name || l.file != "main.mk" || l.line < want.decl || l.line > want.last {
				t.Errorf("%s+%#x (%s %s) symbolizes to %s %s:%d, outside %s's lines %d to %d",
					fn.name, ins[i].addr-fn.lo, ins[i].mnemonic, ins[i].operands, l.fn, l.file, l.line, fn.name, want.decl, want.last)
			}
			lines[l.line] = true
		}
		if locs[0].line != want.decl {
			t.Errorf("%s's first byte is on line %d, want %d", fn.name, locs[0].line, want.decl)
		}
		for _, s := range want.stmts {
			if !lines[s] {
				t.Errorf("%s has no instruction on its statement's line %d (lines %v)", fn.name, s, slices.Sorted(maps.Keys(lines)))
			}
		}
		for i, in := range ins {
			target := ""
			if m := bsTargetRe.FindStringSubmatch(in.operands); m != nil {
				a, _ := strconv.ParseUint(m[1], 16, 64)
				target = at(a)
			}
			site := fn.name + " " + strings.TrimSuffix(in.mnemonic, "q") + " " + target
			line := locs[i].line
			switch {
			case site == "main.Walk jmp main.Leaf" && line != 9,
				site == "main.Walk jmp main.Walk" && line != 11,
				site == "main.Work.go call main.Work" && line != bsSpawnLine,
				site == "main.Main call main.Hop" && line != 35,
				strings.HasSuffix(site, "PanicAt") && fn.name == "main.Leaf" && line != 4,
				strings.HasSuffix(site, "PanicAt") && fn.name == "main.Work" && line != 20:
				t.Errorf("%s at %s+%#x is on line %d", site, fn.name, in.addr-fn.lo, line)
			}
			if i == 0 || ins[i-1].mnemonic != "leave" {
				continue
			}
			b := in.bytes
			switch {
			case len(b) == 1 && b[0] == 0xC3:
			case len(b) == 5 && b[0] == 0xE9 && (target == "main.Leaf" || target == "main.Walk"):
				tails++
				if line != 9 && line != 11 {
					t.Errorf("%s's tail jump to %s is on line %d", fn.name, target, line)
				}
			case len(b) == 3 && b[0]&0xF8 == 0x48 && b[1] == 0xFF && b[2]&0x38 == 0x20:
				tails++
				if fn.name != "main.Hop" || line != 16 {
					t.Errorf("%s's tail jump through a register is on line %d", fn.name, line)
				}
			default:
				t.Errorf("%s+%#x: exit % x (%s %s) is not ret, jmp rel32 to a tail callee or a REX.W jmp r/m64", fn.name, in.addr-fn.lo, b, in.mnemonic, in.operands)
			}
			if tabs != nil {
				if r, ok := bsCFIAt(tabs, in.addr); !ok || r.cfa != "RSP+8" || strings.Contains(r.regs, "RBP") {
					t.Errorf("%s+%#x: the .eh_frame row at the exit is %+v (covered %v), want CFA=RSP+8 with RBP restored", fn.name, in.addr-fn.lo, r, ok)
				}
			}
		}
	}
	for name := range bsFuncs {
		if !seen[name] {
			t.Errorf("no function %s in %s", name, exe)
		}
	}
	if tails != 3 {
		t.Errorf("%d tail jumps after a leave, want 3 (Walk's two, Hop's one)", tails)
	}
}

// bsCFIRow is one row of llvm-dwarfdump's unwind table.
type bsCFIRow struct {
	addr      uint64
	cfa, regs string
}

// bsCFI reads llvm-dwarfdump --eh-frame output: each FDE's range and rows.
func bsCFI(out string) map[[2]uint64][]bsCFIRow {
	fdeRe := regexp.MustCompile(`FDE cie=[0-9a-f]+ pc=([0-9a-f]+)\.\.\.([0-9a-f]+)`)
	rowRe := regexp.MustCompile(`^\s*0x([0-9a-f]+): CFA=([^:]+)(?:: (.*))?$`)
	tabs := map[[2]uint64][]bsCFIRow{}
	var cur *[2]uint64
	for _, ln := range strings.Split(out, "\n") {
		if m := fdeRe.FindStringSubmatch(ln); m != nil {
			lo, _ := strconv.ParseUint(m[1], 16, 64)
			hi, _ := strconv.ParseUint(m[2], 16, 64)
			cur = &[2]uint64{lo, hi}
			continue
		}
		if strings.Contains(ln, " CIE ") {
			cur = nil
			continue
		}
		if m := rowRe.FindStringSubmatch(ln); m != nil && cur != nil {
			a, _ := strconv.ParseUint(m[1], 16, 64)
			tabs[*cur] = append(tabs[*cur], bsCFIRow{a, m[2], m[3]})
		}
	}
	return tabs
}

// bsCFIAt is the row in effect at addr, and whether an FDE covers addr.
func bsCFIAt(tabs map[[2]uint64][]bsCFIRow, addr uint64) (bsCFIRow, bool) {
	for r, rows := range tabs {
		if addr < r[0] || addr >= r[1] {
			continue
		}
		var in bsCFIRow
		found := false
		for _, row := range rows {
			if row.addr <= addr {
				in, found = row, true
			}
		}
		return in, found
	}
	return bsCFIRow{}, false
}
