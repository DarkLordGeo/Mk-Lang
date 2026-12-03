// Why: between an epilogue's `leave` and its exit (ret, or a tail call's
// jump) the frame is gone, and a debugger, a profiler or an exception may
// stop there. The unwind data must say so, or a walk from that instruction
// reads the caller's frame as this function's and loses a frame.
//
// What: TestNativeEpilogueUnwindWin64 (RtlVirtualUnwind from every exit of
// buildTailSpawnUnit's functions, the thunk's included, in the linked
// executable) and TestNativeEpilogueCFIELF (llvm-dwarfdump's .eh_frame rows
// at every exit of the static executable).
//
// How: llvm-objdump finds each `leave` and the instruction after it. On
// Win64 the unwinder knows an epilogue only by its exit instruction (ret,
// jmp rel32 out of the function or to its start, or an indirect jump with
// REX.W), so the probe starts it at the exit with the stack pointer on a
// planted return address and RBP pointing at decoy words: a walk that
// takes the exit for body code reads the decoys. On ELF the row in effect
// at the exit must be CFA = RSP + 8 with RBP restored, and the body's row
// must return after it.

package native

import (
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"mk/internal/types"
)

// epiExit is the exit instruction after an epilogue's `leave`.
type epiExit struct {
	fn    string // the function's symbol
	off   uint64 // the exit's address or offset
	end   uint64 // the address or offset after it
	leave uint64 // the `leave`'s
	bytes []byte
	text  string
}

// findExits reads llvm-objdump -d output (raw bytes shown) and returns the
// instruction after every `leave` in the mk.main. functions.
func findExits(t *testing.T, dis string) []epiExit {
	t.Helper()
	fnRe := regexp.MustCompile(`^[0-9a-f]+ <([^>]+)>:`)
	insRe := regexp.MustCompile(`^\s*([0-9a-f]+):\s+((?:[0-9a-f]{2} )+)\s*(.*)$`)
	type ins struct {
		off   uint64
		bytes []byte
		text  string
	}
	var exits []epiExit
	cur := ""
	var prev *ins
	for _, ln := range strings.Split(strings.ReplaceAll(dis, "\r", ""), "\n") {
		if m := fnRe.FindStringSubmatch(ln); m != nil {
			cur, prev = m[1], nil
			continue
		}
		m := insRe.FindStringSubmatch(ln)
		if m == nil || !strings.HasPrefix(cur, "mk.main.") {
			continue
		}
		off, _ := strconv.ParseUint(m[1], 16, 64)
		var bs []byte
		for _, h := range strings.Fields(m[2]) {
			v, _ := strconv.ParseUint(h, 16, 8)
			bs = append(bs, byte(v))
		}
		in := &ins{off: off, bytes: bs, text: strings.Join(strings.Fields(m[3]), " ")}
		if prev != nil && strings.HasPrefix(prev.text, "leave") {
			exits = append(exits, epiExit{fn: cur, off: in.off, end: in.off + uint64(len(in.bytes)), leave: prev.off, bytes: in.bytes, text: in.text})
		}
		prev = in
	}
	return exits
}

// checkExitForms: every exit is ret, a jmp rel32 or a REX.W jmp through a
// register; it returns how many of each.
func checkExitForms(t *testing.T, exits []epiExit) (rets, direct, indirect int) {
	t.Helper()
	for _, x := range exits {
		b := x.bytes
		switch {
		case len(b) == 1 && b[0] == 0xC3:
			rets++
		case len(b) == 5 && b[0] == 0xE9:
			direct++
		case len(b) == 3 && b[1] == 0xFF && b[2]&0x38 == 0x20 && b[0]&0xF8 == 0x48:
			indirect++
		default:
			t.Errorf("%s+%#x: exit % x (%s) is not ret, jmp rel32 or REX.W jmp r/m64, the forms the Win64 unwinder takes for an epilogue", x.fn, x.off, b, x.text)
		}
	}
	return rets, direct, indirect
}

// ueProbeIR is ue_probe(rip): RtlVirtualUnwind from rip with RSP on a planted
// return address, RBP 64 bytes into a block of decoy words, and RDI and RSI
// set; it returns a mask of what differs from popping the return address
// alone: bit 0 RIP, 1 RSP, 2 RBP, 3 RDI, 4 RSI; 4096 when no function entry
// covers rip.
const ueProbeIR = `
declare ptr @RtlLookupFunctionEntry(i64, ptr, ptr)
declare ptr @RtlVirtualUnwind(i32, i64, i64, ptr, ptr, ptr, ptr, ptr)
@s.u = private constant [1 x i8] c"U"

define internal i64 @ue_bit(ptr %ctx, i64 %off, i64 %want, i64 %bit) nounwind {
  %p = getelementptr inbounds i8, ptr %ctx, i64 %off
  %v = load i64, ptr %p, align 8
  %d = icmp ne i64 %v, %want
  %z = zext i1 %d to i64
  %b = shl i64 %z, %bit
  ret i64 %b
}

define internal void @ue_set(ptr %ctx, i64 %off, i64 %v) nounwind {
  %p = getelementptr inbounds i8, ptr %ctx, i64 %off
  store i64 %v, ptr %p, align 8
  ret void
}

define i64 @ue_probe(i64 %rip) noinline nounwind uwtable {
entry:
  %ctx = alloca [1232 x i8], align 16
  %stk = alloca [4 x i64], align 16
  %decoy = alloca [16 x i64], align 16
  %base = alloca i64, align 8
  %hd = alloca ptr, align 8
  %est = alloca i64, align 8
  call ptr @memset(ptr %ctx, i32 0, i64 1232)
  call ptr @memset(ptr %decoy, i32 85, i64 128)
  store i64 81985529216486895, ptr %stk, align 16
  %sp = ptrtoint ptr %stk to i64
  %dp = getelementptr inbounds i8, ptr %decoy, i64 64
  %fp = ptrtoint ptr %dp to i64
  call void @ue_set(ptr %ctx, i64 152, i64 %sp)
  call void @ue_set(ptr %ctx, i64 160, i64 %fp)
  call void @ue_set(ptr %ctx, i64 168, i64 2459565876494606882)
  call void @ue_set(ptr %ctx, i64 176, i64 4919131752989213764)
  call void @ue_set(ptr %ctx, i64 248, i64 %rip)
  %fe = call ptr @RtlLookupFunctionEntry(i64 %rip, ptr %base, ptr null)
  %nofe = icmp eq ptr %fe, null
  br i1 %nofe, label %lost, label %unwind
lost:
  ret i64 4096
unwind:
  %bv = load i64, ptr %base, align 8
  %h = call ptr @RtlVirtualUnwind(i32 0, i64 %bv, i64 %rip, ptr %fe, ptr %ctx, ptr %hd, ptr %est, ptr null)
  %sp8 = add i64 %sp, 8
  %b0 = call i64 @ue_bit(ptr %ctx, i64 248, i64 81985529216486895, i64 0)
  %b1 = call i64 @ue_bit(ptr %ctx, i64 152, i64 %sp8, i64 1)
  %b2 = call i64 @ue_bit(ptr %ctx, i64 160, i64 %fp, i64 2)
  %b3 = call i64 @ue_bit(ptr %ctx, i64 176, i64 4919131752989213764, i64 3)
  %b4 = call i64 @ue_bit(ptr %ctx, i64 168, i64 2459565876494606882, i64 4)
  %m1 = or i64 %b0, %b1
  %m2 = or i64 %m1, %b2
  %m3 = or i64 %m2, %b3
  %m4 = or i64 %m3, %b4
  ret i64 %m4
}
`

// TestNativeEpilogueUnwindWin64: from every exit of the unit's functions
// and thunk, RtlVirtualUnwind pops only the return address and leaves RBP,
// RDI and RSI as the epilogue restored them.
func TestNativeEpilogueUnwindWin64(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("runs a Windows executable")
	}
	tl := needLLVM(t)
	dir := t.TempDir()
	ts := buildTailSpawnUnit(false)
	objs := tsWritePacks(t, ts, types.X86_64Windows, dir)
	exits := findExits(t, runTool(t, llvmTool(t, tl, "llvm-objdump"), "-d", objs[0]))
	rets, direct, indirect := checkExitForms(t, exits)
	if direct != 2 || indirect != 1 || rets < 6 || len(exits) != rets+3 {
		t.Errorf("exits: %d ret, %d jmp rel32, %d REX.W indirect; want at least 6, 2 (Walk) and 1 (WalkV): %+v", rets, direct, indirect, exits)
	}
	var body strings.Builder
	body.WriteString(`  %r = call i64 @"mk.main.Main"(ptr @ts_scope, i64 0)
  %th = load ptr, ptr @ts_thunk, align 8
  %thv = ptrtoint ptr %th to i64
`)
	declared := map[string]bool{"mk.main.Main": true}
	var decls strings.Builder
	for i, x := range exits {
		fn := "%thv"
		if x.fn != "mk.main.W.go" {
			if !declared[x.fn] {
				declared[x.fn] = true
				fmt.Fprintf(&decls, "declare void @%q()\n", x.fn)
			}
			fmt.Fprintf(&body, "  %%f%d = ptrtoint ptr @%q to i64\n", i, x.fn)
			fn = fmt.Sprintf("%%f%d", i)
		}
		fmt.Fprintf(&body, "  %%rip%d = add i64 %s, %d\n", i, fn, x.off)
		fmt.Fprintf(&body, "  %%m%d = call i64 @ue_probe(i64 %%rip%d)\n", i, i)
		fmt.Fprintf(&body, "  call void @h_write(ptr @s.u, i64 1)\n  call void @ts_word(i64 %d)\n  call void @ts_word(i64 %%m%d)\n  call void @h_write(ptr @s.nl, i64 1)\n", i, i)
	}
	klib := tsKernel32(t, tl.LLVMLib, dir)
	hobj := compileClang(t, tl, types.X86_64Windows, dir, "h", ".ll", tsHarnessWin(body.String())+ueProbeIR+decls.String(), "-O0")
	exe := filepath.Join(dir, "t.exe")
	link := []string{tl.LLDLink, "/entry:mk_start", "/subsystem:console", "/nodefaultlib", "/Brepro", "/out:" + exe}
	runTool(t, append(append(link, objs...), hobj, klib)...)
	out, code := runExeExit(t, exe)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	seen := 0
	for _, ln := range strings.Split(strings.ReplaceAll(out, "\r", ""), "\n") {
		fs := strings.Fields(ln)
		if len(fs) != 3 || fs[0] != "U" {
			continue
		}
		i, err1 := strconv.Atoi(fs[1])
		m, err2 := strconv.ParseUint(fs[2], 10, 64)
		if err1 != nil || err2 != nil || i < 0 || i >= len(exits) {
			t.Fatalf("probe line %q", ln)
		}
		seen++
		if m != 0 {
			x := exits[i]
			t.Errorf("%s+%#x (%s, after the leave at %#x): RtlVirtualUnwind gave back the wrong %s", x.fn, x.off, x.text, x.leave, ueMaskString(m))
		}
	}
	if seen != len(exits) {
		t.Fatalf("%d probe results for %d exits:\n%s", seen, len(exits), out)
	}
}

func ueMaskString(m uint64) string {
	if m&4096 != 0 {
		return "frame: no function entry"
	}
	var out []string
	for i, n := range []string{"rip", "rsp", "rbp", "rdi", "rsi"} {
		if m&(1<<i) != 0 {
			out = append(out, n)
		}
	}
	return strings.Join(out, ", ")
}

// cfiRow is one row of llvm-dwarfdump's unwind table: from addr on, the CFA
// rule and the register rules.
type cfiRow struct {
	addr uint64
	cfa  string
	regs string
}

// cfiTables reads llvm-dwarfdump --eh-frame output: each FDE's PC range and
// its rows.
func cfiTables(t *testing.T, out string) map[[2]uint64][]cfiRow {
	t.Helper()
	fdeRe := regexp.MustCompile(`FDE cie=[0-9a-f]+ pc=([0-9a-f]+)\.\.\.([0-9a-f]+)`)
	rowRe := regexp.MustCompile(`^\s*0x([0-9a-f]+): CFA=([^:]+)(?:: (.*))?$`)
	tabs := map[[2]uint64][]cfiRow{}
	var cur *[2]uint64
	for _, ln := range strings.Split(strings.ReplaceAll(out, "\r", ""), "\n") {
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
			tabs[*cur] = append(tabs[*cur], cfiRow{addr: a, cfa: m[2], regs: m[3]})
		}
	}
	return tabs
}

// rowAt is the row in effect at addr, and whether an FDE covers addr.
func rowAt(tabs map[[2]uint64][]cfiRow, addr uint64) (cfiRow, bool) {
	for r, rows := range tabs {
		if addr < r[0] || addr >= r[1] {
			continue
		}
		var in cfiRow
		found := false
		for _, row := range rows {
			if row.addr <= addr {
				in, found = row, true
			}
		}
		return in, found
	}
	return cfiRow{}, false
}

// TestNativeEpilogueCFIELF: in the static executable the .eh_frame row at
// every `leave` is the body's (CFA = RBP + 16, RBP saved at CFA - 16), at
// the exit after it CFA = RSP + 8 with no rule for RBP, and right after an
// exit that is not the function's end the body's row again.
func TestNativeEpilogueCFIELF(t *testing.T) {
	t.Parallel()
	tl := needLLVM(t)
	exe := tsLinkELF(t, buildTailSpawnUnit(false))
	exits := findExits(t, runTool(t, llvmTool(t, tl, "llvm-objdump"), "-d", exe))
	rets, direct, indirect := checkExitForms(t, exits)
	if direct != 2 || indirect != 1 || rets < 6 || len(exits) != rets+3 {
		t.Errorf("exits: %d ret, %d jmp rel32, %d REX.W indirect; want at least 6, 2 (Walk) and 1 (WalkV): %+v", rets, direct, indirect, exits)
	}
	tabs := cfiTables(t, runTool(t, llvmTool(t, tl, "llvm-dwarfdump"), "--eh-frame", exe))
	body := func(r cfiRow) bool { return r.cfa == "RBP+16" && strings.Contains(r.regs, "RBP=[CFA-16]") }
	for _, x := range exits {
		if r, ok := rowAt(tabs, x.leave); !ok || !body(r) {
			t.Errorf("%s: at the leave %#x the row is %+v (covered %v), want the body's CFA=RBP+16, RBP=[CFA-16]", x.fn, x.leave, r, ok)
		}
		if r, ok := rowAt(tabs, x.off); !ok || r.cfa != "RSP+8" || strings.Contains(r.regs, "RBP") {
			t.Errorf("%s: at the exit %#x (%s) the row is %+v (covered %v), want CFA=RSP+8 with RBP restored", x.fn, x.off, x.text, r, ok)
		}
		var hi uint64
		for rg := range tabs {
			if x.off >= rg[0] && x.off < rg[1] {
				hi = rg[1]
			}
		}
		if x.end < hi {
			if r, _ := rowAt(tabs, x.end); !body(r) {
				t.Errorf("%s: after the exit, at %#x, the row is %+v, want the body's again", x.fn, x.end, r)
			}
		}
	}
	if len(exits) == 0 {
		t.Fatal("no epilogue found")
	}
}
