// Why: CleanMIR runs on cloned post-mono release MIR so orphaned panic blocks,
// redundant LocalTemp copies and dead pure temporaries are removed without
// mutating pre-Stage-7b MIR or suppressing runtime traps.
//
// What: TestCleanMIR_PrunesOrphanedPanic, TestCleanMIR_CopyPropAndDCE,
// TestCleanMIR_PreservesTrapsAndImmutability.
//
// How: lower Mk programs or construct hand-built MIR bodies, run CleanMIR, and
// assert unreachable panic removal, pure temp DCE, copy propagation with
// invalidation, trap preservation, mir.Validate and original body immutability.

package lower

import (
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/source"
	"mk/internal/types"
)

func TestCleanMIR_PrunesOrphanedPanic(t *testing.T) {
	t.Parallel()
	l := lowerSrc(t, `Sum(xs: []int, i: int): int {
	if i >= 0 && i < xs.Len() {
		return xs[i]
	}
	return 0
}
`)
	cfg := l.w.lowerCfg()
	orig := l.body("Sum")
	before := (&mir.Printer{Types: l.w.tab, Items: l.w.items}).Print(orig)
	FoldProvedBounds(cfg, orig)
	afterFold := (&mir.Printer{Types: l.w.tab, Items: l.w.items}).Print(orig)
	if !strings.Contains(afterFold, "panic bounds") {
		t.Fatalf("expected unreachable panic bounds block before CleanMIR:\n%s", afterFold)
	}
	cleaned := CleanMIR(cfg, orig)
	if cleaned == orig {
		t.Fatalf("CleanMIR returned original pointer despite unreachable panic block")
	}
	if err := cleaned.Validate(&mir.Env{Types: l.w.tab}); err != nil {
		t.Fatalf("cleaned body failed Validate: %v", err)
	}
	afterClean := (&mir.Printer{Types: l.w.tab, Items: l.w.items}).Print(cleaned)
	if strings.Contains(afterClean, "panic bounds") {
		t.Fatalf("CleanMIR failed to prune orphaned panic bounds block:\n%s", afterClean)
	}
	// orig must not be mutated by CleanMIR.
	origNow := (&mir.Printer{Types: l.w.tab, Items: l.w.items}).Print(orig)
	if origNow != afterFold {
		t.Fatalf("CleanMIR mutated input body!\nbefore:\n%s\nafter:\n%s", afterFold, origNow)
	}
	_ = before
}

func TestCleanMIR_CopyPropAndDCE(t *testing.T) {
	t.Parallel()
	tab := types.NewTable(source.NewInterner(), types.NewItems(), types.NewConstTable())
	b := mir.NewBody(1, source.Span{File: 1, Start: 0, End: 10}, types.Int)
	b.AddParam(types.Int, 0, 0) // _1
	t1 := b.AddLocal(mir.Local{Type: types.Int, Kind: mir.LocalTemp, Loop: mir.NoLoop})
	t2 := b.AddLocal(mir.Local{Type: types.Int, Kind: mir.LocalTemp, Loop: mir.NoLoop})
	deadCmp := b.AddLocal(mir.Local{Type: types.Bool, Kind: mir.LocalTemp, Loop: mir.NoLoop})
	deadImm := b.AddLocal(mir.Local{Type: types.Int, Kind: mir.LocalTemp, Loop: mir.NoLoop})
	userVar := b.AddLocal(mir.Local{Type: types.Int, Kind: mir.LocalUser, Loop: mir.NoLoop})
	trapTmp := b.AddLocal(mir.Local{Type: types.Int, Kind: mir.LocalTemp, Loop: mir.NoLoop})

	b0 := b.AddBlock(mir.OriginBody, mir.NoDefer)
	b1 := b.AddBlock(mir.OriginBody, mir.NoDefer)
	orphanPanic := b.AddBlock(mir.OriginBody, mir.NoDefer)

	b.Blocks[b0].Stmts = []mir.Statement{
		// Copy chain: t1 = copy _1; t2 = copy t1
		{Kind: mir.StAssign, Place: mir.LocalPlace(t1), Rvalue: mir.Rvalue{Kind: mir.RvUse, A: mir.Copy(mir.LocalPlace(1))}},
		{Kind: mir.StAssign, Place: mir.LocalPlace(t2), Rvalue: mir.Rvalue{Kind: mir.RvUse, A: mir.Copy(mir.LocalPlace(t1))}},
		// Pure dead temps (Lt + Imm) and their StScopeEnd.
		{Kind: mir.StAssign, Place: mir.LocalPlace(deadCmp), Rvalue: mir.Rvalue{Kind: mir.RvBinary, Bin: mir.Lt, A: mir.Copy(mir.LocalPlace(t2)), B: mir.Imm(types.Int, 10), Type: types.Bool}},
		{Kind: mir.StAssign, Place: mir.LocalPlace(deadImm), Rvalue: mir.Rvalue{Kind: mir.RvUse, A: mir.Imm(types.Int, 42)}},
		{Kind: mir.StScopeEnd, Local: deadCmp},
		{Kind: mir.StScopeEnd, Local: deadImm},
		// Trapping op must NOT be deleted even though trapTmp is unread.
		{Kind: mir.StAssign, Place: mir.LocalPlace(trapTmp), Rvalue: mir.Rvalue{Kind: mir.RvBinary, Bin: mir.Add, A: mir.Copy(mir.LocalPlace(t2)), B: mir.Imm(types.Int, 1), Type: types.Int}},
		// Non-LocalTemp store must NOT be deleted even if unread.
		{Kind: mir.StAssign, Place: mir.LocalPlace(userVar), Rvalue: mir.Rvalue{Kind: mir.RvUse, A: mir.Imm(types.Int, 99)}},
	}
	b.Blocks[b0].Term = mir.Terminator{Kind: mir.TermGoto, Target: b1}

	// b1 uses t2 across blocks (should propagate to _1, making t1 and t2 dead!).
	b.Blocks[b1].Stmts = []mir.Statement{
		{Kind: mir.StAssign, Place: mir.LocalPlace(0), Rvalue: mir.Rvalue{Kind: mir.RvUse, A: mir.Copy(mir.LocalPlace(t2))}},
	}
	b.Blocks[b1].Term = mir.Terminator{Kind: mir.TermReturn}

	b.Blocks[orphanPanic].Term = mir.Terminator{Kind: mir.TermPanic, Panic: types.PanicBounds}

	cfg := &Config{Types: tab}
	if err := b.Validate(&mir.Env{Types: tab}); err != nil {
		t.Fatalf("input MIR invalid: %v", err)
	}
	origText := (&mir.Printer{Types: tab}).Print(b)
	nb := CleanMIR(cfg, b)
	if nb == b {
		t.Fatalf("CleanMIR returned uncloned body")
	}
	if err := nb.Validate(&mir.Env{Types: tab}); err != nil {
		t.Fatalf("CleanMIR output invalid: %v", err)
	}
	if len(nb.Blocks) != 2 {
		t.Fatalf("expected orphaned panic block pruned to 2 blocks, got %d", len(nb.Blocks))
	}
	// Check _0 = copy _1 in b1 and dead pure LocalTemp stores removed.
	gotRet := nb.Blocks[1].Stmts[0].Rvalue
	if gotRet.Kind != mir.RvUse || gotRet.A.Kind != mir.OpCopy || gotRet.A.Place.Local != 1 {
		t.Fatalf("expected cross-block copy prop _0 = copy _1, got %+v", gotRet)
	}
	// Only trapping Add and LocalUser assign should remain in b0.
	if len(nb.Blocks[0].Stmts) != 2 {
		t.Fatalf("expected 2 remaining stmts (trapTmp Add + userVar), got %d:\n%s", len(nb.Blocks[0].Stmts), (&mir.Printer{Types: tab}).Print(nb))
	}
	if (&mir.Printer{Types: tab}).Print(b) != origText {
		t.Fatalf("CleanMIR mutated input body")
	}
}

func TestCleanMIR_PreservesReassignedCopyAndTraps(t *testing.T) {
	t.Parallel()
	tab := types.NewTable(source.NewInterner(), types.NewItems(), types.NewConstTable())
	b := mir.NewBody(2, source.Span{File: 1, Start: 0, End: 10}, types.Int)
	b.AddParam(types.Int, 0, 0) // _1
	v := b.AddLocal(mir.Local{Type: types.Int, Kind: mir.LocalUser, Loop: mir.NoLoop})
	saved := b.AddLocal(mir.Local{Type: types.Int, Kind: mir.LocalTemp, Loop: mir.NoLoop})

	b0 := b.AddBlock(mir.OriginBody, mir.NoDefer)
	b.Blocks[b0].Stmts = []mir.Statement{
		{Kind: mir.StAssign, Place: mir.LocalPlace(v), Rvalue: mir.Rvalue{Kind: mir.RvUse, A: mir.Copy(mir.LocalPlace(1))}},
		{Kind: mir.StAssign, Place: mir.LocalPlace(saved), Rvalue: mir.Rvalue{Kind: mir.RvUse, A: mir.Copy(mir.LocalPlace(v))}},
		// Mutate v BEFORE saved is read: saved MUST NOT be replaced with copy v.
		{Kind: mir.StAssign, Place: mir.LocalPlace(v), Rvalue: mir.Rvalue{Kind: mir.RvUse, A: mir.Imm(types.Int, 999)}},
		{Kind: mir.StAssign, Place: mir.LocalPlace(0), Rvalue: mir.Rvalue{Kind: mir.RvUse, A: mir.Copy(mir.LocalPlace(saved))}},
	}
	b.Blocks[b0].Term = mir.Terminator{Kind: mir.TermReturn}

	nb := CleanMIR(&Config{Types: tab}, b)
	last := nb.Blocks[0].Stmts[len(nb.Blocks[0].Stmts)-1]
	if last.Rvalue.A.Place.Local != saved {
		t.Fatalf("copy propagation illegally replaced reassigned local! got _%d, want _%d", last.Rvalue.A.Place.Local, saved)
	}
}
