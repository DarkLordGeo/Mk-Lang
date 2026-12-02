// Why: an sret slot is the caller's result memory, and the callee may keep
// its address: std.task.Enter links a scope record built in place into its
// parent, and a C function (or C++ with guaranteed copy elision) may store
// the address of the object it returns. A captures(none) on the slot lets
// LLVM treat it as private to the caller after the call, so a write through
// the kept address is lost.
// What: TestSretMayBeCaptured (no sret parameter or argument in the module
// says captures(none), over every target and profile, for an extern, a
// variadic extern, an extern called through a fn value, a Mk function that
// forwards its slot to an extern, address-taken and direct-only Mk
// definitions, the Io.Scope and Io.ScopeOf wrappers and their calls, and a
// Win64 preserve_none tail clone) and TestSretCapturedRun (a callee that
// keeps the slot's address and a later call that writes through it, run at
// -O0 and -O2: the caller reads the later write).
// How: hand-built MIR bodies over externs SretKeep (writes 1 and keeps the
// address), SretKeepV (its variadic twin) and SretPoke (writes 2 through
// the kept address); the run links IR stubs of the three with a driver.

package codegen

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

// sretAttr is one attribute of an sret slot's list: a word, or a
// parenthesised one such as align(8) or dereferenceable(32). The list ends
// at the slot's operand (% or @), the next parameter's comma, the closing
// parenthesis of the parameter list or the line's end.
const sretAttr = `(?:[^,()%@\n]|\([^()\n]*\))`

// sretCaptured matches an sret parameter or argument that says
// captures(none), wherever in its attribute list.
var sretCaptured = regexp.MustCompile(`sret\([^()\n]*\)` + sretAttr + `*?\bcaptures\(none\)`)

// sretFacts matches an sret that keeps its writable and dereferenceable
// facts: the slot's size and its dereferenceable bytes.
var sretFacts = regexp.MustCompile(`sret\(\[(\d+) x i8\]\)` + sretAttr + `*?\bwritable\b` + sretAttr +
	`*?\bdereferenceable\((\d+)\)`)

// sretUnit is, over Big (four ints) and externs SretKeep(): Big,
// SretKeepV(n: int, ...): Big and SretPoke():
//
//	Fwd(): Big { return SretKeep() }                    (the slot forwarded)
//	UseD(): int { t := SretKeep(); a := t.fa; SretPoke(); return t.fa - a }
//	UseF(): int { t := Fwd(); a := t.fa; SretPoke(); return t.fa - a }
//	UseV(): int { f := SretKeep; t := f(); a := t.fa; SretPoke(); return t.fa - a }
//	UseVa(): int { t := SretKeepV(1, 5); a := t.fa; SretPoke(); return t.fa - a }
//	MkBig(): Big { return Big{1, 2, 3, 4} }             (the C ABI definition)
//	MkBigD(): Big { return Big{5, 6, 7, 8} }            (only UseM calls it)
//	UseM(): int { t := MkBigD(); return t.fa }
//
// Each Use returns 1 when its second read sees SretPoke's 2 after the
// callee's 1, and 0 when the second read is folded into the first.
func sretUnit(e *testEnv) *Unit {
	big := e.structT("Big", types.Int, types.Int, types.Int, types.Int)
	bigItem := e.tt.Get(big).Item
	keep := e.fn("SretKeep", nil, big, 0)
	e.items.Get(keep).Decl.(*types.FuncDecl).Sig.Extern = true
	keepV := e.fn("SretKeepV", []types.TypeID{types.Int}, big, 0)
	kv := &e.items.Get(keepV).Decl.(*types.FuncDecl).Sig
	kv.Extern, kv.Variadic = true, true
	poke := e.fn("SretPoke", nil, types.Void, 0)
	e.items.Get(poke).Decl.(*types.FuncDecl).Sig.Extern = true

	fwd := e.body(e.fn("Fwd", nil, big, 0))
	fwd.callTo(direct(keep), place(0), mir.NoLocal, fwd.at(1, 3))
	fwd.ret(fwd.at(1, 3))

	// useBody builds a Use body whose result comes from call (which writes t).
	useBody := func(name string, call func(f *fnb, t mir.LocalID)) *mir.Body {
		f := e.body(e.fn(name, nil, types.Int, 0))
		t := f.local(big)
		a := f.local(types.Int)
		v := f.local(types.Void)
		call(f, t)
		fa := f.b.Place(t, mir.Projection{Kind: mir.ProjField, A: 0, Type: types.Int})
		f.assign(place(a), use(mir.Copy(fa)), f.at(2, 3))
		f.callTo(direct(poke), place(v), mir.NoLocal, f.at(3, 3))
		b := f.local(types.Int)
		f.assign(place(b), use(mir.Copy(fa)), f.at(4, 3))
		f.assign(place(0), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.SubWrap, A: mir.Copy(place(b)), B: mir.Copy(place(a)),
			Type: types.Int}, f.at(4, 3))
		f.ret(f.at(4, 3))
		return f.b
	}
	useD := useBody("UseD", func(f *fnb, t mir.LocalID) {
		f.callTo(direct(keep), place(t), mir.NoLocal, f.at(1, 3))
	})
	useF := useBody("UseF", func(f *fnb, t mir.LocalID) {
		f.callTo(direct(fwd.b.Item), place(t), mir.NoLocal, f.at(1, 3))
	})
	keepT := e.tt.Fn(types.FnType{Result: big})
	useV := useBody("UseV", func(f *fnb, t mir.LocalID) {
		fv := f.local(keepT)
		f.assign(place(fv), mir.Rvalue{Kind: mir.RvFnRef, Fn: mir.FnRef{Item: keep}, Type: keepT}, f.at(1, 3))
		f.callTo(mir.Callee{Kind: mir.CallValue, Value: mir.Copy(place(fv))}, place(t), mir.NoLocal, f.at(1, 3))
	})
	useVa := useBody("UseVa", func(f *fnb, t mir.LocalID) {
		f.callTo(direct(keepV), place(t), mir.NoLocal, f.at(1, 3), mir.Imm(types.Int, 1), mir.Imm(types.Int, 5))
	})

	mkBig := func(name string, base uint64) *fnb {
		f := e.body(e.fn(name, nil, big, 0))
		f.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: bigItem,
			Ops: f.b.AddOperands(mir.Imm(types.Int, base), mir.Imm(types.Int, base+1), mir.Imm(types.Int, base+2),
				mir.Imm(types.Int, base+3)), Type: big}, f.at(5, 3))
		f.ret(f.at(5, 3))
		return f
	}
	mkA, mkD := mkBig("MkBig", 1), mkBig("MkBigD", 5)
	useM := e.body(e.fn("UseM", nil, types.Int, 0))
	tm := useM.local(big)
	useM.callTo(direct(mkD.b.Item), place(tm), mir.NoLocal, useM.at(6, 3))
	useM.assign(place(0), use(mir.Copy(useM.b.Place(tm, mir.Projection{Kind: mir.ProjField, A: 0, Type: types.Int}))), useM.at(6, 3))
	useM.ret(useM.at(6, 3))

	u := unitOf(e, []*mir.Body{fwd.b, useD, useF, useV, useVa, mkA.b, mkD.b, useM.b}, keep, keepV, poke)
	for i := range u.Funcs {
		switch u.Funcs[i].Symbol {
		case "mk.main.MkBig":
			u.Funcs[i].AddrTaken = true
		case "mk.main.UseD", "mk.main.UseF", "mk.main.UseV", "mk.main.UseVa", "mk.main.UseM":
			u.Funcs[i].AddrTaken = true // the driver calls them by their C signature
		}
	}
	return u
}

// noSretCapture fails t when ll has an sret that says captures(none), or
// fewer than want sret parameters and arguments that keep their facts.
func noSretCapture(t *testing.T, ll string, want int) {
	t.Helper()
	for _, line := range strings.Split(ll, "\n") {
		if sretCaptured.MatchString(line) {
			t.Errorf("an sret slot says captures(none): %s", strings.TrimSpace(line))
		}
	}
	n := 0
	for _, m := range sretFacts.FindAllStringSubmatch(ll, -1) {
		if m[1] != m[2] {
			t.Errorf("sret([%s x i8]) with dereferenceable(%s)", m[1], m[2])
		}
		n++
	}
	if n < want {
		t.Errorf("%d sret slots with writable and dereferenceable, want at least %d:\n%s", n, want, ll)
	}
}

// TestSretMayBeCaptured: every sret slot in the module, declared, defined
// or passed at a call, keeps writable and dereferenceable and never says
// captures(none), whoever the callee is.
func TestSretMayBeCaptured(t *testing.T) {
	t.Parallel()
	for _, target := range types.Targets() {
		for _, prof := range []types.Profile{types.Dev, types.Release} {
			t.Run(fmt.Sprintf("%s/%d", target.Name, prof), func(t *testing.T) {
				e := newTestEnv()
				ll := emit(t, e, sretUnit(e), target, prof)
				// The extern declarations, Fwd's and both MkBig definitions,
				// and the calls of UseD, UseF, UseV, UseVa, UseM and Fwd.
				noSretCapture(t, ll, 11)
				for _, sym := range []string{"mk.main.Fwd", "mk.main.UseD", "mk.main.UseF", "mk.main.UseV", "mk.main.UseVa"} {
					if !strings.Contains(fnText(ll, sym), "sret(") {
						t.Errorf("%s passes no sret slot:\n%s", sym, fnText(ll, sym))
					}
				}
				for _, d := range []string{"SretKeep", "SretKeepV"} {
					if !regexp.MustCompile(`(?m)^declare [^@\n]*void @` + d + `\(ptr sret`).MatchString(ll) {
						t.Errorf("no declaration of %s with an sret slot", d)
					}
				}
				clangC(t, target, t.TempDir(), "sret", ll, "-O2")

				// Io.Scope and Io.ScopeOf[E] as values: the wrappers build the
				// record in their slot and Enter links it into its parent.
				e2 := newTestEnv()
				bodies, bodiless := fnValueBodies(e2)
				ll2 := emit(t, e2, unitOf(e2, bodies, bodiless...), target, prof)
				for _, w := range []string{`mk.std.core.Io:Scope.fn`, `mk.std.core.Io:ScopeOf.fn.1`} {
					def := fnText(ll2, w)
					if !strings.Contains(def, "sret(") {
						t.Errorf("the wrapper %s has no sret slot:\n%s", w, def)
					}
				}
				for _, run := range []string{"mk.main.RunS", "mk.main.RunO"} {
					if !strings.Contains(fnText(ll2, run), "sret(") {
						t.Errorf("%s passes no sret slot:\n%s", run, fnText(ll2, run))
					}
				}
				noSretCapture(t, ll2, 4)
			})
		}
	}
}

// TestSretMayBeCapturedPnone: a Win64 preserve_none tail clone that keeps a
// 24-byte result in an sret slot, and its C ABI wrapper, never say
// captures(none) on it.
func TestSretMayBeCapturedPnone(t *testing.T) {
	t.Parallel()
	e := newTestEnv()
	big := e.structT("Big3", types.Int, types.Int, types.Int)
	sl := e.tt.Slice(types.U8)
	params := []types.TypeID{sl, types.Int}
	fnT := e.tt.Fn(types.FnType{Params: []types.FnParam{{Type: sl}, {Type: types.Int}}, Result: big})
	op0 := e.fn("Op0", params, big, 0)
	op1 := e.fn("Op1", params, big, 0)
	tab, arrT := makeExportedTableIn(e, "main", true, false, "Ops", fnT, op0, op1)
	build := func(item types.ItemID) *fnb {
		f := e.body(item)
		sp := f.at(1, 1)
		c := f.local(types.Bool)
		f.assign(place(c), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.Eq, A: mir.Copy(place(2)), B: mir.Imm(types.Int, 0), Type: types.Bool}, sp)
		dB, nB := f.newBlock(), f.newBlock()
		f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(c)),
			Cases: f.b.AddCases(mir.SwitchCase{Value: 1, Target: dB}), Default: nB, Span: sp})
		f.cur = dB
		f.assign(place(0), mir.Rvalue{Kind: mir.RvAggregate, Agg: mir.AggStruct, Item: e.tt.Get(big).Item,
			Ops: f.b.AddOperands(mir.Copy(place(2)), mir.Imm(types.Int, 2), mir.Imm(types.Int, 3)), Type: big}, sp)
		f.ret(sp)
		f.cur = nB
		nn := f.local(types.Int)
		f.assign(place(nn), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.SubWrap, A: mir.Copy(place(2)), B: mir.Imm(types.Int, 1), Type: types.Int}, sp)
		tl := f.local(arrT)
		f.assign(place(tl), mir.Rvalue{Kind: mir.RvConstRef, Item: tab, Type: arrT}, sp)
		ip := f.b.Place(tl, mir.Projection{Kind: mir.ProjIndex, A: uint32(nn), Type: fnT})
		f.term(mir.Terminator{Kind: mir.TermTailCall, Callee: mir.Callee{Kind: mir.CallValue, Value: mir.Copy(ip)},
			Args: f.b.AddArgs(mir.Arg{Operand: mir.Copy(place(1))}, mir.Arg{Operand: mir.Copy(place(nn))}),
			Dest: place(0), Spawn: mir.NoLocal, Span: sp})
		return f
	}
	u := unitOf(e, []*mir.Body{build(op0).b, build(op1).b})
	u.Funcs[0].AddrTaken, u.Funcs[1].AddrTaken = true, true
	ll := emit(t, e, u, types.X86_64Windows, types.Release)
	if !strings.Contains(fnDefText(ll, "mk.main.Op0$pnone"), "sret([24 x i8])") {
		t.Fatalf("Op0$pnone keeps no sret slot:\n%s", fnDefText(ll, "mk.main.Op0$pnone"))
	}
	noSretCapture(t, ll, 3)
}

// sretStubs are the externs: SretKeep and SretKeepV write Big{1, 0, 0, 0}
// to their slot and keep its address; SretPoke writes 2 to the kept
// slot's first field.
const sretStubs = `
@sret.kept = internal global ptr null, align 8

define void @SretKeep(ptr sret([32 x i8]) align 8 %r) nounwind noinline {
  store i64 1, ptr %r, align 8
  %r1 = getelementptr inbounds i8, ptr %r, i64 8
  call void @llvm.memset.p0.i64(ptr align 8 %r1, i8 0, i64 24, i1 false)
  store ptr %r, ptr @sret.kept, align 8
  ret void
}

define void @SretKeepV(ptr sret([32 x i8]) align 8 %r, i64 %n, ...) nounwind noinline {
  call void @SretKeep(ptr sret([32 x i8]) align 8 %r)
  ret void
}

define void @SretPoke() nounwind noinline {
  %r = load ptr, ptr @sret.kept, align 8
  store i64 2, ptr %r, align 8
  ret void
}

declare void @llvm.memset.p0.i64(ptr, i8, i64, i1)

define internal void @sret.pn(i64 %v) nounwind {
  call void @h_num(i64 %v)
  call void @h_write(ptr @s.nl, i64 1)
  ret void
}
`

// sretDriver prints UseD, UseF, UseV, UseVa and UseM.
func sretDriver() string {
	s := "\n"
	fns := []string{"UseD", "UseF", "UseV", "UseVa", "UseM"}
	for _, f := range fns {
		s += "declare i64 @mk.main." + f + "()\n"
	}
	s += "\ndefine void @\"mk.std.task.Start\"(ptr %sp) noreturn nounwind {\n"
	for i, f := range fns {
		s += fmt.Sprintf("  %%v%d = call i64 @mk.main.%s()\n  call void @sret.pn(i64 %%v%d)\n", i, f, i)
	}
	return s + "  call void @h_exit(i32 0)\n  unreachable\n}\n"
}

// TestSretCapturedRun: a callee keeps its slot's address and a later call
// writes 2 through it; the caller's read after that call sees 2, not the 1
// it read before (each Use prints the difference, 1), directly,
// through a Mk function that forwards its own slot, through a fn value and
// through a variadic extern, at -O0 and -O2 (and MkBigD's 5 stays).
func TestSretCapturedRun(t *testing.T) {
	t.Parallel()
	for _, target := range runTargets {
		for _, opt := range []string{"-O0", "-O2"} {
			t.Run(target.Name+opt, func(t *testing.T) {
				if _, why := hostRunner(target); why != "" {
					skipRunner(t, why)
				}
				e := newTestEnv()
				ll := emit(t, e, sretUnit(e), target, types.Dev)
				dir := t.TempDir()
				osIR, kernel := harnessOS(target)
				objs := []string{
					clangC(t, target, dir, "support", supportLL(t, target), "-O2"),
					clangC(t, target, dir, "pack", ll, opt),
					clangC(t, target, dir, "harness", osIR+harnessRT+sretStubs+sretDriver(), "-O0"),
				}
				out, code := runExe(t, target, linkExe(t, target, dir, objs, linkOpts{kernel: kernel}), "")
				if want := "1\n1\n1\n1\n5\n"; code != 0 || out != want {
					t.Fatalf("exit %d, output\n%s\nwant\n%s", code, out, want)
				}
			})
		}
	}
}
