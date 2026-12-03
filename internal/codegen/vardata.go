// Why: a var global's value may point at data built at compile time that
// safe code writes at run time: an atomic, Atomic128, Mutex or the like in
// a slice built with EvalArena (through a shared reference), or the
// elements of a mut []T a Mutex holds. constGlobal emits a const's data
// read-only and once per equal value, so that data would fault on the
// first write, and two equal slices would share their elements.
//
// What: varInit, varData, varDatum, varCopies, varNeeds, mutWords,
// walkMutWords and holdsMutWord.
//
// How: varInit is a var global's initializer. A data relocation whose
// pointee may be written points at a private copy made for that
// relocation alone: a writable global when the pointee's type is not
// Freeze-safe or the word pointing at it is a mut T, mut []T or *T, else a
// read-only one that only holds such relocations itself. Every other
// relocation points at the shared read-only const, except a dead entry of a
// copied std.core.IoTable, which is the trap stub, as in a const
// (deadentry.go). A copy per relocation
// keeps two slices of one value apart even when the const table interned
// them as one value. The copies are made deepest first on an explicit
// stack, as constDataFirst emits a deep const, so a deep value costs heap,
// not Go stack.

package codegen

import (
	"strconv"

	"mk/internal/llvm"
	"mk/internal/types"
)

// varInit is the initializer of var global value cv: constInit, with each
// relocation that varCopies selects pointing at its own copy.
func (g *packGen) varInit(cv *types.ConstValue) llvm.Value {
	muts := g.mutWords(cv)
	return g.constInitWith(cv, func(_ int, rl types.Reloc) llvm.Value {
		if rl.Kind == types.RelocData && g.varCopies(rl.Data, muts[rl.Offset]) {
			return g.varData(rl.Data, muts[rl.Offset])
		}
		return g.relocValue(rl)
	})
}

// varFrame is one copy being made: its value, whether the word pointing at
// it is mut, its own mut words, and the pointers of its relocations made so
// far (kids[:next]).
type varFrame struct {
	cv   *types.ConstValue
	mut  bool
	muts map[uint32]bool
	kids []llvm.Value
	next int
}

// varData is a new copy of const id for one relocation of a var global's
// value; mut says the word pointing at it is a mut T, mut []T or *T.
func (g *packGen) varData(id types.ConstID, mut bool) llvm.Value {
	open := func(id types.ConstID, mut bool) *varFrame {
		cv := g.env.Consts().Get(id)
		return &varFrame{cv: cv, mut: mut, muts: g.mutWords(cv), kids: make([]llvm.Value, len(cv.Relocs))}
	}
	stack := []*varFrame{open(id, mut)}
	for {
		top := stack[len(stack)-1]
		if top.next < len(top.cv.Relocs) {
			rl := top.cv.Relocs[top.next]
			if rl.Kind == types.RelocData && g.varCopies(rl.Data, top.muts[rl.Offset]) {
				stack = append(stack, open(rl.Data, top.muts[rl.Offset]))
				continue
			}
			if g.isIoTable(top.cv.Type) && g.deadIoEntry(rl) {
				// A dead IoTable entry is the trap stub, as constInitWith
				// emits it; its function has no instance to name.
				top.kids[top.next] = g.deadEntry()
			} else {
				top.kids[top.next] = g.relocValue(rl)
			}
			top.next++
			continue
		}
		v := g.varDatum(top)
		stack = stack[:len(stack)-1]
		if len(stack) == 0 {
			return v
		}
		p := stack[len(stack)-1]
		p.kids[p.next] = v
		p.next++
	}
}

// varDatum emits fr's copy, its relocations all made: "mk.v.<n>", private,
// writable unless neither its type nor the word pointing at it allows a
// write. Over a page on Windows it is placed as defineGlobal places a var.
func (g *packGen) varDatum(fr *varFrame) llvm.Value {
	cv := fr.cv
	init := g.constInitWith(cv, func(i int, _ types.Reloc) llvm.Value { return fr.kids[i] })
	writable := fr.mut || !g.freezeSafe(cv.Type)
	align, sec := max(cv.Align, 1), ""
	if g.bigStatic(align) {
		init, sec, align = g.padStatic(init, uint64(len(cv.Bytes)), align), staticSection(align, !writable), pageBytes
	}
	g.nconst++
	gl := g.m.AddGlobal("mk.v."+strconv.Itoa(g.nconst), llvm.GlobalAttrs{Linkage: llvm.Private, Constant: !writable,
		UnnamedAddr: !writable, Align: align, Type: init.Ty, Init: init, Section: sec})
	v := g.m.GlobalRef(gl)
	if sec != "" {
		g.m.CompilerUsed(v) // pinned (staticPin)
	}
	return v
}

// varCopies reports whether a relocation of a var global's value to const
// id gets a copy: the word is mut (mut), or the pointee needs one
// (varNeeds).
func (g *packGen) varCopies(id types.ConstID, mut bool) bool {
	return mut || g.varNeeds(id)
}

// varNeeds reports whether const id, reached through a shared word of a
// var global's value, needs a copy: its type is not Freeze-safe, or one of
// its relocations gets a copy. Memoized per pack; walked on an explicit
// stack, children first. Const values form no cycle.
func (g *packGen) varNeeds(id types.ConstID) bool {
	if v, ok := g.varNeed[id]; ok {
		return v
	}
	if g.varNeed == nil {
		g.varNeed = map[types.ConstID]bool{}
	}
	ct := g.env.Consts()
	type frame struct {
		id   types.ConstID
		cv   *types.ConstValue
		muts map[uint32]bool
		next int
		need bool
	}
	open := func(id types.ConstID) frame {
		cv := ct.Get(id)
		return frame{id: id, cv: cv, muts: g.mutWords(cv), need: !g.freezeSafe(cv.Type)}
	}
	stack := []frame{open(id)}
	for len(stack) > 0 {
		i := len(stack) - 1
		child := types.NoConst
		for stack[i].next < len(stack[i].cv.Relocs) && !stack[i].need && child == types.NoConst {
			rl := stack[i].cv.Relocs[stack[i].next]
			stack[i].next++
			switch {
			case rl.Kind != types.RelocData:
			case stack[i].muts[rl.Offset]:
				stack[i].need = true
			default:
				if v, ok := g.varNeed[rl.Data]; ok {
					stack[i].need = v
				} else {
					child = rl.Data
				}
			}
		}
		if child != types.NoConst {
			stack = append(stack, open(child))
			continue
		}
		need := stack[i].need
		g.varNeed[stack[i].id] = need
		stack = stack[:i]
		if i > 0 && need {
			stack[i-1].need = true
		}
	}
	return g.varNeed[id]
}

// mutWords are the offsets of cv's relocated words whose type is mut T,
// mut []T or *T: a write through them is safe code's (mut) or unsafe
// code's (*T) to make. Every variant of an enum counts, so it may say more
// than the value's own variant holds, never less.
func (g *packGen) mutWords(cv *types.ConstValue) map[uint32]bool {
	if len(cv.Relocs) == 0 || !g.holdsMutWord(cv.Type) {
		return nil
	}
	out := map[uint32]bool{}
	g.walkMutWords(cv.Type, 0, out)
	return out
}

// walkMutWords adds to out the offsets, from off, of the mut words of a
// value of type t.
func (g *packGen) walkMutWords(t types.TypeID, off uint64, out map[uint32]bool) {
	if !g.holdsMutWord(t) {
		return
	}
	ty := g.tt.Get(t)
	switch ty.Kind {
	case types.KMut, types.KMutSlice, types.KRawPtr:
		out[uint32(off)] = true
	case types.KArray:
		es, _ := g.sizeAlign(ty.Elem)
		if es == 0 {
			return
		}
		n := g.reprOf(t).size / es
		for i := uint64(0); i < n; i++ {
			g.walkMutWords(ty.Elem, off+i*es, out)
		}
	default:
		l := g.env.Layout(t)
		if l == nil {
			return
		}
		for _, f := range l.Fields {
			g.walkMutWords(f.Type, off+f.Offset, out)
		}
		for _, v := range l.Variants {
			for _, f := range v.Fields {
				g.walkMutWords(f.Type, off+f.Offset, out)
			}
		}
	}
}

// holdsMutWord reports whether a value of type t holds, by value, a word of
// type mut T, mut []T or *T. Memoized per pack; a type never holds itself by
// value.
func (g *packGen) holdsMutWord(t types.TypeID) bool {
	if v, ok := g.mutHold[t]; ok {
		return v
	}
	if g.mutHold == nil {
		g.mutHold = map[types.TypeID]bool{}
	}
	g.mutHold[t] = false
	ty := g.tt.Get(t)
	v := false
	switch ty.Kind {
	case types.KMut, types.KMutSlice, types.KRawPtr:
		v = true
	case types.KArray:
		v = g.holdsMutWord(ty.Elem)
	case types.KNamed, types.KRecord, types.KOptional, types.KErrorUnion, types.KErrorSet:
		if l := g.env.Layout(t); l != nil {
			for _, f := range l.Fields {
				v = v || g.holdsMutWord(f.Type)
			}
			for _, vr := range l.Variants {
				for _, f := range vr.Fields {
					v = v || g.holdsMutWord(f.Type)
				}
			}
		}
	}
	g.mutHold[t] = v
	return v
}
