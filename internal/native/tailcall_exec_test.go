// Why: a `become` must run in constant stack and hand the callee exactly the
// arguments it names, on Win64 and System V alike: registers, stack slots of
// the caller's incoming argument area (permuted, so each must be staged
// before any is written), aggregates passed on by pointer, a hidden result
// pointer, floats, a fn value and a callee in another pack.
//
// What: TestNativeTailCallsWin64, TestNativeTailCallsSysV (System V code run
// on a Windows host), TestNativeTailCallsLinux (the ELF executable, run with
// MK_LINUX=1), TestNativeTailCallByvalFallsBack, and the helpers the spawn
// tests share: execMode, emitAllPacks, runPacks and resultVerdict.
//
// How: each chain runs a million steps (a frame per step would overflow the
// test executable's 1 MiB stack), and a native TailSuite prints every
// chain's result through the harness's rec_val; Go simulates each chain for
// the expected value. The unit has two packs, so one chain crosses them.

package native

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

// execMode is one way a unit runs: Win64 COFF, System V code in a COFF
// object called through x86_64_sysvcc, or an x86_64-linux ELF executable.
type execMode struct {
	name  string
	sysv  bool
	linux bool
}

var (
	modeWin64 = execMode{name: "x86_64-windows"}
	modeSysV  = execMode{name: "x86_64 System V", sysv: true}
	modeLinux = execMode{name: "x86_64-linux", sysv: true, linux: true}
)

func (m execMode) target() types.Target {
	if m.sysv {
		return types.X86_64Linux
	}
	return types.X86_64Windows
}

// cc is the harness's calling convention for calls into the unit.
func (m execMode) cc() string {
	if m.sysv && !m.linux {
		return "x86_64_sysvcc "
	}
	return ""
}

// emitAllPacks emits every pack of u for m, failing on a fallback: ELF for
// Linux, else COFF (System V code included).
func emitAllPacks(t *testing.T, e *testEnv, u *Unit, m execMode) [][]byte {
	t.Helper()
	for _, f := range u.Funcs {
		if f.Body != nil {
			if err := f.Body.Validate(&mir.Env{Types: e.tt}); err != nil {
				t.Fatalf("%s: invalid test MIR: %v", f.Symbol, err)
			}
		}
	}
	cfg := Config{Target: m.target(), Profile: types.Dev}
	var objs [][]byte
	for p := range u.Packs {
		res, err := EmitPack(u, p, e, cfg)
		if err != nil {
			if ie, ok := err.(*InternalError); ok {
				t.Fatalf("%s: EmitPack(%d): %v\n%s", m.name, p, err, ie.IE.Stack)
			}
			t.Fatalf("%s: EmitPack(%d): %v", m.name, p, err)
		}
		if res.FallbackReason != "" {
			t.Fatalf("%s: pack %d falls back: %s", m.name, p, res.FallbackReason)
		}
		obj := res.Object
		if m.sysv && !m.linux {
			pe := newPackEmit(u, p, e, cfg)
			mod, err := pe.emit()
			if err != nil {
				t.Fatal(err)
			}
			if obj, err = buildCOFF(mod); err != nil {
				t.Fatal(err)
			}
		}
		objs = append(objs, obj)
	}
	return objs
}

// runPacks links the packs with harness ll (which defines h_main) and runs
// the executable; Linux runs only on a Linux host or with MK_LINUX=1.
func runPacks(t *testing.T, m execMode, objs [][]byte, ll string) (string, int) {
	t.Helper()
	tl := needLLVM(t)
	dir := t.TempDir()
	var paths []string
	for i, obj := range objs {
		p := filepath.Join(dir, fmt.Sprintf("pack%d.o", i))
		if err := os.WriteFile(p, obj, 0o644); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	if m.linux {
		if tl.LDLLD == "" && tl.LLD == "" {
			t.Skip("ld.lld not found")
		}
		hobj := compileClang(t, tl, types.X86_64Linux, dir, "linux_h", ".ll", homeLinuxHarnessIR(t)+ll, "-O0")
		exe := filepath.Join(dir, "t.elf")
		args := append([]string{"-static", "-e", "_start", "-o", exe}, append(paths, hobj)...)
		if tl.LDLLD != "" {
			runTool(t, append([]string{tl.LDLLD}, args...)...)
		} else {
			runTool(t, append([]string{tl.LLD, "-flavor", "gnu"}, args...)...)
		}
		return homeRunLinux(t, exe)
	}
	if runtime.GOOS != "windows" {
		t.Skip("Windows COFF native execution test")
	}
	klib := makeKernel32Lib(t, tl, dir)
	src := nativeHarnessLL + ll + `
define void @mk_start() noreturn nounwind {
  call void @h_main()
  call void @ExitProcess(i32 0)
  unreachable
}
`
	hobj := compileClang(t, tl, types.X86_64Windows, dir, "h", ".ll", src, "-O0")
	exe := filepath.Join(dir, "t.exe")
	args := append([]string{tl.LLDLink, "/entry:mk_start", "/subsystem:console", "/nodefaultlib", "/Brepro", "/out:" + exe}, paths...)
	runTool(t, append(args, hobj, klib)...)
	return runExeExit(t, exe)
}

// recValIR is rec_val(v), which the unit calls for every result: it prints
// v and a space.
func recValIR(cc string) string {
	return `@s.rv = private constant [1 x i8] c" "
define ` + cc + `void @rec_val(i64 %v) nounwind {
  call void @h_num(i64 %v)
  call void @h_write(ptr @s.rv, i64 1)
  ret void
}
`
}

// resultVerdict compares the printed results with want, by name.
func resultVerdict(t *testing.T, m execMode, out string, code int, names []string, want []int64) {
	t.Helper()
	if code != 0 {
		t.Fatalf("%s: exit %d, output %q", m.name, code, out)
	}
	got := strings.Fields(out)
	if len(got) != len(want) {
		t.Fatalf("%s: %d results %q, want %d (%v)", m.name, len(got), out, len(want), names)
	}
	for i, w := range want {
		if g, err := strconv.ParseInt(got[i], 10, 64); err != nil || g != w {
			t.Errorf("%s: %s = %s, want %d", m.name, names[i], got[i], w)
		}
	}
}

// recVal declares rec_val, the harness's printer, in e.
func recVal(e *testEnv) types.ItemID {
	id := e.fn("rec_val", []types.TypeID{types.I64}, types.Void, 0)
	e.items.Get(id).Decl.(*types.FuncDecl).Sig.Extern = true
	return id
}

// callRec calls rec_val(op) and continues in a new block.
func callRec(f *fnb, rec types.ItemID, op mir.Operand, sp mir.SpanID) {
	after := f.newBlock()
	d := f.local(types.Void)
	f.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: rec}},
		Args: f.b.AddArgs(mir.Arg{Mode: mir.ArgMove, Operand: op}), Dest: place(d), Target: after, Span: sp})
	f.cur = after
}

// callTo calls fn with args into a new local of type res and returns it.
func callTo(f *fnb, fn types.ItemID, res types.TypeID, sp mir.SpanID, args ...mir.Operand) mir.LocalID {
	var as []mir.Arg
	for _, a := range args {
		as = append(as, mir.Arg{Mode: mir.ArgMove, Operand: a})
	}
	d := f.local(res)
	after := f.newBlock()
	f.term(mir.Terminator{Kind: mir.TermCall, Spawn: mir.NoLocal, Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: fn}},
		Args: f.b.AddArgs(as...), Dest: place(d), Target: after, Span: sp})
	f.cur = after
	return d
}

// ifZero branches on n == 0: it returns the "zero" block and leaves f in
// the other.
func ifZero(f *fnb, n mir.Operand, sp mir.SpanID) mir.BlockID {
	c := f.local(types.Bool)
	f.assign(place(c), bin(mir.Eq, n, mir.Imm(types.I64, 0)), sp)
	zero, step := f.newBlock(), f.newBlock()
	f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(c)),
		Cases: f.b.AddCases(mir.SwitchCase{Value: 1, Target: zero}), Default: step, Span: sp})
	f.cur = step
	return zero
}

// tmp assigns rv to a new local of type ty and returns a copy of it.
func tmp(f *fnb, ty types.TypeID, rv mir.Rvalue, sp mir.SpanID) mir.Operand {
	l := f.local(ty)
	f.assign(place(l), rv, sp)
	return mir.Copy(place(l))
}

// become ends f with a tail call of callee with args.
func become(f *fnb, callee mir.Callee, sp mir.SpanID, args ...mir.Operand) {
	var as []mir.Arg
	for _, a := range args {
		as = append(as, mir.Arg{Mode: mir.ArgMove, Operand: a})
	}
	f.term(mir.Terminator{Kind: mir.TermTailCall, Spawn: mir.NoLocal, Callee: callee, Args: f.b.AddArgs(as...), Span: sp})
}

func directCallee(id types.ItemID) mir.Callee {
	return mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: id}}
}

func cpl(l mir.LocalID) mir.Operand { return mir.Copy(place(l)) }
func i64(v int64) mir.Operand       { return mir.Imm(types.I64, uint64(v)) }

func fieldOf(f *fnb, l mir.LocalID, j int, ty types.TypeID) mir.Operand {
	return mir.Copy(f.b.Place(l, mir.Projection{Kind: mir.ProjField, A: uint32(j), Type: ty}))
}

const tailSteps = 1_000_000

// Go's model of each chain.
func rotChain(n int64, v [7]int64) int64 {
	acc, p := v[0], v[1:]
	for ; n > 0; n-- {
		acc ^= p[0]
		p = append(p[1:len(p):len(p)], p[0])
	}
	r := acc
	for _, x := range p {
		r = r*10 + x
	}
	return r
}

// buildTailUnit builds the chains and TailSuite; with byPointer (Win64) it
// adds a chain passing on a 24-byte aggregate, which System V passes byval
// (TestNativeTailCallByvalFallsBack).
func buildTailUnit(byPointer bool) (*testEnv, *Unit, []string, []int64) {
	e := newTestEnv()
	rec := recVal(e)
	s16 := e.structT("S16", types.I64, types.I64)
	s24 := e.structT("S24", types.I64, types.I64, types.I64)
	eight := []types.TypeID{types.I64, types.I64, types.I64, types.I64, types.I64, types.I64, types.I64, types.I64}
	var bodies []*mir.Body
	var names []string
	var want []int64

	// Rot(n, acc, p, q, r, s, u, v): acc ^= p and the six rotate left: six
	// of eight arguments travel on the Win64 stack, two on System V's.
	rot := func(name string, viaValue bool) types.ItemID {
		id := e.fn(name, eight, types.I64, 0)
		f := e.body(id)
		sp := f.at(1, 1)
		zero := ifZero(f, cpl(1), sp)
		n1 := tmp(f, types.I64, bin(mir.Sub, cpl(1), i64(1)), sp)
		acc := tmp(f, types.I64, bin(mir.BitXor, cpl(2), cpl(3)), sp)
		callee := directCallee(id)
		if viaValue {
			fnT := e.tt.Fn(types.FnType{Params: func() []types.FnParam {
				var ps []types.FnParam
				for _, p := range eight {
					ps = append(ps, types.FnParam{Type: p})
				}
				return ps
			}(), Result: types.I64})
			fv := f.local(fnT)
			f.assign(place(fv), mir.Rvalue{Kind: mir.RvFnRef, Fn: mir.FnRef{Item: id}, Type: fnT}, sp)
			callee = mir.Callee{Kind: mir.CallValue, Value: cpl(fv)}
		}
		become(f, callee, sp, n1, acc, cpl(4), cpl(5), cpl(6), cpl(7), cpl(8), cpl(3))
		f.cur = zero
		r := cpl(2)
		for l := mir.LocalID(3); l <= 8; l++ {
			r = tmp(f, types.I64, bin(mir.Add, tmp(f, types.I64, bin(mir.Mul, r, i64(10)), sp), cpl(l)), sp)
		}
		f.assign(place(0), use(r), sp)
		f.ret(sp)
		bodies = append(bodies, f.b)
		return id
	}
	rotID := rot("Rot", false)
	rotVID := rot("RotV", true)

	// Big(n, k): S24 returns through a hidden pointer it passes on.
	bigID := e.fn("Big", []types.TypeID{types.I64, types.I64}, s24, 0)
	{
		f := e.body(bigID)
		sp := f.at(2, 1)
		zero := ifZero(f, cpl(1), sp)
		become(f, directCallee(bigID), sp, tmp(f, types.I64, bin(mir.Sub, cpl(1), i64(1)), sp),
			tmp(f, types.I64, bin(mir.Add, cpl(2), i64(2)), sp))
		f.cur = zero
		f.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(s24).Item,
			Ops: f.b.AddOperands(cpl(2), tmp(f, types.I64, bin(mir.Add, cpl(2), i64(1)), sp), i64(7))}, sp)
		f.ret(sp)
		bodies = append(bodies, f.b)
	}

	// Pass(s: S16, n, k, a, t: S16) on Win64 passes s and t on as pointers,
	// in RCX and on the stack. System V takes Pass(s, n, t: S16, k, a): s
	// and t in register pairs, a on the stack (an aggregate past the
	// registers would be byval).
	order := [5]int{0, 1, 2, 3, 4} // s, n, k, a, t
	if !byPointer {
		order = [5]int{0, 1, 3, 4, 2}
	}
	pty := make([]types.TypeID, 5)
	for i, ty := range []types.TypeID{s16, types.I64, types.I64, types.I64, s16} {
		pty[order[i]] = ty
	}
	pl := func(i int) mir.LocalID { return mir.LocalID(order[i] + 1) }
	passID := e.fn("Pass", pty, types.I64, 0)
	{
		f := e.body(passID)
		sp := f.at(3, 1)
		zero := ifZero(f, cpl(pl(1)), sp)
		ops := make([]mir.Operand, 5)
		ops[order[0]] = cpl(pl(0))
		ops[order[1]] = tmp(f, types.I64, bin(mir.Sub, cpl(pl(1)), i64(1)), sp)
		ops[order[2]] = tmp(f, types.I64, bin(mir.Add, cpl(pl(2)), cpl(pl(3))), sp)
		ops[order[3]] = cpl(pl(3))
		ops[order[4]] = cpl(pl(4))
		become(f, directCallee(passID), sp, ops...)
		f.cur = zero
		r := cpl(pl(2))
		for _, o := range []mir.Operand{fieldOf(f, pl(0), 0, types.I64), fieldOf(f, pl(0), 1, types.I64), fieldOf(f, pl(4), 0, types.I64), fieldOf(f, pl(4), 1, types.I64), cpl(pl(3))} {
			r = tmp(f, types.I64, bin(mir.Add, tmp(f, types.I64, bin(mir.Mul, r, i64(10)), sp), o), sp)
		}
		f.assign(place(0), use(r), sp)
		f.ret(sp)
		bodies = append(bodies, f.b)
	}

	// Pass24(n, s: S24, k): a 24-byte aggregate passed on by pointer.
	var pass24ID types.ItemID
	if byPointer {
		pass24ID = e.fn("Pass24", []types.TypeID{types.I64, s24, types.I64}, types.I64, 0)
		f := e.body(pass24ID)
		sp := f.at(4, 1)
		zero := ifZero(f, cpl(1), sp)
		become(f, directCallee(pass24ID), sp, tmp(f, types.I64, bin(mir.Sub, cpl(1), i64(1)), sp), cpl(2),
			tmp(f, types.I64, bin(mir.Add, cpl(3), fieldOf(f, 2, 2, types.I64)), sp))
		f.cur = zero
		r := tmp(f, types.I64, bin(mir.Mul, cpl(3), i64(1000)), sp)
		r = tmp(f, types.I64, bin(mir.Add, r, tmp(f, types.I64, bin(mir.Mul, fieldOf(f, 2, 0, types.I64), i64(10)), sp)), sp)
		f.assign(place(0), bin(mir.Add, r, fieldOf(f, 2, 1, types.I64)), sp)
		f.ret(sp)
		bodies = append(bodies, f.b)
	}

	// FAcc(n, x, y: f64): f64 swaps x and y and adds 1 to the old x.
	faccID := e.fn("FAcc", []types.TypeID{types.I64, types.F64, types.F64}, types.F64, 0)
	{
		f := e.body(faccID)
		sp := f.at(5, 1)
		zero := ifZero(f, cpl(1), sp)
		become(f, directCallee(faccID), sp, tmp(f, types.I64, bin(mir.Sub, cpl(1), i64(1)), sp), cpl(3),
			tmp(f, types.F64, bin(mir.Add, cpl(2), mir.Imm(types.F64, math.Float64bits(1))), sp))
		f.cur = zero
		f.assign(place(0), bin(mir.Add, tmp(f, types.F64, bin(mir.Mul, cpl(2), mir.Imm(types.F64, math.Float64bits(1e7))), sp), cpl(3)), sp)
		f.ret(sp)
		bodies = append(bodies, f.b)
	}

	// Ping and Pong call each other across two packs.
	pingID := e.fn("Ping", []types.TypeID{types.I64, types.I64}, types.I64, 0)
	pongID := e.fn("Pong", []types.TypeID{types.I64, types.I64}, types.I64, 0)
	for i, pp := range []struct {
		id, other types.ItemID
		add       int64
	}{{pingID, pongID, 1}, {pongID, pingID, 3}} {
		f := e.body(pp.id)
		sp := f.at(6+uint32(i), 1)
		zero := ifZero(f, cpl(1), sp)
		become(f, directCallee(pp.other), sp, tmp(f, types.I64, bin(mir.Sub, cpl(1), i64(1)), sp),
			tmp(f, types.I64, bin(mir.Add, cpl(2), i64(pp.add)), sp))
		f.cur = zero
		f.assign(place(0), use(cpl(2)), sp)
		f.ret(sp)
		bodies = append(bodies, f.b)
	}

	suiteID := e.fn("TailSuite", nil, types.Void, 0)
	e.items.Get(suiteID).Decl.(*types.FuncDecl).Sig.Extern = true
	s := e.body(suiteID)
	sp := s.at(9, 1)
	rv := [7]int64{0, 1, 2, 3, 4, 5, 6}
	for _, c := range []struct {
		name string
		id   types.ItemID
	}{{"Rot", rotID}, {"RotV", rotVID}} {
		ops := []mir.Operand{i64(tailSteps + 1)}
		for _, v := range rv {
			ops = append(ops, i64(v))
		}
		callRec(s, rec, cpl(callTo(s, c.id, types.I64, sp, ops...)), sp)
		names, want = append(names, c.name), append(want, rotChain(tailSteps+1, rv))
	}
	big := callTo(s, bigID, s24, sp, i64(tailSteps), i64(5))
	for j := 0; j < 3; j++ {
		callRec(s, rec, fieldOf(s, big, j, types.I64), sp)
	}
	names = append(names, "Big.0", "Big.1", "Big.2")
	want = append(want, 5+2*tailSteps, 6+2*tailSteps, 7)
	mk16 := func(a, b int64) mir.Operand {
		return tmp(s, s16, mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(s16).Item, Ops: s.b.AddOperands(i64(a), i64(b))}, sp)
	}
	pargs := make([]mir.Operand, 5)
	for i, o := range []mir.Operand{mk16(1, 2), i64(tailSteps), i64(0), i64(3), mk16(4, 5)} {
		pargs[order[i]] = o
	}
	callRec(s, rec, cpl(callTo(s, passID, types.I64, sp, pargs...)), sp)
	names, want = append(names, "Pass"), append(want, (((((3*tailSteps)*10+1)*10+2)*10+4)*10+5)*10+3)
	if byPointer {
		s24v := tmp(s, s24, mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(s24).Item, Ops: s.b.AddOperands(i64(8), i64(9), i64(2))}, sp)
		callRec(s, rec, cpl(callTo(s, pass24ID, types.I64, sp, i64(tailSteps), s24v, i64(1))), sp)
		names, want = append(names, "Pass24"), append(want, (1+2*tailSteps)*1000+8*10+9)
	}
	fr := callTo(s, faccID, types.F64, sp, i64(tailSteps+1), mir.Imm(types.F64, math.Float64bits(1)), mir.Imm(types.F64, math.Float64bits(2)))
	callRec(s, rec, tmp(s, types.I64, mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastChecked, A: cpl(fr), Type: types.I64}, sp), sp)
	x, y := 1.0, 2.0
	for n := tailSteps + 1; n > 0; n-- {
		x, y = y, x+1
	}
	names, want = append(names, "FAcc"), append(want, int64(x*1e7+y))
	callRec(s, rec, cpl(callTo(s, pingID, types.I64, sp, i64(tailSteps+1), i64(0))), sp)
	names, want = append(names, "Ping"), append(want, int64(tailSteps/2+1)*1+int64(tailSteps/2)*3)
	s.ret(sp)
	bodies = append(bodies, s.b)

	u := unitOf(e, bodies, rec)
	// Pong in a second pack.
	for i := range u.Funcs {
		if u.Funcs[i].Item == pongID {
			u.Funcs[i].Pack = 1
			u.Packs = append(u.Packs, []int{i})
			var p0 []int
			for _, fi := range u.Packs[0] {
				if fi != i {
					p0 = append(p0, fi)
				}
			}
			u.Packs[0] = p0
		}
	}
	return e, u, names, want
}

func tailHarnessIR(m execMode) string {
	return recValIR(m.cc()) + "declare " + m.cc() + "void @\"mk.main.TailSuite\"()\n" + `
define internal void @h_main() nounwind {
  call ` + m.cc() + `void @"mk.main.TailSuite"()
  call void @h_write(ptr @s.nl, i64 1)
  ret void
}
`
}

func runTailMode(t *testing.T, m execMode) {
	e, u, names, want := buildTailUnit(!m.sysv)
	objs := emitAllPacks(t, e, u, m)
	out, code := runPacks(t, m, objs, tailHarnessIR(m))
	resultVerdict(t, m, out, code, names, want)
}

func TestNativeTailCallsWin64(t *testing.T) {
	t.Parallel()
	runTailMode(t, modeWin64)
}

// TestNativeTailCallsSysV runs the x86_64-linux code on a Windows host:
// emitted for System V, written as COFF, called through x86_64_sysvcc.
func TestNativeTailCallsSysV(t *testing.T) {
	t.Parallel()
	runTailMode(t, modeSysV)
}

// TestNativeTailCallsLinux links the ELF objects with ld.lld and runs the
// executable on Linux, or under WSL with MK_LINUX=1.
func TestNativeTailCallsLinux(t *testing.T) {
	t.Parallel()
	runTailMode(t, modeLinux)
}

// TestNativeTailCallByvalFallsBack: System V passes a 24-byte aggregate
// byval, which a tail call cannot pass on in place, so a pack holding a
// function on a `become` edge with such a parameter falls back on
// x86_64-linux and is emitted on Win64, where it travels by pointer.
func TestNativeTailCallByvalFallsBack(t *testing.T) {
	t.Parallel()
	e, u, _, _ := buildTailUnit(true)
	for _, c := range []struct {
		target types.Target
		want   string
	}{{types.X86_64Linux, "tail-call byval split"}, {types.X86_64Windows, ""}} {
		res, err := EmitPack(u, 0, e, Config{Target: c.target, Profile: types.Dev})
		if err != nil {
			t.Fatalf("%s: %v", c.target.Name, err)
		}
		if res.FallbackReason != c.want {
			t.Errorf("%s: FallbackReason %q, want %q", c.target.Name, res.FallbackReason, c.want)
		}
	}
}
