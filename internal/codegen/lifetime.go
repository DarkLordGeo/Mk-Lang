// Why: scoped locals and per-call temporary buffers keep distinct entry-block
// allocas whose lifetimes are often disjoint; without lifetime markers LLVM's
// StackColoring treats them as live throughout the function and inflates stack
// frames in loops and branched code.
//
// What: fnLifetimes (computeLifetimes, lifetimeStarts, lifetimeEnd,
// prepareTerm, restoreTerm) and lifetimeStart / lifetimeEnd helpers.
//
// How: locals allocated by prologue that have a reachable StScopeEnd form a
// tracked set. A forward may-live dataflow pass over reverse postorder finds
// the entry live set of each reachable block; codegen emits
// llvm.lifetime.start.p0 before a slot's first use on any dead path and
// llvm.lifetime.end.p0 at StScopeEnd, inserting edge start markers where a
// successor expects a local already live from another predecessor.

package codegen

import (
	"math/bits"
	"slices"

	"mk/internal/llvm"
	"mk/internal/mir"
)

// fnLifetimes tracks live sets for scoped stack slots across a function's
// reachable MIR blocks so llvm.lifetime.start.p0 and llvm.lifetime.end.p0
// stay balanced and dominant on all paths.
type fnLifetimes struct {
	order  []int
	bit    []int         // dense tracked index per mir.LocalID, -1 if untracked
	locals []mir.LocalID // tracked index -> mir.LocalID
	words  int
	in     [][]uint64
	out    [][]uint64
	cur    []uint64
}

type edgeRedirect struct {
	succ mir.BlockID
	orig *llvm.Block
}

// computeLifetimes builds scoped lifetime dataflow for b when slotSize lists
// at least one non-parameter stack local with a reachable StScopeEnd.
func computeLifetimes(b *mir.Body, slotSize []uint64) *fnLifetimes {
	if len(b.Blocks) == 0 {
		return nil
	}
	rpo, order := reversePostorder(b)
	hasEnd := make([]bool, len(b.Locals))
	anyEnd := false
	for _, bi := range rpo {
		for si := range b.Blocks[bi].Stmts {
			s := &b.Blocks[bi].Stmts[si]
			if s.Kind == mir.StScopeEnd && int(s.Local) < len(hasEnd) &&
				int(s.Local) > int(b.ParamCount) && slotSize[s.Local] > 0 {
				hasEnd[s.Local] = true
				anyEnd = true
			}
		}
	}
	if !anyEnd {
		return nil
	}
	bit := make([]int, len(b.Locals))
	var locals []mir.LocalID
	for li := range b.Locals {
		if hasEnd[li] {
			bit[li] = len(locals)
			locals = append(locals, mir.LocalID(li))
		} else {
			bit[li] = -1
		}
	}
	words := (len(locals) + 63) / 64
	n := len(b.Blocks)
	in := make([][]uint64, n)
	out := make([][]uint64, n)
	for _, bi := range rpo {
		in[bi] = make([]uint64, words)
		out[bi] = make([]uint64, words)
	}
	preds := predecessors(b, rpo, order)
	cur := make([]uint64, words)
	set := func(s []uint64, l mir.LocalID) {
		if int(l) < len(bit) && bit[l] >= 0 {
			k := bit[l]
			s[k/64] |= 1 << (k % 64)
		}
	}
	clr := func(s []uint64, l mir.LocalID) {
		if int(l) < len(bit) && bit[l] >= 0 {
			k := bit[l]
			s[k/64] &^= 1 << (k % 64)
		}
	}
	for changed := true; changed; {
		changed = false
		for _, bi := range rpo {
			clear(cur)
			for _, p := range preds[bi] {
				for w := range cur {
					cur[w] |= out[p][w]
				}
			}
			for w := range cur {
				if in[bi][w] != cur[w] {
					in[bi][w] = cur[w]
					changed = true
				}
			}
			blk := &b.Blocks[bi]
			for si := range blk.Stmts {
				s := &blk.Stmts[si]
				if s.Kind == mir.StScopeEnd {
					clr(cur, s.Local)
					continue
				}
				eachStmtRuntimeLocal(b, s, func(l mir.LocalID) { set(cur, l) })
			}
			eachTermRuntimeLocal(b, &blk.Term, func(l mir.LocalID) { set(cur, l) })
			for w := range cur {
				if out[bi][w] != cur[w] {
					out[bi][w] = cur[w]
					changed = true
				}
			}
		}
	}
	return &fnLifetimes{
		order:  order,
		bit:    bit,
		locals: locals,
		words:  words,
		in:     in,
		out:    out,
		cur:    make([]uint64, words),
	}
}

func (lt *fnLifetimes) has(l mir.LocalID) bool {
	return int(l) < len(lt.bit) && lt.bit[l] >= 0
}

func (lt *fnLifetimes) isLive(l mir.LocalID) bool {
	if !lt.has(l) {
		return false
	}
	k := lt.bit[l]
	return lt.cur[k/64]&(1<<(k%64)) != 0
}

func (lt *fnLifetimes) setLive(l mir.LocalID) {
	k := lt.bit[l]
	lt.cur[k/64] |= 1 << (k % 64)
}

func (lt *fnLifetimes) clearLive(l mir.LocalID) {
	k := lt.bit[l]
	lt.cur[k/64] &^= 1 << (k % 64)
}

func (fg *fnGen) enterLifetimeBlock(bi int) {
	if fg.lt == nil || fg.lt.order[bi] < 0 {
		return
	}
	copy(fg.lt.cur, fg.lt.in[bi])
}

func (fg *fnGen) ensureLocalLive(l mir.LocalID) {
	if fg.lt == nil || fg.lt.order[fg.bi] < 0 || !fg.lt.has(l) || fg.lt.isLive(l) {
		return
	}
	fg.lt.setLive(l)
	fg.lifetimeStart(fg.slotSize[l], fg.locals[l].v)
}

func (fg *fnGen) endLocalLifetime(l mir.LocalID) {
	if fg.lt == nil || fg.lt.order[fg.bi] < 0 || !fg.lt.has(l) || !fg.lt.isLive(l) {
		return
	}
	fg.lt.clearLive(l)
	fg.lifetimeEnd(fg.slotSize[l], fg.locals[l].v)
}

func (fg *fnGen) stmtLifetimeStarts(s *mir.Statement) {
	if fg.lt == nil || fg.lt.order[fg.bi] < 0 {
		return
	}
	eachStmtRuntimeLocal(fg.b, s, fg.ensureLocalLive)
}

// prepareTermLifetimes starts any tracked locals read or written by t, and for
// each successor expecting tracked locals not yet live at the end of fg.bi,
// injects llvm.lifetime.start.p0 before transferring control.
func (fg *fnGen) prepareTermLifetimes(t *mir.Terminator) []edgeRedirect {
	lt := fg.lt
	if lt == nil || lt.order[fg.bi] < 0 {
		return nil
	}
	eachTermRuntimeLocal(fg.b, t, fg.ensureLocalLive)
	succs := fg.b.Successors(mir.BlockID(fg.bi), nil)
	if len(succs) == 0 {
		return nil
	}
	// Single-successor Goto can emit edge starts directly in fg.cur.
	if t.Kind == mir.TermGoto && int(succs[0]) < len(fg.blocks) && lt.order[succs[0]] >= 0 {
		fg.emitMissingEdgeStarts(succs[0])
		return nil
	}
	var saved []edgeRedirect
	seen := make([]mir.BlockID, 0, len(succs))
	for _, s := range succs {
		if int(s) >= len(fg.blocks) || lt.order[s] < 0 || slices.Contains(seen, s) {
			continue
		}
		seen = append(seen, s)
		if !lt.needsEdgeStart(lt.in[s]) {
			continue
		}
		tb := fg.newBlock()
		saveCur := fg.cur
		fg.cur = tb
		fg.emitMissingEdgeStarts(s)
		tb.Br(fg.blocks[s])
		fg.cur = saveCur
		saved = append(saved, edgeRedirect{succ: s, orig: fg.blocks[s]})
		fg.blocks[s] = tb
	}
	return saved
}

func (fg *fnGen) restoreTermLifetimes(saved []edgeRedirect) {
	for _, r := range saved {
		fg.blocks[r.succ] = r.orig
	}
}

func (lt *fnLifetimes) needsEdgeStart(succIn []uint64) bool {
	for w := range lt.cur {
		if succIn[w]&^lt.cur[w] != 0 {
			return true
		}
	}
	return false
}

func (fg *fnGen) emitMissingEdgeStarts(succ mir.BlockID) {
	lt := fg.lt
	succIn := lt.in[succ]
	for w, bitsVal := range succIn {
		diff := bitsVal &^ lt.cur[w]
		for diff != 0 {
			bit := bits.TrailingZeros64(diff)
			diff &^= 1 << bit
			l := lt.locals[w*64+bit]
			fg.lifetimeStart(fg.slotSize[l], fg.locals[l].v)
		}
	}
}

func (fg *fnGen) lifetimeStart(size uint64, ptr llvm.Value) {
	if size == 0 {
		return
	}
	m := fg.g.m
	fg.cur.CallFunc(m.IntrinsicFn("lifetime.start", m.Ptr()), []llvm.Value{m.ConstInt(m.I(64), size), ptr})
}

func (fg *fnGen) lifetimeEnd(size uint64, ptr llvm.Value) {
	if size == 0 {
		return
	}
	m := fg.g.m
	fg.cur.CallFunc(m.IntrinsicFn("lifetime.end", m.Ptr()), []llvm.Value{m.ConstInt(m.I(64), size), ptr})
}

func eachStmtRuntimeLocal(b *mir.Body, s *mir.Statement, fn func(mir.LocalID)) {
	switch s.Kind {
	case mir.StAssign:
		placeLocals(b, s.Place, fn)
		rv := &s.Rvalue
		switch rv.Kind {
		case mir.RvRef, mir.RvSlice, mir.RvLen, mir.RvDiscriminant:
			placeLocals(b, rv.Place, fn)
		}
		operandLocals(b, rv.A, fn)
		operandLocals(b, rv.B, fn)
		if rv.Ops.Len > 0 {
			for _, o := range b.Operands[rv.Ops.Start:rv.Ops.End()] {
				operandLocals(b, o, fn)
			}
		}
	case mir.StJoin:
		fn(s.Local)
	case mir.StAsm:
		a := &b.Asms[s.Asm]
		for _, op := range a.Operands {
			switch op.Kind {
			case mir.AsmIn:
				operandLocals(b, op.In, fn)
			case mir.AsmOut, mir.AsmLateOut:
				if op.Out.Local != mir.NoLocal {
					placeLocals(b, op.Out, fn)
				}
			case mir.AsmInOut, mir.AsmInLateOut:
				operandLocals(b, op.In, fn)
				if op.Out.Local != mir.NoLocal {
					placeLocals(b, op.Out, fn)
				}
			}
		}
	}
}

func eachTermRuntimeLocal(b *mir.Body, t *mir.Terminator, fn func(mir.LocalID)) {
	switch t.Kind {
	case mir.TermSwitch:
		operandLocals(b, t.On, fn)
	case mir.TermCall, mir.TermTailCall:
		if t.Kind == mir.TermCall && t.Spawn != mir.NoLocal {
			fn(t.Spawn)
		}
		placeLocals(b, t.Dest, fn)
		operandLocals(b, t.Callee.Value, fn)
		for _, a := range b.Args[t.Args.Start:t.Args.End()] {
			operandLocals(b, a.Operand, fn)
		}
		if t.HasErr {
			fn(t.Err.Error)
		}
	case mir.TermPanic:
		if t.HasMsg {
			operandLocals(b, t.Msg, fn)
		}
	case mir.TermReturn:
		fn(mir.ReturnLocal)
	}
}
