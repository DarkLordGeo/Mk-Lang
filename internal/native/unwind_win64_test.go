// Why: on Win64 RDI and RSI are callee-saved, and the native backend uses
// both as scratch registers, so every function saves them. A walk by
// RtlVirtualUnwind (the panic backtrace, the fault handler, any SEH unwind
// through a native frame) restores a caller's non-volatile registers only
// from what the function's UNWIND_INFO records; a save it does not record
// leaves the caller with the callee's scratch values.
//
// What: TestNativeWin64UnwindRestoresNonvolatile (executed: RtlVirtualUnwind
// through one, two and three native frames of several frame shapes must give
// back the asm caller's every non-volatile register, stack pointer and return
// address) and TestNativeWin64UnwindInfoMatchesPrologue (structural: each
// unwind code ends where its prologue instruction ends, and the prologue
// saves RBP, RDI and RSI).
//
// How: a hand-written asm caller with its own .seh_ unwind data loads a
// sentinel into RBX, RBP, RSI, RDI and R12-R15 and calls a native entry
// function. The innermost native function copies a struct (through RDI and
// RSI) and calls a clang-built probe, which captures its own context and
// unwinds frame by frame until it is back in the caller, then compares that
// context with the sentinels. The caller also records its registers after the
// call returns, which checks the epilogue's restores.

package native

import (
	"debug/pe"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

// uwRegs are the registers the caller fills with sentinels, with their
// offsets in CONTEXT.
var uwRegs = []struct {
	name string
	off  int
}{
	{"rbx", 0x90}, {"rbp", 0xA0}, {"rsi", 0xA8}, {"rdi", 0xB0},
	{"r12", 0xD8}, {"r13", 0xE0}, {"r14", 0xE8}, {"r15", 0xF0},
}

func uwSentinel(i int) uint64 { return 0x0BB0_0000_0000_0B00 + uint64(i+1)*0x1_0001 }

// uwCase is one native call chain: entry is the function the asm caller
// calls; frames is how many native frames sit between it and the probe.
type uwCase struct {
	name   string
	entry  string
	frames int
}

// buildUnwindUnit returns the native unit of every case.
func buildUnwindUnit() (*testEnv, *Unit, []uwCase) {
	e := newTestEnv()
	probe := e.fn("uw_probe", []types.TypeID{types.I64}, types.I64, 0)
	e.items.Get(probe).Decl.(*types.FuncDecl).Sig.Extern = true
	var bodies []*mir.Body
	var cases []uwCase

	structOf := func(name string, n int) types.TypeID {
		fs := make([]types.TypeID, n)
		for i := range fs {
			fs[i] = types.I64
		}
		return e.structT(name, fs...)
	}
	field := func(f *fnb, l mir.LocalID, j uint32) mir.Place {
		return f.b.Place(l, mir.Projection{Kind: mir.ProjField, A: j, Type: types.I64})
	}
	fill := func(f *fnb, st types.TypeID, n int, sp mir.SpanID) mir.LocalID {
		ops := make([]mir.Operand, n)
		for i := range ops {
			ops[i] = mir.Imm(types.I64, uint64(i+1))
		}
		l := f.local(st)
		f.assign(place(l), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(st).Item, Ops: f.b.AddOperands(ops...)}, sp)
		return l
	}
	call := func(f *fnb, callee types.ItemID, res types.TypeID, sp mir.SpanID, args ...mir.Arg) mir.LocalID {
		r := f.local(res)
		after := f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: callee}},
			Args:   f.b.AddArgs(args...), Dest: place(r), Target: after, Span: sp})
		f.cur = after
		return r
	}
	imm := func(v uint64) mir.Arg { return mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(types.I64, v)} }
	// leaf copies a struct of n i64s (through RDI and RSI), calls the probe
	// with depth and returns the probe's mask plus field 0 of the copy minus 1.
	leaf := func(name string, n, depth int, params []types.TypeID) types.ItemID {
		st := structOf(name+"T", n)
		id := e.fn(name, params, types.I64, 0)
		f := e.body(id)
		sp := f.at(uint32(len(bodies)+1), 1)
		a := fill(f, st, n, sp)
		b := f.local(st)
		f.assign(place(b), use(mir.Copy(place(a))), sp)
		r := call(f, probe, types.I64, sp, imm(uint64(depth)))
		x := f.local(types.I64)
		f.assign(place(x), bin(mir.Add, mir.Copy(place(r)), mir.Copy(field(f, b, 0))), sp)
		f.assign(place(0), bin(mir.Sub, mir.Copy(place(x)), mir.Imm(types.I64, 1)), sp)
		f.ret(sp)
		bodies = append(bodies, f.b)
		return id
	}
	// wrap calls inner with args and returns its result.
	wrap := func(name string, inner types.ItemID, args ...mir.Arg) types.ItemID {
		id := e.fn(name, nil, types.I64, 0)
		f := e.body(id)
		sp := f.at(uint32(len(bodies)+1), 1)
		r := call(f, inner, types.I64, sp, args...)
		f.assign(place(0), use(mir.Copy(place(r))), sp)
		f.ret(sp)
		bodies = append(bodies, f.b)
		return id
	}
	add := func(name string, id types.ItemID, frames int) {
		cases = append(cases, uwCase{name: name, entry: "mk." + e.items.Get(id).Key.String(), frames: frames})
	}

	// One native frame: a small frame (sub rsp, imm8), a frame over 127
	// bytes (imm32) and a frame over a page (__chkstk).
	add("small", leaf("UwSmall", 3, 1, nil), 1)
	add("imm32", leaf("UwImm32", 40, 1, nil), 1)
	add("chkstk", leaf("UwChkstk", 700, 1, nil), 1)

	// Two native frames, the inner one taking register, stack and
	// by-reference aggregate arguments, which it homes before the copy.
	s40 := structOf("UwS40", 5)
	params := []types.TypeID{types.I64, types.I64, types.I64, types.I64, types.I64, types.I64, s40}
	inner := leaf("UwParams", 5, 2, params)
	pid := e.fn("UwParamsEntry", nil, types.I64, 0)
	pf := e.body(pid)
	psp := pf.at(50, 1)
	agg := fill(pf, s40, 5, psp)
	pr := call(pf, inner, types.I64, psp, imm(1), imm(2), imm(3), imm(4), imm(5), imm(6), mir.Arg{Mode: mir.ArgMove, Operand: mir.Move(place(agg))})
	pf.assign(place(0), use(mir.Copy(place(pr))), psp)
	pf.ret(psp)
	bodies = append(bodies, pf.b)
	add("params", pid, 2)

	// Two native frames, the inner one returning a struct through sret.
	s24 := structOf("UwS24", 3)
	sid := e.fn("UwSret", nil, s24, 0)
	sf := e.body(sid)
	ssp := sf.at(60, 1)
	sa := fill(sf, s24, 3, ssp)
	sb := sf.local(s24)
	sf.assign(place(sb), use(mir.Copy(place(sa))), ssp)
	sm := call(sf, probe, types.I64, ssp, imm(2))
	sf.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(s24).Item,
		Ops: sf.b.AddOperands(mir.Copy(place(sm)), mir.Copy(field(sf, sb, 1)), mir.Copy(field(sf, sb, 2)))}, ssp)
	sf.ret(ssp)
	bodies = append(bodies, sf.b)
	eid := e.fn("UwSretEntry", nil, types.I64, 0)
	ef := e.body(eid)
	esp := ef.at(61, 1)
	er := call(ef, sid, s24, esp)
	ef.assign(place(0), use(mir.Copy(field(ef, er, 0))), esp)
	ef.ret(esp)
	bodies = append(bodies, ef.b)
	add("sret", eid, 2)

	// Three native frames.
	add("nested3", wrap("UwNest3", wrap("UwNest2", leaf("UwNest1", 6, 3, nil))), 3)

	return e, unitOf(e, bodies, probe), cases
}

// uwHarnessIR is the caller side: one asm caller per case, the probe, and
// h_main, which prints "<case> <unwind mask> <return mask>" per case.
func uwHarnessIR(cases []uwCase) string {
	var b strings.Builder
	b.WriteString(`
@uw_sp = global i64 0, align 8
@uw_expect_ret = global i64 0, align 8
@uw_after = global [8 x i64] zeroinitializer, align 8
@s.sp = private constant [1 x i8] c" "
declare void @RtlCaptureContext(ptr)
declare ptr @RtlLookupFunctionEntry(i64, ptr, ptr)
declare ptr @RtlVirtualUnwind(i32, i64, i64, ptr, ptr, ptr, ptr, ptr)
`)
	for i, c := range cases {
		fmt.Fprintf(&b, "@s.case%d = private constant [%d x i8] c\"%s\"\n", i, len(c.name), c.name)
		fmt.Fprintf(&b, "declare i64 @uw_call_%s()\n", c.name)
		var asm []string
		asm = append(asm, ".text", ".intel_syntax noprefix", ".globl uw_call_"+c.name,
			".def uw_call_"+c.name+"; .scl 2; .type 32; .endef", ".seh_proc uw_call_"+c.name, "uw_call_"+c.name+":")
		for _, r := range uwRegs {
			asm = append(asm, "push "+r.name, ".seh_pushreg "+r.name)
		}
		asm = append(asm, "sub rsp, 40", ".seh_stackalloc 40", ".seh_endprologue")
		for i, r := range uwRegs {
			asm = append(asm, fmt.Sprintf("movabs %s, %d", r.name, uwSentinel(i)))
		}
		asm = append(asm, "lea rax, [rip + uw_ret_"+c.name+"]", "mov qword ptr [rip + uw_expect_ret], rax",
			"mov qword ptr [rip + uw_sp], rsp", "call "+c.entry, "uw_ret_"+c.name+":")
		for i, r := range uwRegs {
			asm = append(asm, fmt.Sprintf("mov qword ptr [rip + uw_after + %d], %s", 8*i, r.name))
		}
		asm = append(asm, "add rsp, 40")
		for i := len(uwRegs) - 1; i >= 0; i-- {
			asm = append(asm, "pop "+uwRegs[i].name)
		}
		asm = append(asm, "ret", ".seh_endproc", ".att_syntax prefix")
		for _, l := range asm {
			fmt.Fprintf(&b, "module asm %q\n", l)
		}
	}

	// uw_probe(n): unwind its own frame and n native frames, then return a
	// mask of what differs from the caller: bit 0 the return address, bit 1
	// the stack pointer, bits 2.. the registers of uwRegs; 4096|i when frame
	// i has no function entry.
	b.WriteString(`
define i64 @uw_probe(i64 %n) uwtable noinline {
entry:
  %ctx = alloca [1232 x i8], align 16
  %base = alloca i64, align 8
  %hd = alloca ptr, align 8
  %est = alloca i64, align 8
  %i = alloca i64, align 8
  call void @RtlCaptureContext(ptr %ctx)
  store i64 0, ptr %i, align 8
  %pr = getelementptr inbounds i8, ptr %ctx, i64 248
  br label %loop
loop:
  %iv = load i64, ptr %i, align 8
  %rip = load i64, ptr %pr, align 8
  %fe = call ptr @RtlLookupFunctionEntry(i64 %rip, ptr %base, ptr null)
  %nofe = icmp eq ptr %fe, null
  br i1 %nofe, label %lost, label %step
lost:
  %lv = or i64 %iv, 4096
  ret i64 %lv
step:
  %bv = load i64, ptr %base, align 8
  %h = call ptr @RtlVirtualUnwind(i32 0, i64 %bv, i64 %rip, ptr %fe, ptr %ctx, ptr %hd, ptr %est, ptr null)
  %in = add i64 %iv, 1
  store i64 %in, ptr %i, align 8
  %more = icmp ule i64 %in, %n
  br i1 %more, label %loop, label %check
check:
  %rip2 = load i64, ptr %pr, align 8
  %er = load i64, ptr @uw_expect_ret, align 8
  %d0 = icmp ne i64 %rip2, %er
  %m0 = zext i1 %d0 to i64
  %psp = getelementptr inbounds i8, ptr %ctx, i64 152
  %sp = load i64, ptr %psp, align 8
  %esp = load i64, ptr @uw_sp, align 8
  %d1 = icmp ne i64 %sp, %esp
  %z1 = zext i1 %d1 to i64
  %b1 = shl i64 %z1, 1
  %m1 = or i64 %m0, %b1
`)
	prev := "%m1"
	for i, r := range uwRegs {
		fmt.Fprintf(&b, "  %%p%d = getelementptr inbounds i8, ptr %%ctx, i64 %d\n", i, r.off)
		fmt.Fprintf(&b, "  %%v%d = load i64, ptr %%p%d, align 8\n", i, i)
		fmt.Fprintf(&b, "  %%d%dr = icmp ne i64 %%v%d, %d\n", i, i, uwSentinel(i))
		fmt.Fprintf(&b, "  %%z%dr = zext i1 %%d%dr to i64\n", i, i)
		fmt.Fprintf(&b, "  %%b%dr = shl i64 %%z%dr, %d\n", i, i, i+2)
		fmt.Fprintf(&b, "  %%m%dr = or i64 %s, %%b%dr\n", i, prev, i)
		prev = fmt.Sprintf("%%m%dr", i)
	}
	fmt.Fprintf(&b, "  ret i64 %s\n}\n", prev)

	// uw_after_mask: bit i when register i was not restored on return.
	b.WriteString("define internal i64 @uw_after_mask() {\nentry:\n")
	prev = "0"
	for i := range uwRegs {
		fmt.Fprintf(&b, "  %%p%d = getelementptr inbounds [8 x i64], ptr @uw_after, i64 0, i64 %d\n", i, i)
		fmt.Fprintf(&b, "  %%v%d = load i64, ptr %%p%d, align 8\n", i, i)
		fmt.Fprintf(&b, "  %%d%d = icmp ne i64 %%v%d, %d\n", i, i, uwSentinel(i))
		fmt.Fprintf(&b, "  %%z%d = zext i1 %%d%d to i64\n", i, i)
		fmt.Fprintf(&b, "  %%b%d = shl i64 %%z%d, %d\n", i, i, i)
		fmt.Fprintf(&b, "  %%m%d = or i64 %s, %%b%d\n", i, prev, i)
		prev = fmt.Sprintf("%%m%d", i)
	}
	fmt.Fprintf(&b, "  ret i64 %s\n}\n", prev)

	b.WriteString("define void @h_main() {\nentry:\n")
	for i, c := range cases {
		fmt.Fprintf(&b, "  call void @h_write(ptr @s.case%d, i64 %d)\n", i, len(c.name))
		fmt.Fprintf(&b, "  call void @h_write(ptr @s.sp, i64 1)\n")
		fmt.Fprintf(&b, "  %%r%d = call i64 @uw_call_%s()\n", i, c.name)
		fmt.Fprintf(&b, "  call void @h_num(i64 %%r%d)\n", i)
		fmt.Fprintf(&b, "  call void @h_write(ptr @s.sp, i64 1)\n")
		fmt.Fprintf(&b, "  %%a%d = call i64 @uw_after_mask()\n", i)
		fmt.Fprintf(&b, "  call void @h_num(i64 %%a%d)\n", i)
		fmt.Fprintf(&b, "  call void @h_write(ptr @s.nl, i64 1)\n")
	}
	b.WriteString("  ret void\n}\n")
	return b.String()
}

// uwMaskString names the bits of an unwind mask.
func uwMaskString(m uint64) string {
	if m&4096 != 0 {
		return fmt.Sprintf("no function entry for frame %d", m&^4096)
	}
	var out []string
	if m&1 != 0 {
		out = append(out, "return address")
	}
	if m&2 != 0 {
		out = append(out, "rsp")
	}
	for i, r := range uwRegs {
		if m&(1<<(i+2)) != 0 {
			out = append(out, r.name)
		}
	}
	return strings.Join(out, ", ")
}

func TestNativeWin64UnwindRestoresNonvolatile(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("Windows COFF native execution test")
	}
	tl := needLLVM(t)
	e, u, cases := buildUnwindUnit()
	dir := t.TempDir()
	packObj := filepath.Join(dir, "uw.o")
	if err := os.WriteFile(packObj, emitPackObj(t, e, u, Config{Target: types.X86_64Windows, Profile: types.Dev}), 0o644); err != nil {
		t.Fatal(err)
	}
	def := filepath.Join(dir, "kernel32.def")
	if err := os.WriteFile(def, []byte("LIBRARY KERNEL32.dll\nEXPORTS\n  ExitProcess\n  GetStdHandle\n  WriteFile\n  RtlCaptureContext\n  RtlLookupFunctionEntry\n  RtlVirtualUnwind\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	klib := filepath.Join(dir, "kernel32.lib")
	runTool(t, tl.LLVMLib, "/def:"+def, "/machine:x64", "/out:"+klib)
	src := nativeHarnessLL + uwHarnessIR(cases) + `
define void @mk_start() noreturn nounwind {
  call void @h_main()
  call void @ExitProcess(i32 0)
  unreachable
}
`
	hobj := compileClang(t, tl, types.X86_64Windows, dir, "uw_h", ".ll", src, "-O0")
	exe := filepath.Join(dir, "uw.exe")
	runTool(t, tl.LLDLink, "/entry:mk_start", "/subsystem:console", "/nodefaultlib", "/Brepro", "/out:"+exe, packObj, hobj, klib)
	out, code := runExeExit(t, exe)
	if code != 0 {
		t.Fatalf("exit %d, output:\n%s", code, out)
	}
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(out, "\r", "")), "\n")
	if len(lines) != len(cases) {
		t.Fatalf("got %d lines, want %d:\n%s", len(lines), len(cases), out)
	}
	for i, c := range cases {
		f := strings.Fields(lines[i])
		if len(f) != 3 || f[0] != c.name {
			t.Errorf("line %d = %q, want %q and two masks", i, lines[i], c.name)
			continue
		}
		um, err1 := strconv.ParseUint(f[1], 10, 64)
		am, err2 := strconv.ParseUint(f[2], 10, 64)
		if err1 != nil || err2 != nil {
			t.Errorf("%s: masks %q", c.name, lines[i])
			continue
		}
		if um != 0 {
			t.Errorf("%s (%d native frames): RtlVirtualUnwind gave back the wrong %s", c.name, c.frames, uwMaskString(um))
		}
		if am != 0 {
			t.Errorf("%s: after the call returned, mask %#x of %v is not the caller's", c.name, am, uwRegs)
		}
	}
}

// Win64 unwind operation codes.
const (
	uwopPushNonvol = 0
	uwopAllocLarge = 1
	uwopAllocSmall = 2
	uwopSetFPReg   = 3
	uwopSaveNonvol = 4
)

func TestNativeWin64UnwindInfoMatchesPrologue(t *testing.T) {
	t.Parallel()
	e, u, _ := buildUnwindUnit()
	obj := emitPackObj(t, e, u, Config{Target: types.X86_64Windows, Profile: types.Dev})
	f, err := pe.NewFile(strings.NewReader(string(obj)))
	if err != nil {
		t.Fatal(err)
	}
	var xdata []byte
	var texts [][]byte
	for _, s := range f.Sections {
		data, err := s.Data()
		if err != nil {
			t.Fatal(err)
		}
		switch s.Name {
		case ".xdata":
			xdata = data
		case ".text":
			texts = append(texts, data)
		}
	}
	if len(xdata) < 4 || len(texts) == 0 {
		t.Fatalf(".xdata %d bytes, %d .text sections", len(xdata), len(texts))
	}
	ver, prolog, count := xdata[0]&7, int(xdata[1]), int(xdata[2])
	frameReg, frameOff := Reg(xdata[3]&15), int32(xdata[3]>>4)*16
	if ver != 1 || frameReg != RBP {
		t.Fatalf("UNWIND_INFO version %d, frame register %d; want 1, RBP", ver, frameReg)
	}
	if len(xdata) < 4+2*count {
		t.Fatalf(".xdata %d bytes for %d codes", len(xdata), count)
	}
	type code struct {
		off  int
		op   byte
		info Reg
	}
	var codes []code
	for i := 0; i < count; i++ {
		c := code{off: int(xdata[4+2*i]), op: xdata[5+2*i] & 15, info: Reg(xdata[5+2*i] >> 4)}
		codes = append(codes, c)
		switch c.op {
		case uwopAllocLarge, uwopSaveNonvol:
			t.Fatalf("code %d: operation %d takes extra slots a shared record cannot size", i, c.op)
		}
	}
	if count == 0 || codes[0].off != prolog {
		t.Fatalf("SizeOfProlog %d, codes %+v: the last code must end the prologue", prolog, codes)
	}
	for ti, text := range texts {
		if len(text) < prolog {
			t.Fatalf("function %d: %d bytes, prologue %d", ti, len(text), prolog)
		}
		// Replay the prologue in instruction order (codes are stored last
		// first): each code must end where its instruction ends.
		at := 0
		pushed := map[Reg]bool{}
		fpSet := false
		for i := count - 1; i >= 0; i-- {
			c := codes[i]
			var want []byte
			switch c.op {
			case uwopPushNonvol:
				if c.info >= 8 {
					want = []byte{0x41, 0x50 + byte(c.info&7)}
				} else {
					want = []byte{0x50 + byte(c.info)}
				}
				pushed[c.info] = true
			case uwopSetFPReg:
				if frameOff == 0 {
					want = []byte{0x48, 0x89, 0xE5} // mov rbp, rsp
				} else {
					want = []byte{0x48, 0x8D, 0x6C, 0x24, byte(frameOff)} // lea rbp, [rsp+off]
				}
				fpSet = true
			case uwopAllocSmall:
				want = []byte{0x48, 0x83, 0xEC, byte(int(c.info)*8 + 8)} // sub rsp, imm8
			default:
				t.Fatalf("code %d: unexpected operation %d", i, c.op)
			}
			if at+len(want) != c.off || string(text[at:c.off]) != string(want) {
				t.Fatalf("function %d: code %+v expects % x ending at %d, prologue is % x", ti, c, want, c.off, text[:prolog])
			}
			at = c.off
		}
		if !fpSet {
			t.Fatalf("function %d: no UWOP_SET_FPREG", ti)
		}
		for _, r := range []Reg{RBP, RDI, RSI} {
			if !pushed[r] {
				t.Errorf("function %d: the unwind codes %+v do not save non-volatile register %d, which every native function uses", ti, codes, r)
			}
		}
		// The frame pointer keeps the frame chain: [rbp] is the caller's rbp.
		if pushed[RBP] && frameOff != 8*int32(len(pushed)-1) {
			t.Errorf("function %d: frame offset %d, want rbp at the saved rbp (%d bytes of saves above rsp)", ti, frameOff, 8*(len(pushed)-1))
		}
	}
}
