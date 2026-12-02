// Why: on System V x86_64 the inline stack probe walks the stack with r11 as
// scratch, and LLVM's inliner gives a preserve_nonecc body the probe of any
// callee it inlines, so an 11th general-purpose argument (in r11) of a body
// that calls a helper with a large frame would be overwritten. On Win64 the
// prologue passes __chkstk the frame size in rax, so a 12th argument (in rax)
// is pushed around the call with no unwind code. A shared polymorphic body's
// preserve_nonecc signature must also state no stronger pointee facts than
// every instance sharing it satisfies.
//
// What: TestPnoneX64GPSlotCap, TestPnoneX64DirectCycleGPSlotCap,
// TestPnoneProbeStackKeptUnlessSmallLeaf, TestPnoneSysVNoProbeOverArgR11,
// TestPnoneWin64NoRaxAroundChkstk and TestPnoneSharedPtrBounds.
//
// How: builds MIR dispatch tables and direct tail cycles of chosen argument
// shapes, emits release IR for each x86_64 and AArch64 target, checks which
// functions get a $pnone body and which keep "probe-stack", and compiles the
// System V and Win64 modules with clang -O3 -S to check no $pnone body with
// an argument in r11 runs the r11 probe loop and none pushes rax around
// __chkstk.

package codegen

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"mk/internal/abi"
	"mk/internal/mir"
	"mk/internal/source"
	"mk/internal/types"
)

// pnoneShape is the argument list and result of a two-handler dispatch table.
type pnoneShape struct {
	name   string
	params []types.TypeID // params[0] is the int counter
	ret    types.TypeID   // types.Int or a 3-int struct (sret)
	slots  int            // x86_64 GP argument slots under abi.LowerTail, sret pointer included
}

// pnoneShapeOpts adds a non-tail call of helper or a frame local of
// frameBytes bytes to Op0.
type pnoneShapeOpts struct {
	helper     types.ItemID
	frameBytes int
}

// pnoneShapeUnit builds Op0 and Op1 of shape s dispatching through a const
// table Ops; Op0 returns when the counter is zero. With o.helper, Op0 calls
// helper(counter) and dispatches on its result; with o.frameBytes, Op0 holds
// an int array of that size.
func pnoneShapeUnit(e *testEnv, s pnoneShape, o pnoneShapeOpts, extra ...*mir.Body) *Unit {
	fnParams := make([]types.FnParam, len(s.params))
	for i, p := range s.params {
		fnParams[i] = types.FnParam{Type: p}
	}
	fnT := e.tt.Fn(types.FnType{Params: fnParams, Result: s.ret})
	op0Item := e.fn("Op0", s.params, s.ret, 0)
	op1Item := e.fn("Op1", s.params, s.ret, 0)
	tab, arrT := makeFnTableConst(e, "Ops", false, fnT, op0Item, op1Item)
	build := func(item types.ItemID, first bool) *fnb {
		f := e.body(item)
		sp := f.at(10, 3)
		if first && o.frameBytes > 0 {
			n := uint64(o.frameBytes / 8)
			buf := e.tt.Array(types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, n), Type: types.Int}, types.Int)
			f.b.AddLocal(mir.Local{Type: buf, Kind: mir.LocalTemp, Loop: mir.NoLoop, Span: 0})
		}
		if first {
			c := f.local(types.Bool)
			f.assign(place(c), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.Eq, A: mir.Copy(place(1)), B: mir.Imm(types.Int, 0), Type: types.Bool}, sp)
			doneB, nextB := f.newBlock(), f.newBlock()
			f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(c)),
				Cases: f.b.AddCases(mir.SwitchCase{Value: 1, Target: doneB}), Default: nextB, Span: sp})
			f.cur = doneB
			if s.ret == types.Int {
				f.assign(place(0), use(mir.Copy(place(1))), sp)
			} else {
				f.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(s.ret).Item,
					Ops: f.b.AddOperands(mir.Copy(place(1)), mir.Copy(place(1)), mir.Copy(place(1))), Type: s.ret}, sp)
			}
			f.ret(sp)
			f.cur = nextB
		}
		cnt := mir.LocalID(1)
		if first && o.helper != types.NoItem {
			cnt = f.call(o.helper, nil, types.Int, mir.Copy(place(1)))
		}
		idx := f.local(types.Int)
		f.assign(place(idx), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.BitAnd, A: mir.Copy(place(cnt)), B: mir.Imm(types.Int, 1), Type: types.Int}, sp)
		n0 := f.local(types.Int)
		f.assign(place(n0), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.SubWrap, A: mir.Copy(place(cnt)), B: mir.Imm(types.Int, 1), Type: types.Int}, sp)
		tl := f.local(arrT)
		f.assign(place(tl), mir.Rvalue{Kind: mir.RvConstRef, Item: tab, Type: arrT}, sp)
		ip := f.b.Place(tl, mir.Projection{Kind: mir.ProjIndex, A: uint32(idx), Type: fnT})
		args := make([]mir.Arg, len(s.params))
		args[0] = mir.Arg{Operand: mir.Copy(place(n0))}
		for i := 1; i < len(s.params); i++ {
			args[i] = mir.Arg{Operand: mir.Copy(place(mir.LocalID(i + 1)))}
		}
		f.term(mir.Terminator{Kind: mir.TermTailCall, Callee: mir.Callee{Kind: mir.CallValue, Value: mir.Copy(ip)},
			Args: f.b.AddArgs(args...), Dest: place(0), Spawn: mir.NoLocal, Span: sp})
		return f
	}
	bodies := []*mir.Body{build(op0Item, true).b, build(op1Item, false).b}
	u := unitOf(e, append(bodies, extra...))
	u.Funcs[0].AddrTaken, u.Funcs[1].AddrTaken = true, true
	return u
}

// bigFrameHelper adds Helper(x: int): int, whose frame holds a 64 KiB int
// array written and read at run-time indexes, so the frame survives -O3.
func bigFrameHelper(e *testEnv) (types.ItemID, *mir.Body) {
	item := e.fn("Helper", []types.TypeID{types.Int}, types.Int, 0)
	f := e.body(item)
	sp := f.at(30, 1)
	n := uint64(8192)
	arr := e.tt.Array(types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, n), Type: types.Int}, types.Int)
	buf := f.local(arr)
	f.assign(place(buf), mir.Rvalue{Kind: mir.RvRepeat, A: mir.Imm(types.Int, 0), Len: e.tt.Get(arr).Len, Type: arr}, sp)
	i0 := f.local(types.Int)
	f.assign(place(i0), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.BitAnd, A: mir.Copy(place(1)), B: mir.Imm(types.Int, n-1), Type: types.Int}, sp)
	sh := f.local(types.Int)
	f.assign(place(sh), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.Shr, A: mir.Copy(place(1)), B: mir.Imm(types.Int, 3), Type: types.Int}, sp)
	i1 := f.local(types.Int)
	f.assign(place(i1), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.BitAnd, A: mir.Copy(place(sh)), B: mir.Imm(types.Int, n-1), Type: types.Int}, sp)
	f.assign(f.b.Place(buf, mir.Projection{Kind: mir.ProjIndex, A: uint32(i0), Type: types.Int}), use(mir.Copy(place(1))), sp)
	f.assign(place(0), use(mir.Copy(f.b.Place(buf, mir.Projection{Kind: mir.ProjIndex, A: uint32(i1), Type: types.Int}))), sp)
	f.ret(sp)
	return item, f.b
}

// x64Cap is the most GP argument slots a $pnone body may use on an x86_64
// target: 11 on Windows (rax free for __chkstk), 10 elsewhere (r11 free for
// the inline probe too).
func x64Cap(target types.Target) int {
	if target.OS == types.OSWindows {
		return 11
	}
	return 10
}

func ints(n int, also ...types.TypeID) []types.TypeID {
	out := make([]types.TypeID, 0, n+len(also))
	for range n {
		out = append(out, types.Int)
	}
	return append(out, also...)
}

// pnoneShapes are argument shapes at and over the 10-slot System V cap and
// the 11-slot Win64 cap.
func pnoneShapes(e *testEnv) []pnoneShape {
	sl := e.tt.Slice(types.U8)
	opt := e.tt.Optional(types.Int)
	big := e.structT("Big", types.Int, types.Int, types.Int)
	rep := func(t types.TypeID, n int) []types.TypeID {
		out := make([]types.TypeID, n)
		for i := range out {
			out[i] = t
		}
		return out
	}
	return []pnoneShape{
		{name: "int10", params: ints(10), ret: types.Int, slots: 10},
		{name: "int11", params: ints(11), ret: types.Int, slots: 11},
		{name: "int12", params: ints(12), ret: types.Int, slots: 12},
		{name: "slice2-int6", params: append([]types.TypeID{types.Int, sl, sl}, ints(5)...), ret: types.Int, slots: 10},
		{name: "slice2-int7", params: append([]types.TypeID{types.Int, sl, sl}, ints(6)...), ret: types.Int, slots: 11},
		{name: "slice2-int8", params: append([]types.TypeID{types.Int, sl, sl}, ints(7)...), ret: types.Int, slots: 12},
		{name: "str2-int6", params: append([]types.TypeID{types.Int, types.Str, types.Str}, ints(5)...), ret: types.Int, slots: 10},
		{name: "str2-int7", params: append([]types.TypeID{types.Int, types.Str, types.Str}, ints(6)...), ret: types.Int, slots: 11},
		{name: "str2-int8", params: append([]types.TypeID{types.Int, types.Str, types.Str}, ints(7)...), ret: types.Int, slots: 12},
		{name: "opt2-int6", params: append([]types.TypeID{types.Int, opt, opt}, ints(5)...), ret: types.Int, slots: 10},
		{name: "opt2-int7", params: append([]types.TypeID{types.Int, opt, opt}, ints(6)...), ret: types.Int, slots: 11},
		{name: "opt2-int8", params: append([]types.TypeID{types.Int, opt, opt}, ints(7)...), ret: types.Int, slots: 12},
		{name: "int10-f64x4", params: ints(10, rep(types.F64, 4)...), ret: types.Int, slots: 10},
		{name: "int11-f64x2", params: ints(11, rep(types.F64, 2)...), ret: types.Int, slots: 11},
		{name: "sret-int9", params: ints(9), ret: big, slots: 10},
		{name: "sret-int10", params: ints(10), ret: big, slots: 11},
		{name: "sret-int11", params: ints(11), ret: big, slots: 12},
	}
}

// TestPnoneX64GPSlotCap: on System V x86_64 (Linux, macOS) a table handler
// gets a preserve_nonecc body only with at most 10 GP argument slots, leaving
// r11 for the stack probe and rax for the indirect tail call, whatever the
// frame (none, small, or a helper call); on Windows with at most 11, leaving
// rax for __chkstk's size; AArch64 keeps the 12-slot bodies.
func TestPnoneX64GPSlotCap(t *testing.T) {
	t.Parallel()
	frames := []struct {
		name string
		opts func(e *testEnv) (pnoneShapeOpts, []*mir.Body)
	}{
		{"leaf", func(*testEnv) (pnoneShapeOpts, []*mir.Body) { return pnoneShapeOpts{}, nil }},
		{"small-frame", func(*testEnv) (pnoneShapeOpts, []*mir.Body) { return pnoneShapeOpts{frameBytes: 1600}, nil }},
		{"big-helper", func(e *testEnv) (pnoneShapeOpts, []*mir.Body) {
			h, hb := bigFrameHelper(e)
			return pnoneShapeOpts{helper: h}, []*mir.Body{hb}
		}},
	}
	targets := []types.Target{types.X86_64Linux, types.X86_64Macos, types.X86_64Windows, types.Aarch64Linux}
	for _, target := range targets {
		for _, fr := range frames {
			for si := range pnoneShapes(newTestEnv()) {
				e := newTestEnv()
				s := pnoneShapes(e)[si]
				o, extra := fr.opts(e)
				t.Run(target.Name+"/"+fr.name+"/"+s.name, func(t *testing.T) {
					u := pnoneShapeUnit(e, s, o, extra...)
					ll := emit(t, e, u, target, types.Release)
					want := true
					if target.Arch == types.ArchX64 {
						want = s.slots <= x64Cap(target)
					}
					if got := strings.Contains(ll, "@mk.main.Op0$pnone("); got != want {
						t.Errorf("%d GP slots: $pnone body %t, want %t", s.slots, got, want)
					}
					if g := newPackGen(u, 0, e, &Config{Target: target, Profile: types.Release}, nil); target.Arch == types.ArchX64 {
						params, result := g.fnSignatureTypes(&u.Funcs[0])
						if n := pnoneX64SysVGPRegs(abi.LowerTail(g.tt, g.env.Layout, g.cfg.Target, params, result)); n != s.slots {
							t.Errorf("shape %s counts %d GP slots, want %d", s.name, n, s.slots)
						}
						for fi := range u.Funcs {
							if g.pnoneBody(fi) {
								params, result := g.fnSignatureTypes(&u.Funcs[fi])
								if n := pnoneX64SysVGPRegs(abi.LowerTail(g.tt, g.env.Layout, g.cfg.Target, params, result)); n > x64Cap(target) {
									t.Errorf("%s: $pnone body with %d GP slots", u.Funcs[fi].Symbol, n)
								}
							}
						}
					}
				})
			}
		}
	}
}

// TestPnoneX64DirectCycleGPSlotCap: a direct `become` cycle follows the same
// 10-slot System V cap, with or without a small frame.
func TestPnoneX64DirectCycleGPSlotCap(t *testing.T) {
	t.Parallel()
	run := func(target types.Target, nParams, frameBytes int) string {
		e := newTestEnv()
		params := make([]types.TypeID, nParams)
		for i := range params {
			params[i] = types.U64
		}
		fnItem := e.fn("Loop", params, types.U64, 0)
		f := e.body(fnItem)
		sp := f.at(10, 3)
		if frameBytes > 0 {
			arr := e.tt.Array(types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, uint64(frameBytes/8)), Type: types.Int}, types.U64)
			f.local(arr)
		}
		cond := f.local(types.Bool)
		f.assign(place(cond), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.Eq, A: mir.Copy(place(1)), B: mir.Imm(types.U64, 0), Type: types.Bool}, sp)
		doneB, loopB := f.newBlock(), f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(cond)),
			Cases: f.b.AddCases(mir.SwitchCase{Value: 1, Target: doneB}), Default: loopB, Span: sp})
		f.cur = doneB
		f.assign(place(0), use(mir.Copy(place(mir.LocalID(nParams)))), sp)
		f.ret(sp)
		f.cur = loopB
		n1 := f.local(types.U64)
		f.assign(place(n1), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.SubWrap, A: mir.Copy(place(1)), B: mir.Imm(types.U64, 1), Type: types.U64}, sp)
		args := make([]mir.Arg, nParams)
		args[0] = mir.Arg{Operand: mir.Copy(place(n1))}
		for i := 1; i < nParams; i++ {
			args[i] = mir.Arg{Operand: mir.Copy(place(mir.LocalID(i + 1)))}
		}
		f.term(mir.Terminator{Kind: mir.TermTailCall, Callee: direct(fnItem),
			Args: f.b.AddArgs(args...), Dest: place(0), Spawn: mir.NoLocal, Span: sp})
		return emit(t, e, unitOf(e, []*mir.Body{f.b}), target, types.Release)
	}
	for _, target := range []types.Target{types.X86_64Linux, types.X86_64Macos} {
		for _, tc := range []struct {
			n, frame int
			want     bool
		}{
			{10, 0, true}, {10, 1600, true}, {11, 0, false}, {11, 1600, false}, {11, 4096, false}, {12, 0, false},
		} {
			ll := run(target, tc.n, tc.frame)
			if got := strings.Contains(ll, "@mk.main.Loop$pnone("); got != tc.want {
				t.Errorf("%s: %d GP args, %d-byte frame: $pnone body %t, want %t", target.Name, tc.n, tc.frame, got, tc.want)
			}
		}
	}
}

// TestPnoneProbeStackKeptUnlessSmallLeaf: a $pnone body keeps the inline
// stack probe unless it is a leaf (no non-tail call, no inline asm) whose
// frame stays well under a page.
func TestPnoneProbeStackKeptUnlessSmallLeaf(t *testing.T) {
	t.Parallel()
	for _, target := range []types.Target{types.X86_64Linux, types.X86_64Macos, types.Aarch64Linux} {
		for _, tc := range []struct {
			name      string
			frame     int
			call      bool
			wantProbe bool
		}{
			{"leaf", 0, false, false},
			{"leaf-1000B", 1000, false, false},
			{"leaf-3000B", 3000, false, true},
			{"calls-helper", 0, true, true},
			{"calls-helper-1000B", 1000, true, true},
		} {
			t.Run(target.Name+"/"+tc.name, func(t *testing.T) {
				e := newTestEnv()
				s := pnoneShape{name: "int10", params: ints(10), ret: types.Int, slots: 10}
				o := pnoneShapeOpts{frameBytes: tc.frame}
				var extra []*mir.Body
				if tc.call {
					h, hb := bigFrameHelper(e)
					o.helper = h
					extra = append(extra, hb)
				}
				ll := emit(t, e, pnoneShapeUnit(e, s, o, extra...), target, types.Release)
				clone := fnDefText(ll, "mk.main.Op0$pnone")
				if clone == "" {
					t.Fatalf("no Op0$pnone body:\n%s", ll)
				}
				head := clone[:strings.IndexByte(clone, '\n')]
				if got := strings.Contains(head, `"probe-stack"="inline-asm"`); got != tc.wantProbe {
					t.Errorf("probe-stack %t, want %t:\n%s", got, tc.wantProbe, head)
				}
			})
		}
	}
}

// TestPnoneSysVNoProbeOverArgR11 compiles System V modules whose handler
// calls a 64 KiB-frame helper (inlined at -O3, bringing its probe loop) with
// clang -O3 -S: no $pnone body whose arguments reach r11 may run the probe
// loop, which overwrites r11 with its stack bound; the 10-slot body keeps the
// probe.
func TestPnoneSysVNoProbeOverArgR11(t *testing.T) {
	t.Parallel()
	dir := needLLVM(t)
	for _, target := range []types.Target{types.X86_64Linux, types.X86_64Macos} {
		for _, n := range []int{10, 11} {
			t.Run(target.Name+"/"+strconv.Itoa(n), func(t *testing.T) {
				e := newTestEnv()
				h, hb := bigFrameHelper(e)
				s := pnoneShape{params: ints(n), ret: types.Int, slots: n}
				ll := emit(t, e, pnoneShapeUnit(e, s, pnoneShapeOpts{helper: h}, hb), target, types.Release)
				tmp := t.TempDir()
				llPath, sPath := filepath.Join(tmp, "m.ll"), filepath.Join(tmp, "m.s")
				if err := os.WriteFile(llPath, []byte(ll), 0o644); err != nil {
					t.Fatal(err)
				}
				triple := "--target=x86_64-unknown-linux-gnu"
				if target.OS == types.OSMacos {
					triple = "--target=x86_64-apple-macos11"
				}
				runTool(t, tool(dir, "clang"), triple, "-Wno-override-module", "-fverify-intermediate-code", "-Werror", "-O3", "-S", llPath, "-o", sPath)
				asmB, err := os.ReadFile(sPath)
				if err != nil {
					t.Fatal(err)
				}
				body := pnoneAsmFunc(string(asmB), "mk.main.Op0$pnone")
				probe := strings.Contains(body, "%rsp, %r11")
				switch {
				case n > 10 && body != "" && probe:
					t.Errorf("%d-arg Op0$pnone runs the r11 probe loop over its 11th argument:\n%s", n, body)
				case n > 10 && body != "":
					t.Errorf("%d-arg handler got a $pnone body", n)
				case n == 10 && body == "":
					t.Errorf("10-arg handler lost its $pnone body:\n%s", asmB)
				case n == 10 && !probe:
					t.Errorf("10-arg Op0$pnone with an inlined 64 KiB frame has no probe loop:\n%s", body)
				}
			})
		}
	}
}

// TestPnoneWin64NoRaxAroundChkstk compiles Win64 modules whose handler calls
// a 64 KiB-frame helper (inlined at -O3, so the body's prologue calls
// __chkstk with the frame size in rax) with clang -O3 -S: a $pnone body may
// not receive an argument in rax (its 12th GP slot), which the prologue would
// have to push around the probe, a push its unwind codes do not describe, so
// a stack overflow in the probe unwinds through a wrong return address. Eleven
// slots stay: __chkstk keeps r11 and every other register.
func TestPnoneWin64NoRaxAroundChkstk(t *testing.T) {
	t.Parallel()
	dir := needLLVM(t)
	for _, n := range []int{10, 11, 12} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			e := newTestEnv()
			h, hb := bigFrameHelper(e)
			s := pnoneShape{params: ints(n), ret: types.Int, slots: n}
			ll := emit(t, e, pnoneShapeUnit(e, s, pnoneShapeOpts{helper: h}, hb), types.X86_64Windows, types.Release)
			tmp := t.TempDir()
			llPath, sPath := filepath.Join(tmp, "m.ll"), filepath.Join(tmp, "m.s")
			if err := os.WriteFile(llPath, []byte(ll), 0o644); err != nil {
				t.Fatal(err)
			}
			runTool(t, tool(dir, "clang"), "--target="+types.X86_64Windows.LLVMTriple, "-Wno-override-module", "-fverify-intermediate-code", "-Werror", "-O3", "-S", llPath, "-o", sPath)
			asmB, err := os.ReadFile(sPath)
			if err != nil {
				t.Fatal(err)
			}
			body := pnoneAsmFunc(string(asmB), "mk.main.Op0$pnone")
			switch {
			case n > 11 && body != "":
				t.Errorf("%d-arg handler got a $pnone body:\n%s", n, body)
			case n <= 11 && body == "":
				t.Errorf("%d-arg handler lost its $pnone body:\n%s", n, asmB)
			case n <= 11 && !strings.Contains(body, "__chkstk"):
				t.Errorf("%d-arg Op0$pnone with an inlined 64 KiB frame calls no __chkstk:\n%s", n, body)
			}
			for _, sym := range []string{"mk.main.Op0$pnone", "mk.main.Op1$pnone"} {
				if b := pnoneAsmFunc(string(asmB), sym); strings.Contains(b, "pushq\t%rax") {
					t.Errorf("%s pushes an argument in rax around __chkstk:\n%s", sym, b)
				}
			}
		})
	}
}

// pnoneAsmFunc is the assembly of function sym (Linux "sym:" or macOS "_sym:")
// up to its end marker, or "".
func pnoneAsmFunc(asm, sym string) string {
	for _, label := range []string{"\n" + sym + ":", "\n_" + sym + ":", "\n\"" + sym + "\":", "\n\"_" + sym + "\":"} {
		if i := strings.Index(asm, label); i >= 0 {
			rest := asm[i:]
			if j := strings.Index(rest, "-- End function"); j >= 0 {
				return rest[:j]
			}
			return rest
		}
	}
	return ""
}

// TestPnoneSharedPtrBounds: a polymorphic handler shared by instances of
// other pointee sizes (KeepRef[u64] with KeepRef[bool] and KeepRef[Empty])
// states on its $pnone body only the facts every instance satisfies, as its
// C ABI wrapper does.
func TestPnoneSharedPtrBounds(t *testing.T) {
	t.Parallel()
	for _, target := range []types.Target{types.X86_64Linux, types.X86_64Windows, types.X86_64Macos, types.Aarch64Linux, types.Aarch64Macos} {
		t.Run(target.Name, func(t *testing.T) {
			e := newTestEnv()
			emptyT := e.structT("Empty")
			item := e.item("KeepRef", types.KindFunc, &types.FuncDecl{Sig: types.Signature{
				Generics: []types.GenericParam{{Name: e.in.Intern("T")}},
				Params: []types.Param{{Name: e.in.Intern("p"), Type: e.tt.Ref(e.tt.Param(0))},
					{Name: e.in.Intern("n"), Type: types.Int}},
				Result: e.tt.Ref(e.tt.Param(0)),
			}})
			refU64 := e.tt.Ref(types.U64)
			b := mir.NewBody(item, source.Span{File: 1, Start: 0, End: 1}, refU64)
			b.AddParam(refU64, e.in.Intern("p"), 0)
			b.AddParam(types.Int, e.in.Intern("n"), 0)
			f := &fnb{e: e, item: item, b: b}
			f.cur = b.AddBlock(mir.OriginBody, mir.NoDefer)
			sp := f.at(1, 1)
			c := f.local(types.Bool)
			f.assign(place(c), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.Eq, A: mir.Copy(place(2)), B: mir.Imm(types.Int, 0), Type: types.Bool}, sp)
			doneB, loopB := f.newBlock(), f.newBlock()
			f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(c)),
				Cases: f.b.AddCases(mir.SwitchCase{Value: 1, Target: doneB}), Default: loopB, Span: sp})
			f.cur = doneB
			f.assign(place(0), use(mir.Copy(place(1))), sp)
			f.ret(sp)
			f.cur = loopB
			n1 := f.local(types.Int)
			f.assign(place(n1), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.SubWrap, A: mir.Copy(place(2)), B: mir.Imm(types.Int, 1), Type: types.Int}, sp)
			f.term(mir.Terminator{Kind: mir.TermTailCall,
				Callee: mir.Callee{Kind: mir.CallDirect, Fn: mir.FnRef{Item: item, Args: f.b.AddGenericArgs(types.TypeArg(types.U64))}},
				Args:   f.b.AddArgs(mir.Arg{Operand: mir.Copy(place(1))}, mir.Arg{Operand: mir.Copy(place(n1))}),
				Dest:   place(0), Spawn: mir.NoLocal, Span: sp})
			u := &Unit{
				Funcs: []Func{
					{Symbol: "mk.main.KeepRef[u64]", Key: "main.KeepRef[u64]", Item: item, Args: []types.GenericArg{types.TypeArg(types.U64)}, Body: f.b, Pack: 0},
					{Symbol: "mk.main.KeepRef[bool]", Key: "main.KeepRef[bool]", Item: item, Args: []types.GenericArg{types.TypeArg(types.Bool)}, Pack: -1, Alias: 1},
					{Symbol: "mk.main.KeepRef[Empty]", Key: "main.KeepRef[Empty]", Item: item, Args: []types.GenericArg{types.TypeArg(emptyT)}, Pack: -1, Alias: 1},
				},
				Packs: [][]int{{0}},
			}
			ll := emit(t, e, u, target, types.Release)
			for _, sym := range []string{"mk.main.KeepRef[u64]$pnone", "mk.main.KeepRef[u64]"} {
				def := fnDefText(ll, sym)
				if def == "" {
					t.Fatalf("no %s body:\n%s", sym, ll)
				}
				head := def[:strings.IndexByte(def, '\n')]
				if strings.Contains(head, "dereferenceable(8)") || strings.Contains(head, "align 8") {
					t.Errorf("%s states the u64 instance's pointee facts its bool and Empty siblings break:\n%s", sym, head)
				}
			}
			clangC(t, target, t.TempDir(), "shared", ll, "-O3")
		})
	}
}
