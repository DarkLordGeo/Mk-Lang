// Why: clobber_abi("C") must name every register a C callee may change on
// the target, and only registers the function can allocate: a missing one
// lets LLVM keep a value live across the asm in a register the callee
// trashes, and one the function lacks fails instruction selection.
// What: TestClobberABISets, a table over Linux, Windows and
// general-regs-only freestanding builds with and without avx512f or sse2,
// and TestClobberABIWin64SavesXmm, which shows the Win64 set reaches the
// prologue's saves of xmm6 to xmm15.
// How: an asm with clobber_abi("C") is emitted, its constraint string is
// checked register by register, and the module is compiled by clang.

package codegen

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

// regRange is prefix+lo .. prefix+hi.
func regRange(prefix string, lo, hi int) []string {
	var out []string
	for i := lo; i <= hi; i++ {
		out = append(out, prefix+strconv.Itoa(i))
	}
	return out
}

// x87Regs are the x87 stack registers as LLVM names them.
func x87Regs() []string {
	out := []string{"st"}
	for i := 1; i <= 7; i++ {
		out = append(out, "st("+strconv.Itoa(i)+")")
	}
	return out
}

// clobberABIModule emits a pack whose function A runs `nop` with
// clobber_abi("C") and the extra operands ops, compiled with cpu set cpu
// (closed), and returns the module and A's asm constraint string.
func clobberABIModule(t *testing.T, cfg Config, cpu []string, ops func(f *fnb) []mir.AsmOperand) (string, string) {
	t.Helper()
	e := newTestEnv()
	item := e.fn("A", nil, types.Void, 0)
	if len(cpu) > 0 {
		set, bad := types.CPUClosure(types.ArchX64, cpu)
		if bad != "" {
			t.Fatalf("unknown feature %s", bad)
		}
		slices.Sort(set)
		e.items.Get(item).Decl.(*types.FuncDecl).Sig.CPU = set
	}
	f := e.body(item)
	var operands []mir.AsmOperand
	if ops != nil {
		operands = ops(f)
	}
	f.asmBody(mir.Asm{Template: "nop", ClobberABI: "C", Operands: operands}, f.at(2, 1))
	f.ret(f.at(3, 1))
	var b strings.Builder
	if _, err := EmitPack(unitOf(e, []*mir.Body{f.b}), 0, e, cfg, &b); err != nil {
		t.Fatal(err)
	}
	ll := b.String()
	text := fnText(ll, "mk.main.A")
	i := strings.Index(text, `asm sideeffect`)
	if i < 0 {
		t.Fatalf("no asm call in:\n%s", text)
	}
	rest := text[i:]
	j := strings.Index(rest, `", "`)
	k := strings.Index(rest[j+4:], `"`)
	if j < 0 || k < 0 {
		t.Fatalf("no constraint string in:\n%s", rest)
	}
	return ll, rest[j+4 : j+4+k]
}

// TestClobberABISets: the Win64 set holds xmm0 to xmm15 (the upper halves of
// ymm6 to ymm15 are volatile), the x87 and MMX registers and the mask
// registers like the SysV set; with avx512f both sets hold xmm16 to xmm31
// and k0 to k7 as discarded lateouts, without it as clobbers; a
// general-regs-only function names no vector, x87, MMX or mask register,
// and one whose set holds sse2 names xmm0 to xmm15 but no x87 or MMX
// register. A register an operand writes is never named twice. Every
// module compiles at clang -O2 for its triple.
func TestClobberABISets(t *testing.T) {
	t.Parallel()
	gpr := func(win bool) []string {
		r := []string{"rax", "rcx", "rdx", "r8", "r9", "r10", "r11"}
		if !win {
			r = append(r, "rsi", "rdi")
		}
		return r
	}
	lo, hi := regRange("xmm", 0, 15), regRange("xmm", 16, 31)
	masks, mmx := regRange("k", 0, 7), regRange("mm", 0, 7)
	cat := func(ls ...[]string) []string { return slices.Concat(ls...) }
	gro := Config{Target: types.X86_64Freestanding, Profile: types.Release, GeneralRegsOnly: true}
	for _, tc := range []struct {
		name     string
		cfg      Config
		cpu      []string
		lateouts []string // ={r}
		clobbers []string // ~{r}
		absent   []string // named neither way
		ops      func(f *fnb) []mir.AsmOperand
		once     []string // registers named exactly once in the whole string
	}{
		{name: "linux", cfg: Config{Target: types.X86_64Linux, Profile: types.Release},
			lateouts: cat(gpr(false), lo), clobbers: cat(x87Regs(), mmx, masks, hi)},
		{name: "linux-avx512f", cfg: Config{Target: types.X86_64Linux, Profile: types.Release}, cpu: []string{"avx512f"},
			lateouts: cat(gpr(false), lo, hi, masks), clobbers: cat(x87Regs(), mmx)},
		{name: "windows", cfg: Config{Target: types.X86_64Windows, Profile: types.Release},
			lateouts: cat(gpr(true), lo), clobbers: cat(x87Regs(), mmx, masks, hi), absent: []string{"rsi", "rdi"}},
		{name: "windows-avx512f", cfg: Config{Target: types.X86_64Windows, Profile: types.Release}, cpu: []string{"avx512f"},
			lateouts: cat(gpr(true), lo, hi, masks), clobbers: cat(x87Regs(), mmx), absent: []string{"rsi", "rdi"}},
		{name: "windows-dev", cfg: Config{Target: types.X86_64Windows, Profile: types.Dev},
			lateouts: cat(gpr(true), lo), clobbers: cat(x87Regs(), mmx, masks, hi), absent: []string{"rsi", "rdi"}},
		{name: "windows-avx512f-explicit", cfg: Config{Target: types.X86_64Windows, Profile: types.Release}, cpu: []string{"avx512f"},
			ops: func(f *fnb) []mir.AsmOperand {
				a, b := f.local(types.U64), f.local(types.U64)
				f.assign(place(a), use(mir.Imm(types.U64, 0)), f.at(1, 1))
				return []mir.AsmOperand{
					{Kind: mir.AsmInOut, Reg: "xmm7", Explicit: true, In: mir.Copy(place(a)), Out: place(a), Type: types.U64},
					{Kind: mir.AsmLateOut, Reg: "xmm20", Explicit: true, Out: place(b), Type: types.U64},
					{Kind: mir.AsmOut, Reg: "k3", Explicit: true, Out: mir.Place{Local: mir.NoLocal}, Type: types.U16},
				}
			},
			lateouts: cat(gpr(true), regRange("xmm", 0, 6), regRange("xmm", 8, 15), regRange("xmm", 16, 19), regRange("xmm", 21, 31)),
			clobbers: cat(x87Regs(), mmx), once: []string{"xmm7", "xmm20", "k3"}},
		{name: "freestanding-gro", cfg: gro,
			lateouts: gpr(false), absent: cat(lo, hi, x87Regs(), mmx, masks)},
		{name: "freestanding-gro-sse2", cfg: gro, cpu: []string{"sse2"},
			lateouts: cat(gpr(false), lo), absent: cat(hi, x87Regs(), mmx, masks)},
		{name: "freestanding-gro-avx512f", cfg: gro, cpu: []string{"avx512f"},
			lateouts: cat(gpr(false), lo, hi, masks), absent: cat(x87Regs(), mmx)},
		{name: "freestanding", cfg: Config{Target: types.X86_64Freestanding, Profile: types.Release},
			lateouts: cat(gpr(false), lo), clobbers: cat(x87Regs(), mmx, masks, hi)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ll, cons := clobberABIModule(t, tc.cfg, tc.cpu, tc.ops)
			parts := strings.Split(cons, ",")
			has := func(s string) bool { return slices.Contains(parts, s) }
			var noLate, noClob, named, notOnce, twice []string
			for _, r := range tc.lateouts {
				if !has("={"+r+"}") && !has("=&{"+r+"}") {
					noLate = append(noLate, r)
				}
			}
			for _, r := range tc.clobbers {
				if !has("~{" + r + "}") {
					noClob = append(noClob, r)
				}
			}
			for _, r := range tc.absent {
				if strings.Contains(cons, "{"+r+"}") {
					named = append(named, r)
				}
			}
			for _, r := range tc.once {
				if strings.Count(cons, "{"+r+"}") != 1 {
					notOnce = append(notOnce, r)
				}
			}
			seen := map[string]bool{}
			for _, p := range parts {
				if strings.HasPrefix(p, "=") || strings.HasPrefix(p, "~") {
					reg := strings.TrimLeft(p, "=&~")
					if seen[reg] {
						twice = append(twice, reg)
					}
					seen[reg] = true
				}
			}
			for _, bad := range []struct {
				what string
				regs []string
			}{{"no lateout", noLate}, {"no clobber", noClob}, {"named, should not be", named}, {"not named exactly once", notOnce}, {"named twice", twice}} {
				if len(bad.regs) > 0 {
					t.Errorf("%s: %v", bad.what, bad.regs)
				}
			}
			if t.Failed() {
				t.Logf("constraints: %s", cons)
			}
			triple := tc.cfg.Target
			if tc.cfg.GeneralRegsOnly {
				dir := needLLVM(t)
				p := filepath.Join(t.TempDir(), "gro.ll")
				if err := os.WriteFile(p, []byte(ll), 0o644); err != nil {
					t.Fatal(err)
				}
				runTool(t, tool(dir, "clang"), "--target=x86_64-unknown-none-elf", "-c", "-O2", "-Wno-override-module", "-o", p+".o", p)
				return
			}
			clangC(t, triple, t.TempDir(), "abi", ll, "-O2")
		})
	}
}

// TestClobberABIWin64SavesXmm: on Windows an asm with clobber_abi("C")
// makes the function save and restore xmm6 to xmm15, which the Win64 ABI
// keeps across a call only in their low halves, so no 256-bit value lives
// across the asm in ymm6 to ymm15.
func TestClobberABIWin64SavesXmm(t *testing.T) {
	t.Parallel()
	ll, _ := clobberABIModule(t, Config{Target: types.X86_64Windows, Profile: types.Release}, nil, nil)
	dir := needLLVM(t)
	src := filepath.Join(t.TempDir(), "a.ll")
	if err := os.WriteFile(src, []byte(ll), 0o644); err != nil {
		t.Fatal(err)
	}
	s := src + ".s"
	runTool(t, tool(dir, "clang"), "--target="+types.X86_64Windows.LLVMTriple, "-S", "-O2", "-Wno-override-module", "-o", s, src)
	b, err := os.ReadFile(s)
	if err != nil {
		t.Fatal(err)
	}
	xmm := regexp.MustCompile(`%(xmm[0-9]+)\b`)
	saved := map[string]bool{}
	var lines []string
	for _, line := range strings.Split(string(b), "\n") {
		if strings.Contains(line, "movaps") {
			lines = append(lines, strings.TrimSpace(line))
			for _, m := range xmm.FindAllStringSubmatch(line, -1) {
				saved[m[1]] = true
			}
		}
	}
	for _, r := range regRange("xmm", 6, 15) {
		if !saved[r] {
			t.Errorf("mk.main.A saves no %s; its movaps lines:\n%s", r, strings.Join(lines, "\n"))
		}
	}
}
