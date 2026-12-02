// Why: llvm.lifetime.start.p0 and llvm.lifetime.end.p0 markers must be
// emitted cleanly for scoped local stack slots and indirect call temporaries,
// pass LLVM verification across loops/branches/tailcalls, and allow LLVM's
// StackColoring pass to merge disjoint stack allocations.
//
// What: TestLifetimeMarkersAndStackColoring and
// TestLifetimeMarkersCFGBranchesAndLoops.
//
// How: build MIR functions with sequential [512]u8 scoped locals, abi.Indirect
// aggregate call temporaries, loops, diamonds and tailcalls; inspect emitted
// LLVM IR for lifetime intrinsics, compile with clang -O2 -S
// -fverify-intermediate-code, and verify reduced frame size in machine asm.

package codegen

import (
	"regexp"
	"strconv"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

func addScopeEnd(f *fnb, l mir.LocalID, sp mir.SpanID) {
	blk := &f.b.Blocks[f.cur]
	blk.Stmts = append(blk.Stmts, mir.Statement{Kind: mir.StScopeEnd, Local: l, Span: sp})
}

func maxStackAlloc(asm string, target types.Target) int {
	var re *regexp.Regexp
	switch target.Arch {
	case types.ArchX64:
		re = regexp.MustCompile(`sub[ql]?\s+\$(\d+),\s*%rsp`)
	case types.ArchArm64:
		re = regexp.MustCompile(`sub\s+sp,\s+sp,\s+#(\d+)`)
	default:
		return -1
	}
	best := 0
	for _, m := range re.FindAllStringSubmatch(asm, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil && n > best {
			best = n
		}
	}
	return best
}

func TestLifetimeMarkersAndStackColoring(t *testing.T) {
	t.Parallel()
	e := newTestEnv()
	c512 := types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, 512), Type: types.Int}
	arr512 := e.tt.Array(c512, types.U8)
	ptrArr := e.tt.Ref(arr512)
	bigStruct := e.structT("Big512", arr512)

	sink := externIn(e, "main", "SinkPtr", []types.TypeID{ptrArr}, types.Void)
	takeBig := e.body(e.fn("TakeBig", []types.TypeID{bigStruct}, types.Void, 0))
	spBig := takeBig.at(1, 1)
	takeBigPtr := takeBig.local(e.tt.Ref(bigStruct))
	takeBigVoid := takeBig.local(types.Void)
	takeBig.assign(place(takeBigPtr), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Shared, Place: place(1)}, spBig)
	takeBig.callTo(direct(sink), place(takeBigVoid), mir.NoLocal, spBig, mir.Copy(place(takeBigPtr)))
	takeBig.ret(spBig)

	// Two disjoint [512]u8 scoped locals serialized with StScopeEnd.
	f1 := e.body(e.fn("DisjointScopes", nil, types.Void, 0))
	a := f1.local(arr512)
	b := f1.local(arr512)
	pa := f1.local(ptrArr)
	pb := f1.local(ptrArr)
	v := f1.local(types.Void)
	sp := f1.at(2, 3)

	f1.assign(place(a), mir.Rvalue{Kind: mir.RvRepeat, A: mir.Imm(types.U8, 1), Len: c512, Type: arr512}, sp)
	f1.assign(place(pa), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Shared, Place: place(a)}, sp)
	f1.callTo(direct(sink), place(v), mir.NoLocal, sp, mir.Copy(place(pa)))
	addScopeEnd(f1, a, sp)

	f1.assign(place(b), mir.Rvalue{Kind: mir.RvRepeat, A: mir.Imm(types.U8, 2), Len: c512, Type: arr512}, sp)
	f1.assign(place(pb), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Shared, Place: place(b)}, sp)
	f1.callTo(direct(sink), place(v), mir.NoLocal, sp, mir.Copy(place(pb)))
	addScopeEnd(f1, b, sp)
	f1.ret(f1.at(5, 1))

	// Sequential calls passing a 512-byte struct (abi.Indirect) from a single
	// constant-initialized source via fresh indirect call temporaries.
	f2 := e.body(e.fn("SequentialIndirect", []types.TypeID{e.tt.Ref(bigStruct)}, types.Void, 0))
	sp2 := f2.at(8, 3)
	deref := f2.b.Place(1, mir.Projection{Kind: mir.ProjDeref, Type: bigStruct})
	v2 := f2.local(types.Void)
	f2.callTo(direct(takeBig.item), place(v2), mir.NoLocal, sp2, mir.Copy(deref))
	f2.callTo(direct(takeBig.item), place(v2), mir.NoLocal, sp2, mir.Copy(deref))
	f2.ret(f2.at(10, 1))

	u := unitOf(e, []*mir.Body{f1.b, takeBig.b, f2.b}, sink)
	for _, target := range []types.Target{types.X86_64Linux, types.X86_64Windows, types.Aarch64Linux} {
		t.Run(target.Name, func(t *testing.T) {
			ll := emit(t, e, u, target, types.Release)
			ir1 := fnText(ll, "mk.main.DisjointScopes")
			if strings.Count(ir1, "@llvm.lifetime.start.p0(i64 512,") < 2 || strings.Count(ir1, "@llvm.lifetime.end.p0(i64 512,") < 2 {
				t.Fatalf("DisjointScopes missing 512B lifetime markers:\n%s", ir1)
			}
			ir2 := fnText(ll, "mk.main.SequentialIndirect")
			if !strings.Contains(ir2, "byval(") && (strings.Count(ir2, "@llvm.lifetime.start.p0(i64 512,") < 2 || strings.Count(ir2, "@llvm.lifetime.end.p0(i64 512,") < 2) {
				t.Fatalf("SequentialIndirect missing abi.Indirect lifetime markers:\n%s", ir2)
			}

			asm := clangAsm(t, target, t.TempDir(), "lt", ll, "-O2")
			if fnAsm := ret3AsmFunc(asm, "mk.main.DisjointScopes"); fnAsm != "" {
				if stk := maxStackAlloc(fnAsm, target); stk >= 1024 {
					t.Errorf("DisjointScopes frame %d bytes >= 1024 (StackColoring failed to merge):\n%s", stk, fnAsm)
				}
			} else {
				t.Fatalf("DisjointScopes missing from asm")
			}
			if fnAsm := ret3AsmFunc(asm, "mk.main.SequentialIndirect"); fnAsm != "" {
				if stk := maxStackAlloc(fnAsm, target); stk >= 1024 {
					t.Errorf("SequentialIndirect frame %d bytes >= 1024 (StackColoring failed on Indirect temps):\n%s", stk, fnAsm)
				}
			} else {
				t.Fatalf("SequentialIndirect missing from asm")
			}
		})
	}
}

func TestLifetimeMarkersCFGBranchesAndLoops(t *testing.T) {
	t.Parallel()
	e := newTestEnv()
	c64 := types.ConstArg{Kind: types.CAValue, Value: e.intConst(types.Int, 64), Type: types.Int}
	arr := e.tt.Array(c64, types.U8)
	ptrArr := e.tt.Ref(arr)
	sink := externIn(e, "main", "SinkPtr", []types.TypeID{ptrArr}, types.Void)

	// Case 1: scoped local declared outside a loop, conditionally written in
	// the loop, ended only after the loop exits (requires entry->hdr start).
	fLoop := e.body(e.fn("LoopOuterVar", []types.TypeID{types.Bool}, types.Void, 0))
	outer := fLoop.local(arr)
	p := fLoop.local(ptrArr)
	v := fLoop.local(types.Void)
	hdr := fLoop.newBlock()
	body := fLoop.newBlock()
	join := fLoop.newBlock()
	exit := fLoop.newBlock()
	sp := fLoop.at(2, 3)

	fLoop.term(mir.Terminator{Kind: mir.TermGoto, Target: hdr, Span: sp})

	fLoop.cur = hdr
	fLoop.term(mir.Terminator{
		Kind:    mir.TermSwitch,
		On:      mir.Copy(place(1)),
		Cases:   fLoop.b.AddCases(mir.SwitchCase{Value: 1, Target: body}),
		Default: exit,
		Span:    sp,
	})

	fLoop.cur = body
	fLoop.assign(place(outer), mir.Rvalue{Kind: mir.RvRepeat, A: mir.Imm(types.U8, 3), Len: c64, Type: arr}, sp)
	fLoop.term(mir.Terminator{Kind: mir.TermGoto, Target: join, Span: sp})

	fLoop.cur = join
	fLoop.assign(place(p), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Shared, Place: place(outer)}, sp)
	fLoop.callTo(direct(sink), place(v), mir.NoLocal, sp, mir.Copy(place(p)))
	fLoop.term(mir.Terminator{Kind: mir.TermGoto, Target: hdr, Span: sp})

	fLoop.cur = exit
	addScopeEnd(fLoop, outer, sp)
	fLoop.ret(sp)

	// Case 2: diamond where only one branch touches scoped local d, and join
	// executes StScopeEnd d (requires edge start on the untouched branch).
	fDia := e.body(e.fn("DiamondEdgeStart", []types.TypeID{types.Bool}, types.Void, 0))
	spDia := fDia.at(2, 3)
	d := fDia.local(arr)
	dp := fDia.local(ptrArr)
	dv := fDia.local(types.Void)
	bThen := fDia.newBlock()
	bElse := fDia.newBlock()
	bJoin := fDia.newBlock()
	fDia.term(mir.Terminator{
		Kind:    mir.TermSwitch,
		On:      mir.Copy(place(1)),
		Cases:   fDia.b.AddCases(mir.SwitchCase{Value: 1, Target: bThen}),
		Default: bElse,
		Span:    spDia,
	})
	fDia.cur = bThen
	fDia.assign(place(d), mir.Rvalue{Kind: mir.RvRepeat, A: mir.Imm(types.U8, 7), Len: c64, Type: arr}, spDia)
	fDia.assign(place(dp), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Shared, Place: place(d)}, spDia)
	fDia.callTo(direct(sink), place(dv), mir.NoLocal, spDia, mir.Copy(place(dp)))
	fDia.term(mir.Terminator{Kind: mir.TermGoto, Target: bJoin, Span: spDia})

	fDia.cur = bElse
	fDia.term(mir.Terminator{Kind: mir.TermGoto, Target: bJoin, Span: spDia})

	fDia.cur = bJoin
	addScopeEnd(fDia, d, spDia)
	fDia.ret(spDia)

	// Case 3: scoped local ended right before a musttail call (TermTailCall).
	leaf := e.fn("TailTarget", []types.TypeID{types.I64}, types.I64, 0)
	fLeaf := e.body(leaf)
	spLeaf := fLeaf.at(2, 3)
	fLeaf.assign(place(0), use(mir.Copy(place(1))), spLeaf)
	fLeaf.ret(spLeaf)

	fTail := e.body(e.fn("TailCaller", []types.TypeID{types.I64}, types.I64, 0))
	spTail := fTail.at(2, 3)
	tl := fTail.local(arr)
	tp := fTail.local(ptrArr)
	tv := fTail.local(types.Void)
	fTail.assign(place(tl), mir.Rvalue{Kind: mir.RvRepeat, A: mir.Imm(types.U8, 9), Len: c64, Type: arr}, spTail)
	fTail.assign(place(tp), mir.Rvalue{Kind: mir.RvRef, Borrow: mir.Shared, Place: place(tl)}, spTail)
	fTail.callTo(direct(sink), place(tv), mir.NoLocal, spTail, mir.Copy(place(tp)))
	addScopeEnd(fTail, tl, spTail)
	fTail.term(mir.Terminator{
		Kind:   mir.TermTailCall,
		Callee: direct(leaf),
		Args:   fTail.b.AddArgs(mir.Arg{Operand: mir.Copy(place(1))}),
		Spawn:  mir.NoLocal,
		Span:   spTail,
	})

	u := unitOf(e, []*mir.Body{fLoop.b, fDia.b, fLeaf.b, fTail.b}, sink)
	for _, target := range []types.Target{types.X86_64Linux, types.X86_64Windows} {
		ll := emit(t, e, u, target, types.Release)
		// clangAsm passes -fverify-intermediate-code so any dominance or
		// musttail ordering violation fails immediately.
		_ = clangAsm(t, target, t.TempDir(), "cfg", ll, "-O2")
		tailIR := fnText(ll, "mk.main.TailCaller")
		if !strings.Contains(tailIR, "musttail call") {
			t.Fatalf("TailCaller missing musttail:\n%s", tailIR)
		}
	}
}
