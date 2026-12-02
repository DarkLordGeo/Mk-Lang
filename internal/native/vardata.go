// Why: a var global's value may point at data built at compile time that
// safe code writes at run time (an atomic or Mutex in a slice built with
// EvalArena, the elements of a mut []T a Mutex holds); constSym emits a
// const's data read-only and once per equal value, so that data would
// fault on the first write and two equal slices would share elements. The
// native backend must place it as codegen/vardata.go does.
//
// What: packEmit.varRelocSym, varDataSym, varNeeds, varFreezeSafe,
// mutWords, walkMutWords and holdsMutWord.
//
// How: as codegen/vardata.go: a relocation of a var global's value whose
// pointee may be written (its type is not Freeze-safe, or the word is a mut
// T, mut []T or *T, or a relocation of it is such) points at a private copy
// made for that relocation, writable unless it only holds such relocations;
// any other at the shared const. Copies are made deepest first on an
// explicit stack.

package native

import (
	"strconv"

	"mk/internal/types"
)

// varRelocSym is the symbol a data relocation rl of a var global's value
// points at; muts are that value's mut words.
func (pe *packEmit) varRelocSym(rl types.Reloc, muts map[uint32]bool) string {
	if muts[rl.Offset] || pe.varNeeds(rl.Data) {
		return pe.varDataSym(rl.Data, muts[rl.Offset])
	}
	return pe.constSym(rl.Data)
}

// varFrame is one copy being made: its value, whether the word pointing at
// it is mut, its own mut words, and its relocations made so far
// (rels, for Relocs[:next]).
type varFrame struct {
	cv   *types.ConstValue
	mut  bool
	muts map[uint32]bool
	rels []Reloc
	next int
}

// varDataSym is a new copy of const id for one relocation of a var
// global's value, "mk.v.<n>"; mut says the word pointing at it is mut.
func (pe *packEmit) varDataSym(id types.ConstID, mut bool) string {
	open := func(id types.ConstID, mut bool) *varFrame {
		cv := pe.consts.Get(id)
		return &varFrame{cv: cv, mut: mut, muts: pe.mutWords(cv)}
	}
	stack := []*varFrame{open(id, mut)}
	var done string
	for {
		top := stack[len(stack)-1]
		if done != "" {
			top.rels = append(top.rels, Reloc{Off: top.cv.Relocs[top.next].Offset, Sym: done, Kind: RelocAbs64})
			top.next++
			done = ""
		}
		if top.next < len(top.cv.Relocs) {
			rl := top.cv.Relocs[top.next]
			switch {
			case rl.Kind == types.RelocData && (top.muts[rl.Offset] || pe.varNeeds(rl.Data)):
				stack = append(stack, open(rl.Data, top.muts[rl.Offset]))
				continue
			case rl.Kind == types.RelocData:
				top.rels = append(top.rels, Reloc{Off: rl.Offset, Sym: pe.constSym(rl.Data), Kind: RelocAbs64})
			case rl.Kind == types.RelocFn && pe.isIoTable(top.cv.Type) && pe.deadIoEntry(rl):
				// A dead IoTable entry is the pack's trap stub, as in constRelocs.
				top.rels = append(top.rels, Reloc{Off: rl.Offset, Sym: pe.deadEntrySym(), Kind: RelocAbs64})
			case rl.Kind == types.RelocFn:
				tgt := pe.unit.Funcs[pe.funcIndex(rl.Fn.Item, rl.Fn.Args)].Symbol
				pe.markExtern(tgt)
				top.rels = append(top.rels, Reloc{Off: rl.Offset, Sym: tgt, Kind: RelocAbs64})
			}
			top.next++
			continue
		}
		pe.nconst++
		sym := "mk.v." + strconv.Itoa(pe.nconst)
		pe.defSyms[sym] = true
		raw := make([]byte, max(len(top.cv.Bytes), 1))
		copy(raw, pe.nonnullBytes(top.cv))
		writable := top.mut || !pe.varFreezeSafe(top.cv.Type)
		pe.data = append(pe.data, &DataSym{Name: sym, Bytes: raw, Relocs: top.rels, Align: max(top.cv.Align, 1), Writable: writable, Hidden: true})
		stack = stack[:len(stack)-1]
		if len(stack) == 0 {
			return sym
		}
		done = sym
	}
}

// varNeeds reports whether const id, reached through a shared word of a
// var global's value, needs a copy: its type is not Freeze-safe, or one of
// its relocations gets a copy. Memoized per pack; walked on an explicit
// stack, children first.
func (pe *packEmit) varNeeds(id types.ConstID) bool {
	if v, ok := pe.varNeed[id]; ok {
		return v
	}
	if pe.varNeed == nil {
		pe.varNeed = map[types.ConstID]bool{}
	}
	type frame struct {
		id   types.ConstID
		cv   *types.ConstValue
		muts map[uint32]bool
		next int
		need bool
	}
	open := func(id types.ConstID) frame {
		cv := pe.consts.Get(id)
		return frame{id: id, cv: cv, muts: pe.mutWords(cv), need: !pe.varFreezeSafe(cv.Type)}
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
				if v, ok := pe.varNeed[rl.Data]; ok {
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
		pe.varNeed[stack[i].id] = need
		stack = stack[:i]
		if i > 0 && need {
			stack[i-1].need = true
		}
	}
	return pe.varNeed[id]
}

// varFreezeSafe reports whether no byte of a value of type t can change
// through a shared reference: codegen's freezeSafe.
func (pe *packEmit) varFreezeSafe(t types.TypeID) bool {
	f := pe.env.Facts(t)
	return f.Freeze && !f.Interior && !f.LoanInterior && !f.MutView && !f.Allocator
}

// mutWords are the offsets of cv's relocated words whose type is mut T,
// mut []T or *T, every variant of an enum counted.
func (pe *packEmit) mutWords(cv *types.ConstValue) map[uint32]bool {
	if len(cv.Relocs) == 0 || !pe.holdsMutWord(cv.Type) {
		return nil
	}
	out := map[uint32]bool{}
	pe.walkMutWords(cv.Type, 0, out)
	return out
}

func (pe *packEmit) walkMutWords(t types.TypeID, off uint64, out map[uint32]bool) {
	if !pe.holdsMutWord(t) {
		return
	}
	ty := pe.tt.Get(t)
	switch ty.Kind {
	case types.KMut, types.KMutSlice, types.KRawPtr:
		out[uint32(off)] = true
	case types.KArray:
		es, _ := pe.sizeAlign(ty.Elem)
		if es == 0 {
			return
		}
		n := pe.reprOf(t).size / es
		for i := uint64(0); i < n; i++ {
			pe.walkMutWords(ty.Elem, off+i*es, out)
		}
	default:
		l := pe.env.Layout(t)
		if l == nil {
			return
		}
		for _, f := range l.Fields {
			pe.walkMutWords(f.Type, off+f.Offset, out)
		}
		for _, v := range l.Variants {
			for _, f := range v.Fields {
				pe.walkMutWords(f.Type, off+f.Offset, out)
			}
		}
	}
}

// holdsMutWord reports whether a value of type t holds, by value, a word of
// type mut T, mut []T or *T. Memoized per pack.
func (pe *packEmit) holdsMutWord(t types.TypeID) bool {
	if v, ok := pe.mutHold[t]; ok {
		return v
	}
	if pe.mutHold == nil {
		pe.mutHold = map[types.TypeID]bool{}
	}
	pe.mutHold[t] = false
	ty := pe.tt.Get(t)
	v := false
	switch ty.Kind {
	case types.KMut, types.KMutSlice, types.KRawPtr:
		v = true
	case types.KArray:
		v = pe.holdsMutWord(ty.Elem)
	case types.KNamed, types.KRecord, types.KOptional, types.KErrorUnion, types.KErrorSet:
		if l := pe.env.Layout(t); l != nil {
			for _, f := range l.Fields {
				v = v || pe.holdsMutWord(f.Type)
			}
			for _, vr := range l.Variants {
				for _, f := range vr.Fields {
					v = v || pe.holdsMutWord(f.Type)
				}
			}
		}
	}
	pe.mutHold[t] = v
	return v
}
