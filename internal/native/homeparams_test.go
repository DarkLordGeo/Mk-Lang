// Why: a function must find every incoming argument unchanged in its stack
// home. On x86_64 System V a by-value aggregate arrives on the stack and is
// copied into its home through RSI and RDI, and over 32 bytes through RCX as
// well: the registers that carry the first, second and fourth integer
// arguments. On Win64 an aggregate arrives as a pointer in RCX, RDX, R8, R9
// or on the stack, and the copy runs through the same registers.
//
// What: TestNativeHomeParamsWin64, TestNativeHomeParamsSysV (System V code
// run on a Windows host) and TestNativeHomeParamsLinux (the x86_64-linux ELF
// executable, run with MK_LINUX=1).
//
// How: one unit of extern callees takes 24-byte (copied inline) and 40-byte
// (copied with rep movsb) structs before, between and after integer
// arguments, and one returns a struct through sret. Each callee compares every
// field and argument with its own constant and returns a bitmask of those
// that differ. A native HomeSuite calls every callee, and a clang-compiled
// harness calls each one directly, so LLVM's lowering of the same signature
// is the caller-side oracle; the harness prints both masks. The System V
// leaf on Windows puts the same System V code in a COFF object and calls it
// through x86_64_sysvcc.

package native

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"mk/internal/mir"
	"mk/internal/types"
)

type homeArg struct {
	name string
	typ  string // "i64", "S24" or "S40"
}

type homeCallee struct {
	name string
	args []homeArg
	sret bool // returns an S24 {mask, 0x77, 0x99}
}

// homeSlot is one checked value: an integer argument or one field of a
// struct argument, with the bit its callee sets when the value differs.
type homeSlot struct {
	callee int
	arg    int
	field  int // -1 for an integer argument
	bit    uint
	want   uint64
}

// homeSretBit is set when a struct result's fields 1 and 2 are not 0x77 and
// 0x99.
const homeSretBit = 62

func homeIntArgs(names ...string) []homeArg {
	out := make([]homeArg, len(names))
	for i, n := range names {
		out[i] = homeArg{n, "i64"}
	}
	return out
}

func homeArgs(parts ...[]homeArg) []homeArg {
	var out []homeArg
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

var (
	homeS24 = []homeArg{{"s", "S24"}}
	homeS40 = []homeArg{{"s", "S40"}}
)

var homeCallees = []homeCallee{
	{name: "Home24", args: homeArgs(homeS24, homeIntArgs("a", "b", "c", "d", "e", "f"))},
	{name: "Home40", args: homeArgs(homeS40, homeIntArgs("a", "b", "c", "d", "e", "f"))},
	{name: "Mid40", args: homeArgs(homeIntArgs("a", "b", "c"), homeS40, homeIntArgs("d"))},
	{name: "Tail40", args: homeArgs(homeIntArgs("a", "b", "c", "d"), homeS40)},
	{name: "Pair", args: homeArgs(homeS24, []homeArg{{"t", "S40"}}, homeIntArgs("a", "b"))},
	{name: "Sret40", args: homeArgs(homeS40, homeIntArgs("a", "b", "c")), sret: true},
}

func homeFields(typ string) int {
	switch typ {
	case "S24":
		return 3
	case "S40":
		return 5
	}
	return 0
}

// homeValue is the distinct, address-unlike constant of slot bit.
func homeValue(bit uint) uint64 {
	return 0x6B5A000000000000 ^ (uint64(bit)+1)*0x9E3779B97F4A7C15
}

func homeSlots() []homeSlot {
	var slots []homeSlot
	for ci, c := range homeCallees {
		for ai, a := range c.args {
			n := homeFields(a.typ)
			if n == 0 {
				slots = append(slots, homeSlot{callee: ci, arg: ai, field: -1})
			}
			for j := 0; j < n; j++ {
				slots = append(slots, homeSlot{callee: ci, arg: ai, field: j})
			}
		}
	}
	for i := range slots {
		slots[i].bit = uint(i)
		slots[i].want = homeValue(uint(i))
	}
	return slots
}

func (s homeSlot) String() string {
	c := homeCallees[s.callee]
	name := fmt.Sprintf("%s argument %d (%s)", c.name, s.arg+1, c.args[s.arg].name)
	if s.field >= 0 {
		name += fmt.Sprintf(" field %d", s.field)
	}
	return name
}

// homeCheck sets bit in mask when op differs from want.
func homeCheck(f *fnb, mask mir.LocalID, op mir.Operand, want, bit uint64, sp mir.SpanID) {
	c := f.local(types.Bool)
	f.assign(place(c), bin(mir.Ne, op, mir.Imm(types.I64, want)), sp)
	bad, next := f.newBlock(), f.newBlock()
	f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(c)),
		Cases: f.b.AddCases(mir.SwitchCase{Value: 1, Target: bad}), Default: next, Span: sp})
	f.cur = bad
	f.assign(place(mask), bin(mir.BitOr, mir.Copy(place(mask)), mir.Imm(types.I64, bit)), sp)
	f.term(mir.Terminator{Kind: mir.TermGoto, Target: next, Span: sp})
	f.cur = next
}

func homeField(f *fnb, l mir.LocalID, j int) mir.Place {
	return f.b.Place(l, mir.Projection{Kind: mir.ProjField, A: uint32(j), Type: types.I64})
}

func buildHomeParamsUnit() (*testEnv, *Unit, []homeSlot) {
	e := newTestEnv()
	s24 := e.structT("S24", types.I64, types.I64, types.I64)
	s40 := e.structT("S40", types.I64, types.I64, types.I64, types.I64, types.I64)
	typeOf := map[string]types.TypeID{"i64": types.I64, "S24": s24, "S40": s40}
	slots := homeSlots()
	slotsOf := func(ci, ai int) []homeSlot {
		var out []homeSlot
		for _, s := range slots {
			if s.callee == ci && s.arg == ai {
				out = append(out, s)
			}
		}
		return out
	}

	var bodies []*mir.Body
	ids := make([]types.ItemID, len(homeCallees))
	for ci, c := range homeCallees {
		var ps []types.TypeID
		for _, a := range c.args {
			ps = append(ps, typeOf[a.typ])
		}
		res := types.I64
		if c.sret {
			res = s24
		}
		id := e.fn(c.name, ps, res, 0)
		e.items.Get(id).Decl.(*types.FuncDecl).Sig.Extern = true
		ids[ci] = id
		f := e.body(id)
		sp := f.at(uint32(ci+1), 1)
		mask := f.local(types.I64)
		f.assign(place(mask), use(mir.Imm(types.I64, 0)), sp)
		for ai := range c.args {
			p := mir.LocalID(ai + 1)
			for _, s := range slotsOf(ci, ai) {
				op := mir.Copy(place(p))
				if s.field >= 0 {
					op = mir.Copy(homeField(f, p, s.field))
				}
				homeCheck(f, mask, op, s.want, 1<<s.bit, sp)
			}
		}
		if c.sret {
			f.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(s24).Item,
				Ops: f.b.AddOperands(mir.Copy(place(mask)), mir.Imm(types.I64, 0x77), mir.Imm(types.I64, 0x99))}, sp)
		} else {
			f.assign(place(0), use(mir.Copy(place(mask))), sp)
		}
		f.ret(sp)
		bodies = append(bodies, f.b)
	}

	suiteID := e.fn("HomeSuite", nil, types.I64, 0)
	e.items.Get(suiteID).Decl.(*types.FuncDecl).Sig.Extern = true
	s := e.body(suiteID)
	total := s.local(types.I64)
	s.assign(place(total), use(mir.Imm(types.I64, 0)), s.at(20, 1))
	for ci, c := range homeCallees {
		sp := s.at(21+uint32(ci), 1)
		var args []mir.Arg
		for ai, a := range c.args {
			ss := slotsOf(ci, ai)
			if a.typ == "i64" {
				args = append(args, mir.Arg{Mode: mir.ArgMove, Operand: mir.Imm(types.I64, ss[0].want)})
				continue
			}
			l := s.local(typeOf[a.typ])
			ops := make([]mir.Operand, len(ss))
			for j, sl := range ss {
				ops[j] = mir.Imm(types.I64, sl.want)
			}
			s.assign(place(l), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(typeOf[a.typ]).Item,
				Ops: s.b.AddOperands(ops...)}, sp)
			args = append(args, mir.Arg{Mode: mir.ArgMove, Operand: mir.Move(place(l))})
		}
		res := types.I64
		if c.sret {
			res = s24
		}
		dest := s.local(res)
		after := s.newBlock()
		s.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal,
			Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: ids[ci]}},
			Args:   s.b.AddArgs(args...), Dest: place(dest), Target: after, Span: sp})
		s.cur = after
		got := mir.Copy(place(dest))
		if c.sret {
			homeCheck(s, total, mir.Copy(homeField(s, dest, 1)), 0x77, 1<<homeSretBit, sp)
			homeCheck(s, total, mir.Copy(homeField(s, dest, 2)), 0x99, 1<<homeSretBit, sp)
			got = mir.Copy(homeField(s, dest, 0))
		}
		s.assign(place(total), bin(mir.BitOr, mir.Copy(place(total)), got), sp)
	}
	s.assign(place(0), use(mir.Copy(place(total))), s.at(30, 1))
	s.ret(s.at(30, 2))
	bodies = append(bodies, s.b)
	return e, unitOf(e, bodies), slots
}

// homeHarnessIR is the caller side: h_main prints HomeSuite's mask, a space
// and the mask of LLVM's own direct calls of every callee. sysv selects the
// System V convention (x86_64_sysvcc, structs byval) over Win64's (structs
// by pointer to a caller copy).
func homeHarnessIR(slots []homeSlot, sysv bool) string {
	cc := ""
	if sysv {
		cc = "x86_64_sysvcc "
	}
	structParam := func(typ string) string {
		if sysv {
			return "ptr byval(%" + typ + ") align 8"
		}
		return "ptr"
	}
	var b strings.Builder
	b.WriteString("%S24 = type { i64, i64, i64 }\n%S40 = type { i64, i64, i64, i64, i64 }\n")
	b.WriteString("@s.hsp = private constant [1 x i8] c\" \"\n")
	fmt.Fprintf(&b, "declare %si64 @\"mk.main.HomeSuite\"()\n", cc)
	for _, c := range homeCallees {
		var ps []string
		ret := "i64"
		if c.sret {
			ret = "void"
			ps = append(ps, "ptr sret(%S24) align 8")
		}
		for _, a := range c.args {
			if a.typ == "i64" {
				ps = append(ps, "i64")
			} else {
				ps = append(ps, structParam(a.typ))
			}
		}
		fmt.Fprintf(&b, "declare %s%s @\"mk.main.%s\"(%s)\n", cc, ret, c.name, strings.Join(ps, ", "))
	}

	b.WriteString("\ndefine internal i64 @h_direct() nounwind {\nentry:\n  %acc.0 = add i64 0, 0\n")
	acc := 0
	or := func(v string) {
		fmt.Fprintf(&b, "  %%acc.%d = or i64 %%acc.%d, %s\n", acc+1, acc, v)
		acc++
	}
	for ci, c := range homeCallees {
		var as []string
		if c.sret {
			fmt.Fprintf(&b, "  %%out.%d = alloca %%S24, align 8\n", ci)
			as = append(as, fmt.Sprintf("ptr sret(%%S24) align 8 %%out.%d", ci))
		}
		for ai, a := range c.args {
			var ss []homeSlot
			for _, s := range slots {
				if s.callee == ci && s.arg == ai {
					ss = append(ss, s)
				}
			}
			if a.typ == "i64" {
				as = append(as, "i64 "+strconv.FormatInt(int64(ss[0].want), 10))
				continue
			}
			v := fmt.Sprintf("%%a.%d.%d", ci, ai)
			fmt.Fprintf(&b, "  %s = alloca %%%s, align 8\n", v, a.typ)
			for j, s := range ss {
				fmt.Fprintf(&b, "  %s.f%d = getelementptr inbounds %%%s, ptr %s, i32 0, i32 %d\n", v, j, a.typ, v, j)
				fmt.Fprintf(&b, "  store i64 %d, ptr %s.f%d, align 8\n", int64(s.want), v, j)
			}
			as = append(as, structParam(a.typ)+" "+v)
		}
		if !c.sret {
			fmt.Fprintf(&b, "  %%r.%d = call %si64 @\"mk.main.%s\"(%s)\n", ci, cc, c.name, strings.Join(as, ", "))
			or(fmt.Sprintf("%%r.%d", ci))
			continue
		}
		fmt.Fprintf(&b, "  call %svoid @\"mk.main.%s\"(%s)\n", cc, c.name, strings.Join(as, ", "))
		for j := 0; j < 3; j++ {
			fmt.Fprintf(&b, "  %%o.%d.p%d = getelementptr inbounds %%S24, ptr %%out.%d, i32 0, i32 %d\n", ci, j, ci, j)
			fmt.Fprintf(&b, "  %%o.%d.v%d = load i64, ptr %%o.%d.p%d, align 8\n", ci, j, ci, j)
		}
		fmt.Fprintf(&b, "  %%o.%d.c1 = icmp ne i64 %%o.%d.v1, 119\n", ci, ci)
		fmt.Fprintf(&b, "  %%o.%d.c2 = icmp ne i64 %%o.%d.v2, 153\n", ci, ci)
		fmt.Fprintf(&b, "  %%o.%d.c = or i1 %%o.%d.c1, %%o.%d.c2\n", ci, ci, ci)
		fmt.Fprintf(&b, "  %%o.%d.bit = select i1 %%o.%d.c, i64 %d, i64 0\n", ci, ci, uint64(1)<<homeSretBit)
		or(fmt.Sprintf("%%o.%d.bit", ci))
		or(fmt.Sprintf("%%o.%d.v0", ci))
	}
	fmt.Fprintf(&b, "  ret i64 %%acc.%d\n}\n", acc)

	fmt.Fprintf(&b, `
define internal void @h_main() nounwind {
  %%s = call %si64 @"mk.main.HomeSuite"()
  %%d = call i64 @h_direct()
  call void @h_num(i64 %%s)
  call void @h_write(ptr @s.hsp, i64 1)
  call void @h_num(i64 %%d)
  call void @h_write(ptr @s.nl, i64 1)
  ret void
}
`, cc)
	return b.String()
}

// homeVerdict checks the harness output "suite direct\n" and names every
// value either caller saw changed.
func homeVerdict(t *testing.T, flavor, out string, code int, slots []homeSlot) {
	t.Helper()
	fields := strings.Fields(out)
	if code != 0 || len(fields) != 2 {
		t.Fatalf("%s: exit %d, output %q; want exit 0 and two masks", flavor, code, out)
	}
	for i, caller := range []string{"native HomeSuite", "LLVM caller"} {
		mask, err := strconv.ParseUint(fields[i], 10, 64)
		if err != nil {
			t.Fatalf("%s: output %q: %v", flavor, out, err)
		}
		if mask == 0 {
			continue
		}
		var bad []string
		for _, s := range slots {
			if mask&(1<<s.bit) != 0 {
				bad = append(bad, s.String())
			}
		}
		if mask&(1<<homeSretBit) != 0 {
			bad = append(bad, "struct result fields 1 and 2")
		}
		t.Errorf("%s, called by the %s: the callee saw these values changed:\n  %s", flavor, caller, strings.Join(bad, "\n  "))
	}
}

// homeLinkWindows links pack (a COFF object) with the Windows harness and
// runs it.
func homeLinkWindows(t *testing.T, dir, name string, pack []byte, ll string) (string, int) {
	t.Helper()
	tl := needLLVM(t)
	packObj := filepath.Join(dir, name+".o")
	if err := os.WriteFile(packObj, pack, 0o644); err != nil {
		t.Fatal(err)
	}
	klib := makeKernel32Lib(t, tl, dir)
	src := nativeHarnessLL + ll + `
define void @mk_start() noreturn nounwind {
  call void @h_main()
  call void @ExitProcess(i32 0)
  unreachable
}
`
	hobj := compileClang(t, tl, types.X86_64Windows, dir, name+"_h", ".ll", src, "-O0")
	exe := filepath.Join(dir, name+".exe")
	runTool(t, tl.LLDLink, "/entry:mk_start", "/subsystem:console", "/nodefaultlib", "/Brepro", "/out:"+exe, packObj, hobj, klib)
	return runExeExit(t, exe)
}

func TestNativeHomeParamsWin64(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("Windows COFF native execution test")
	}
	needLLVM(t)
	e, u, slots := buildHomeParamsUnit()
	pack := emitPackObj(t, e, u, Config{Target: types.X86_64Windows, Profile: types.Dev})
	out, code := homeLinkWindows(t, t.TempDir(), "win64", pack, homeHarnessIR(slots, false))
	homeVerdict(t, "x86_64-windows", out, code, slots)
}

// TestNativeHomeParamsSysV runs the x86_64-linux code of the unit on a
// Windows host: the functions are emitted for System V, written as a COFF
// object instead of ELF, and called through x86_64_sysvcc.
func TestNativeHomeParamsSysV(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("System V code in a COFF object runs on a Windows host; TestNativeHomeParamsLinux runs it on Linux")
	}
	needLLVM(t)
	e, u, slots := buildHomeParamsUnit()
	emitPackObj(t, e, u, Config{Target: types.X86_64Linux, Profile: types.Dev}) // validates the MIR, emits the ELF
	pe := newPackEmit(u, 0, e, Config{Target: types.X86_64Linux, Profile: types.Dev})
	if r := pe.canEmitPack(); r != "" {
		t.Fatalf("x86_64-linux pack falls back: %s", r)
	}
	mod, err := pe.emit()
	if err != nil {
		t.Fatal(err)
	}
	pack, err := buildCOFF(mod)
	if err != nil {
		t.Fatal(err)
	}
	out, code := homeLinkWindows(t, t.TempDir(), "sysv", pack, homeHarnessIR(slots, true))
	homeVerdict(t, "x86_64 System V", out, code, slots)
}

// homeLinuxHarnessIR is the CRT-free x86_64-linux harness around h_main:
// write and exit through syscalls, the byte loops of nativeHarnessLL for
// memcpy, memmove, memset and memcmp, and its h_num.
func homeLinuxHarnessIR(t *testing.T) string {
	t.Helper()
	part := func(from, to string) string {
		i := strings.Index(nativeHarnessLL, from)
		j := strings.Index(nativeHarnessLL, to)
		if i < 0 || j < i {
			t.Fatalf("nativeHarnessLL has no %q before %q", from, to)
		}
		return nativeHarnessLL[i:j]
	}
	return `
@s.nl = private constant [1 x i8] c"\0A"
@s.hpanic = private constant [6 x i8] c"panic\0A"

define internal void @h_write(ptr %b, i64 %n) nounwind {
  %r = call i64 asm sideeffect "syscall", "={rax},{rax},{rdi},{rsi},{rdx},~{rcx},~{r11},~{memory}"(i64 1, i64 1, ptr %b, i64 %n)
  ret void
}

define internal void @h_exit(i64 %code) noreturn nounwind {
  call void asm sideeffect "syscall", "{rax},{rdi},~{rcx},~{r11},~{memory}"(i64 231, i64 %code)
  unreachable
}

define void @"mk.std.rt.PanicAt"(i32 %code, ptr %site) noreturn nounwind {
  call void @h_write(ptr @s.hpanic, i64 6)
  call void @h_exit(i64 101)
  unreachable
}

define void @_start() noreturn nounwind "stackrealign" {
  call void @h_main()
  call void @h_exit(i64 0)
  unreachable
}
` + part("define ptr @memcpy", "define internal void @h_write") +
		part("define internal void @h_num", "define void @\"mk.std.rt.PanicAt\"")
}

// TestNativeHomeParamsLinux builds the x86_64-linux executable here and runs
// it on Linux, or under WSL with MK_LINUX=1.
func TestNativeHomeParamsLinux(t *testing.T) {
	t.Parallel()
	tl := needLLVM(t)
	if tl.LDLLD == "" && tl.LLD == "" {
		t.Skip("ld.lld not found")
	}
	e, u, slots := buildHomeParamsUnit()
	pack := emitPackObj(t, e, u, Config{Target: types.X86_64Linux, Profile: types.Dev})
	dir := t.TempDir()
	packObj := filepath.Join(dir, "pack.o")
	if err := os.WriteFile(packObj, pack, 0o644); err != nil {
		t.Fatal(err)
	}
	src := homeLinuxHarnessIR(t) + homeHarnessIR(slots, true)
	hobj := compileClang(t, tl, types.X86_64Linux, dir, "linux_h", ".ll", src, "-O0")
	exe := filepath.Join(dir, "home.elf")
	if tl.LDLLD != "" {
		runTool(t, tl.LDLLD, "-static", "-e", "_start", "-o", exe, packObj, hobj)
	} else {
		runTool(t, tl.LLD, "-flavor", "gnu", "-static", "-e", "_start", "-o", exe, packObj, hobj)
	}
	out, code := homeRunLinux(t, exe)
	homeVerdict(t, "x86_64-linux", out, code, slots)
}

// homeRunLinux runs a static x86_64-linux executable: directly on a Linux
// host, through wsl.exe on Windows only with MK_LINUX=1 and inside the WSL
// lock (tools/wsl-lock.ps1 sets MK_WSL_LOCKED=1).
func homeRunLinux(t *testing.T, exe string) (string, int) {
	t.Helper()
	argv := []string{exe}
	switch {
	case runtime.GOOS == "linux" && runtime.GOARCH == "amd64":
	case runtime.GOOS == "windows":
		if os.Getenv("MK_LINUX") != "1" {
			t.Skip("MK_LINUX=1 not set")
		}
		if os.Getenv("MK_WSL_LOCKED") != "1" && os.Getenv("MK_WSL_UNLOCKED_OK") != "1" {
			t.Fatal("wsl.exe started with MK_LINUX=1 outside the WSL lock (MK_WSL_LOCKED is not 1): run under pwsh -NoProfile -File tools/wsl-lock.ps1, or set MK_WSL_UNLOCKED_OK=1")
		}
		wsl, err := exec.LookPath("wsl.exe")
		if err != nil {
			t.Fatalf("needs wsl.exe: %v", err)
		}
		p := filepath.ToSlash(exe)
		if len(p) > 1 && p[1] == ':' {
			p = "/mnt/" + strings.ToLower(p[:1]) + p[2:]
		}
		argv = []string{wsl, "-e", p}
	default:
		t.Skipf("no x86_64-linux runner on %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.WaitDelay = 5 * time.Second
	var out strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	if err == nil {
		return out.String(), 0
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return out.String(), ee.ExitCode()
	}
	t.Fatalf("%q: %v", argv, err)
	return "", -1
}
