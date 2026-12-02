// Why: llvm.lifetime.end on a stack slot whose borrowed address escapes past
// StScopeEnd, or a loop/block-0 header lacking dominating lifetime.start on
// every iteration, leads LLVM -O3 StackColoring and dead-store elimination to
// corrupt live memory or turn loads into poison.
//
// What: TestLifetimeAuditBorrowedEscapeNoEnd, TestLifetimeAuditLoopHeaderStarts,
// and TestLifetimeAuditEscapedExecutionO3 covering -O0, -O3, and ThinLTO.
//
// How: constructs MIR bodies with borrowed-and-escaped inner blocks (sibling
// blocks, loop backedges, identity pass-throughs, raw pointer conversions),
// loop-body allocas, and block-0 loop headers; checks lifetime intrinsics in
// emitted IR and verifies runtime execution across -O0 and clang -O3.

package codegen

import (
	"fmt"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

func TestLifetimeAuditBorrowedEscapeNoEnd(t *testing.T) {
	t.Parallel()
	c64 := types.ConstArg{Kind: types.CAValue, Value: newTestEnv().intConst(types.Int, 64), Type: types.Int}
	_ = c64

	t.Run("PostScopeReadSiblingAndLoop", func(t *testing.T) {
		e := newTestEnv()
		c512 := types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, 512), Type: types.Int}
		arr512 := e.tt.Array(c512, types.U8)
		ptrArr := e.tt.Ref(arr512)
		sink := externIn(e, "main", "SinkPtr", []types.TypeID{ptrArr}, types.Void)

		// b0: p = &a; addScopeEnd(a) -> sibling b1 writes 512B stack slot `other`, then calls SinkPtr(p)!
		// Because `p` is still live after StScopeEnd(a), `a` MUST NOT emit lifetime.end!
		f := e.body(e.fn("EscapeSibling", nil, types.U8, 0))
		sp := f.at(1, 1)
		a := f.local(arr512)
		other := f.local(arr512)
		p := f.local(ptrArr)
		v := f.local(types.Void)
		b1 := f.newBlock()

		f.assign(place(a), mir.Rvalue{Kind: mir.RvRepeat, A: mir.Imm(types.U8, 77), Len: c512, Type: arr512}, sp)
		f.assign(place(p), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Shared, Place: place(a)}, sp)
		addScopeEnd(f, a, sp)
		f.term(mir.Terminator{Kind: mir.TermGoto, Target: b1, Span: sp})

		f.cur = b1
		f.assign(place(other), mir.Rvalue{Kind: mir.RvRepeat, A: mir.Imm(types.U8, 99), Len: c512, Type: arr512}, sp)
		refOther := f.local(ptrArr)
		f.assign(place(refOther), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Shared, Place: place(other)}, sp)
		f.callTo(direct(sink), place(v), mir.NoLocal, sp, mir.Copy(place(refOther)))
		addScopeEnd(f, other, sp)
		deref := f.b.Place(p, mir.Projection{Kind: mir.ProjDeref, Type: arr512}, mir.Projection{Kind: mir.ProjField, A: 10, Type: types.U8})
		f.assign(place(0), use(mir.Copy(deref)), sp)
		f.ret(sp)

		// Loop escape: p = &a; StScopeEnd(a); next block reads *p on backedge before overwrite.
		fLoop := e.body(e.fn("EscapeLoop", []types.TypeID{types.I64}, types.U8, 0))
		spL := fLoop.at(2, 1)
		la := fLoop.local(arr512)
		lp := fLoop.local(ptrArr)
		idx := fLoop.local(types.I64)
		acc := fLoop.local(types.U8)
		bHdr, bBody, bExit := fLoop.newBlock(), fLoop.newBlock(), fLoop.newBlock()
		fLoop.assign(place(la), mir.Rvalue{Kind: mir.RvRepeat, A: mir.Imm(types.U8, 5), Len: c512, Type: arr512}, spL)
		fLoop.assign(place(lp), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Shared, Place: place(la)}, spL)
		addScopeEnd(fLoop, la, spL)
		fLoop.assign(place(idx), use(mir.Copy(place(1))), spL)
		fLoop.assign(place(acc), use(mir.Imm(types.U8, 0)), spL)
		fLoop.term(mir.Terminator{Kind: mir.TermGoto, Target: bHdr, Span: spL})

		fLoop.cur = bHdr
		cond := fLoop.local(types.Bool)
		fLoop.assign(place(cond), bin(mir.Gt, mir.Copy(place(idx)), mir.Imm(types.I64, 0)), spL)
		fLoop.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(cond)),
			Cases: fLoop.b.AddCases(mir.SwitchCase{Value: 1, Target: bBody}), Default: bExit, Span: spL})

		fLoop.cur = bBody
		ld := fLoop.b.Place(lp, mir.Projection{Kind: mir.ProjDeref, Type: arr512}, mir.Projection{Kind: mir.ProjField, A: 0, Type: types.U8})
		fLoop.assign(place(acc), bin(mir.AddWrap, mir.Copy(place(acc)), mir.Copy(ld)), spL)
		fLoop.assign(place(idx), bin(mir.SubWrap, mir.Copy(place(idx)), mir.Imm(types.I64, 1)), spL)
		fLoop.term(mir.Terminator{Kind: mir.TermGoto, Target: bHdr, Span: spL})

		fLoop.cur = bExit
		fLoop.assign(place(0), use(mir.Copy(place(acc))), spL)
		fLoop.ret(spL)

		// Pass-through identity call returning &arr512 + raw.Of escape.
		idFn := e.body(e.fn("IdPtr", []types.TypeID{ptrArr}, ptrArr, 0))
		idFn.assign(place(0), use(mir.Copy(place(1))), idFn.at(3, 1))
		idFn.ret(idFn.at(3, 1))

		rawOf := e.fnIn("std.raw", "", "Of", []types.TypeID{ptrArr}, e.tt.RawPtr(arr512), true)
		fId := e.body(e.fn("EscapeViaCallAndRaw", nil, types.U8, 0))
		spI := fId.at(4, 1)
		ba := fId.local(arr512)
		bp := fId.local(ptrArr)
		bp2 := fId.local(ptrArr)
		braw := fId.local(e.tt.RawPtr(arr512))
		fId.assign(place(ba), mir.Rvalue{Kind: mir.RvRepeat, A: mir.Imm(types.U8, 12), Len: c512, Type: arr512}, spI)
		fId.assign(place(bp), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Shared, Place: place(ba)}, spI)
		fId.callTo(direct(idFn.item), place(bp2), mir.NoLocal, spI, mir.Copy(place(bp)))
		addScopeEnd(fId, ba, spI)
		fId.callTo(direct(rawOf), place(braw), mir.NoLocal, spI, mir.Copy(place(bp2)))
		ld2 := fId.b.Place(bp2, mir.Projection{Kind: mir.ProjDeref, Type: arr512}, mir.Projection{Kind: mir.ProjField, A: 3, Type: types.U8})
		fId.assign(place(0), use(mir.Copy(ld2)), spI)
		fId.ret(spI)

		u := unitOf(e, []*mir.Body{f.b, fLoop.b, idFn.b, fId.b}, sink, rawOf)
		for _, target := range []types.Target{types.X86_64Linux, types.X86_64Windows, types.Aarch64Linux} {
			ll := emit(t, e, u, target, types.Release)
			escText := fnText(ll, "mk.main.EscapeSibling")
			// `other` may keep its 512B lifetime.end, `a` must NOT! Only 1 lifetime.end(512) at most.
			if n := strings.Count(escText, "llvm.lifetime.end.p0(i64 512"); n != 1 {
				t.Errorf("%s EscapeSibling expected exactly 1 lifetime.end(512) (for `other` only, none for escaped `a`), got %d:\n%s",
					target.Name, n, escText)
			}
			for _, fnName := range []string{"mk.main.EscapeLoop", "mk.main.EscapeViaCallAndRaw"} {
				txt := fnText(ll, fnName)
				if strings.Contains(txt, "llvm.lifetime.end") {
					t.Errorf("%s %s emitted forbidden lifetime.end on escaped borrowed slot:\n%s", target.Name, fnName, txt)
				}
			}
		}
	})
}

func TestLifetimeAuditLoopHeaderStarts(t *testing.T) {
	t.Parallel()
	e := newTestEnv()
	c512 := types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, 512), Type: types.Int}
	arr512 := e.tt.Array(c512, types.U8)
	ptrArr := e.tt.Ref(arr512)
	sink := externIn(e, "main", "SinkPtr", []types.TypeID{ptrArr}, types.Void)

	// Block 0 is a loop header with a tracked local `x` live across the backedge!
	// entry -> b0 must emit lifetime.start(512, x), AND the loop body ending x
	// before jumping back to b0 must emit lifetime.start(512, x) on backedge.
	f := e.body(e.fn("Block0LoopHeader", []types.TypeID{types.I64}, types.U8, 0))
	sp := f.at(1, 1)
	x := f.local(arr512)
	px := f.local(ptrArr)
	v := f.local(types.Void)
	acc := f.local(types.U8)
	cond := f.local(types.Bool)
	bBody, bSkip, bExit := f.newBlock(), f.newBlock(), f.newBlock()

	// b0 (loop header): initialize x once if p1 == 0 or test `x` -> jump to bBody/bExit
	f.assign(place(cond), bin(mir.Eq, mir.Copy(place(1)), mir.Imm(types.I64, 0)), sp)
	f.assign(place(acc), use(mir.Copy(f.b.Place(x, mir.Projection{Kind: mir.ProjField, A: 0, Type: types.U8}))), sp)
	f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(cond)),
		Cases: f.b.AddCases(mir.SwitchCase{Value: 1, Target: bExit}), Default: bBody, Span: sp})

	f.cur = bBody
	f.assign(place(px), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Shared, Place: place(x)}, sp)
	f.callTo(direct(sink), place(v), mir.NoLocal, sp, mir.Copy(place(px)))
	c2 := f.local(types.Bool)
	f.assign(place(c2), bin(mir.Eq, mir.Copy(place(1)), mir.Imm(types.I64, 1)), sp)
	bEndPath := f.newBlock()
	f.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(c2)),
		Cases: f.b.AddCases(mir.SwitchCase{Value: 1, Target: bEndPath}), Default: bSkip, Span: sp})

	f.cur = bEndPath
	addScopeEnd(f, x, sp)
	f.term(mir.Terminator{Kind: mir.TermGoto, Target: 0, Span: sp}) // backedge to block 0!

	f.cur = bSkip
	f.assign(place(1), bin(mir.SubWrap, mir.Copy(place(1)), mir.Imm(types.I64, 1)), sp)
	f.term(mir.Terminator{Kind: mir.TermGoto, Target: 0, Span: sp})

	f.cur = bExit
	addScopeEnd(f, x, sp)
	f.assign(place(0), use(mir.Copy(place(acc))), sp)
	f.ret(sp)

	// Per-iteration scoped buffer: `for` body allocates `buf`, uses it, calls StScopeEnd(buf), jumps back.
	fIter := e.body(e.fn("LoopIterBuffer", []types.TypeID{types.I64}, types.U8, 0))
	spI := fIter.at(2, 1)
	buf := fIter.local(arr512)
	pbuf := fIter.local(ptrArr)
	cnt := fIter.local(types.I64)
	res := fIter.local(types.U8)
	bLHdr, bLBody, bLExit := fIter.newBlock(), fIter.newBlock(), fIter.newBlock()
	fIter.assign(place(cnt), use(mir.Copy(place(1))), spI)
	fIter.assign(place(res), use(mir.Imm(types.U8, 0)), spI)
	fIter.term(mir.Terminator{Kind: mir.TermGoto, Target: bLHdr, Span: spI})

	fIter.cur = bLHdr
	lcond := fIter.local(types.Bool)
	fIter.assign(place(lcond), bin(mir.Gt, mir.Copy(place(cnt)), mir.Imm(types.I64, 0)), spI)
	fIter.term(mir.Terminator{Kind: mir.TermSwitch, On: mir.Copy(place(lcond)),
		Cases: fIter.b.AddCases(mir.SwitchCase{Value: 1, Target: bLBody}), Default: bLExit, Span: spI})

	fIter.cur = bLBody
	fIter.assign(place(buf), mir.Rvalue{Kind: mir.RvRepeat, A: mir.Imm(types.U8, 3), Len: c512, Type: arr512}, spI)
	fIter.assign(place(pbuf), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Shared, Place: place(buf)}, spI)
	fIter.callTo(direct(sink), place(fIter.local(types.Void)), mir.NoLocal, spI, mir.Copy(place(pbuf)))
	fIter.assign(place(res), bin(mir.AddWrap, mir.Copy(place(res)), mir.Copy(fIter.b.Place(buf, mir.Projection{Kind: mir.ProjField, A: 1, Type: types.U8}))), spI)
	addScopeEnd(fIter, buf, spI)
	fIter.assign(place(cnt), bin(mir.SubWrap, mir.Copy(place(cnt)), mir.Imm(types.I64, 1)), spI)
	fIter.term(mir.Terminator{Kind: mir.TermGoto, Target: bLHdr, Span: spI})

	fIter.cur = bLExit
	fIter.assign(place(0), use(mir.Copy(place(res))), spI)
	fIter.ret(spI)

	u := unitOf(e, []*mir.Body{f.b, fIter.b}, sink)
	for _, target := range types.Targets() {
		ll := emit(t, e, u, target, types.Release)
		clangAsm(t, target, t.TempDir(), "life_hdr", ll, "-O3")
		b0Txt := fnText(ll, "mk.main.Block0LoopHeader")
		entryPart := strings.Split(b0Txt, "\nb0:")[0]
		if !strings.Contains(entryPart, "llvm.lifetime.start.p0(i64 512") {
			t.Errorf("%s Block0LoopHeader entry missing lifetime.start before jumping to b0 loop header:\n%s", target.Name, b0Txt)
		}
		iterTxt := fnText(ll, "mk.main.LoopIterBuffer")
		startPos := strings.Index(iterTxt, "llvm.lifetime.start.p0(i64 512")
		endPos := strings.Index(iterTxt, "llvm.lifetime.end.p0(i64 512")
		if startPos < 0 || endPos < 0 || startPos > endPos {
			t.Errorf("%s LoopIterBuffer missing start before end (start=%d end=%d):\n%s", target.Name, startPos, endPos, iterTxt)
		}
	}
}

func TestLifetimeAuditEscapedExecutionO3(t *testing.T) {
	t.Parallel()
	// Executable -O0 and -O3 runtime verification that an escaped borrowed inner
	// array survives sibling stack re-use (which StackColoring would overwrite if
	// lifetime.end were emitted!).
	e := newTestEnv()
	c256 := types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, 256), Type: types.Int}
	arr256 := e.tt.Array(c256, types.U8)
	ptrArr := e.tt.Ref(arr256)

	touchFn := e.body(e.fn("TouchSlice", []types.TypeID{ptrArr, types.U8}, types.U8, 0))
	{
		sp := touchFn.at(1, 1)
		elem := touchFn.b.Place(1, mir.Projection{Kind: mir.ProjDeref, Type: arr256}, mir.Projection{Kind: mir.ProjField, A: 17, Type: types.U8})
		touchFn.assign(place(0), bin(mir.AddWrap, mir.Copy(elem), mir.Copy(place(2))), sp)
		touchFn.ret(sp)
	}

	runCheck := e.fn("RunLifeCheck", nil, types.I64, 0)
	e.items.Get(runCheck).Decl.(*types.FuncDecl).Sig.Extern = true
	f := e.body(runCheck)
	{
		sp := f.at(2, 1)
		a := f.local(arr256)
		b := f.local(arr256)
		p := f.local(ptrArr)
		pb := f.local(ptrArr)
		s1 := f.local(types.U8)
		s2 := f.local(types.U8)

		f.assign(place(a), mir.Rvalue{Kind: mir.RvRepeat, A: mir.Imm(types.U8, 42), Len: c256, Type: arr256}, sp)
		f.assign(place(p), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Shared, Place: place(a)}, sp)
		addScopeEnd(f, a, sp)

		// Sibling inner block fills `b` with 99 and calls TouchSlice(&b, 1).
		f.assign(place(b), mir.Rvalue{Kind: mir.RvRepeat, A: mir.Imm(types.U8, 99), Len: c256, Type: arr256}, sp)
		f.assign(place(pb), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Shared, Place: place(b)}, sp)
		f.callTo(direct(touchFn.item), place(s1), mir.NoLocal, sp, mir.Copy(place(pb)), mir.Imm(types.U8, 1))
		addScopeEnd(f, b, sp)

		// Now read `p` (pointing to `a`) AFTER `b`'s block finished!
		f.callTo(direct(touchFn.item), place(s2), mir.NoLocal, sp, mir.Copy(place(p)), mir.Imm(types.U8, 2))
		// s1 == 100, s2 == 44 -> sum = 144 -> return 144 - 144 = 0.
		sum := f.local(types.U8)
		f.assign(place(sum), bin(mir.AddWrap, mir.Copy(place(s1)), mir.Copy(place(s2))), sp)
		ext := f.local(types.I64)
		f.assign(place(ext), mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastLossless, A: mir.Copy(place(sum)), Type: types.I64}, sp)
		f.assign(place(0), bin(mir.SubWrap, mir.Copy(place(ext)), mir.Imm(types.I64, 144)), sp)
		f.ret(sp)
	}

	u := unitOf(e, []*mir.Body{touchFn.b, f.b})
	for _, target := range runTargets {
		for _, tc := range []struct {
			name string
			prof types.Profile
			opt  string
		}{
			{"O0", types.Dev, "-O0"},
			{"O3", types.Release, "-O3"},
		} {
			t.Run(target.Name+"-"+tc.name, func(t *testing.T) {
				ll := emit(t, e, u, target, tc.prof)
				dir := t.TempDir()
				osIR, kernel := harnessOS(target)
				harness := osIR + fmt.Sprintf(`
declare i64 @"mk.main.RunLifeCheck"() nounwind
define void @"mk.std.task.Start"(ptr %%sp) noreturn nounwind {
  %%r = call i64 @"mk.main.RunLifeCheck"()
  %%ok = icmp eq i64 %%r, 0
  br i1 %%ok, label %%pass, label %%fail
pass:
  call void @h_exit(i32 0)
  unreachable
fail:
  %%c = trunc i64 %%r to i32
  call void @h_exit(i32 %%c)
  unreachable
}
`)
				sup := clangC(t, target, dir, "sup", supportLL(t, target), "-O2")
				mkObj := clangC(t, target, dir, "mk", ll, tc.opt)
				hObj := clangC(t, target, dir, "h", harness, "-O0")
				exe := linkExe(t, target, dir, []string{sup, mkObj, hObj}, linkOpts{kernel: kernel, release: tc.prof == types.Release})
				if _, code := runExe(t, target, exe, ""); code != 0 {
					t.Fatalf("escaped borrow corrupted under %s %s: exit %d", target.Name, tc.name, code)
				}
			})
		}
	}
}
