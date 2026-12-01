// Why: codegen loads str/slice data pointers and &T/mut T words with
// !nonnull !noundef; when the native backend emits constants or initialized
// globals read by clang-compiled support/fallback packs or native instructions,
// zero-length views and zero-sized references must carry aligned non-null
// dangling pointers identical to LLVM codegen.
//
// What: packEmit.nonnullBytes and its recursive layout walker.
//
// How: mirrors codegen/nonnull.go by repairing zero non-relocated data/ref
// words for empty views and zero-size pointees while raising an ICE on invalid
// null non-empty views or sized references.

package native

import (
	"mk/internal/source"
	"mk/internal/types"
)

func (pe *packEmit) nonnullBytes(cv *types.ConstValue) []byte {
	if !pe.holdsNonnull(cv.Type) {
		return cv.Bytes
	}
	w := nativeNNWalk{pe: pe, cv: cv, b: cv.Bytes}
	if len(cv.Relocs) > 0 {
		w.reloc = make(map[uint64]bool, len(cv.Relocs))
		for _, r := range cv.Relocs {
			w.reloc[uint64(r.Offset)] = true
		}
	}
	w.walk(cv.Type, 0)
	return w.b
}

type nativeNNWalk struct {
	pe    *packEmit
	cv    *types.ConstValue
	b     []byte
	reloc map[uint64]bool
}

func (w *nativeNNWalk) walk(t types.TypeID, off uint64) {
	pe := w.pe
	if !pe.holdsNonnull(t) {
		return
	}
	ty := pe.tt.Get(t)
	switch ty.Kind {
	case types.KStr, types.KSlice, types.KMutSlice:
		if !w.null(off) {
			return
		}
		if off+16 > uint64(len(w.b)) || types.LoadUint(w.b[off+8:], 8) != 0 {
			source.ICEf(source.Span{}, "native: const %s at byte %d: a non-empty %s with a null data pointer", pe.tt.TypeString(w.cv.Type, nil), off, pe.tt.TypeString(t, nil))
		}
		align := uint32(1)
		if ty.Kind != types.KStr {
			_, align = pe.sizeAlign(ty.Elem)
		}
		w.repair(off, align)
	case types.KRef, types.KMut:
		if !w.null(off) {
			return
		}
		size, align := pe.sizeAlign(ty.Elem)
		if size != 0 {
			source.ICEf(source.Span{}, "native: const %s at byte %d: a null %s", pe.tt.TypeString(w.cv.Type, nil), off, pe.tt.TypeString(t, nil))
		}
		w.repair(off, align)
	case types.KArray:
		es, _ := pe.sizeAlign(ty.Elem)
		if es == 0 {
			return
		}
		n := pe.reprOf(t).size / es
		for i := uint64(0); i < n; i++ {
			w.walk(ty.Elem, off+i*es)
		}
	default:
		l := pe.env.Layout(t)
		if l == nil {
			return
		}
		for _, f := range l.Fields {
			w.walk(f.Type, off+f.Offset)
		}
		if !l.HasTag {
			return
		}
		if l.Tag.Niche {
			if w.null(off + l.Tag.Offset) {
				if l.Shape.Size == 16 && off+16 <= uint64(len(w.b)) && types.LoadUint(w.b[off+8:], 8) != 0 {
					source.ICEf(source.Span{}, "native: const %s at byte %d: null niche with non-zero length", pe.tt.TypeString(w.cv.Type, nil), off)
				}
				return
			}
			for _, v := range l.Variants {
				for _, f := range v.Fields {
					w.walk(f.Type, off+f.Offset)
				}
			}
			return
		}
		to := off + l.Tag.Offset
		if to+uint64(l.Tag.Size) > uint64(len(w.b)) {
			return
		}
		tag := types.LoadUint(w.b[to:], int(l.Tag.Size))
		mask := ^uint64(0) >> (64 - 8*uint(l.Tag.Size))
		for _, v := range l.Variants {
			if v.Discr&mask == tag {
				for _, f := range v.Fields {
					w.walk(f.Type, off+f.Offset)
				}
				return
			}
		}
	}
}

func (w *nativeNNWalk) null(off uint64) bool {
	if w.reloc[off] || off+8 > uint64(len(w.b)) {
		return false
	}
	return types.LoadUint(w.b[off:], 8) == 0
}

func (w *nativeNNWalk) repair(off uint64, align uint32) {
	if len(w.b) > 0 && &w.b[0] == &w.cv.Bytes[0] {
		w.b = append([]byte(nil), w.b...)
	}
	types.StoreUint(w.b[off:], 8, uint64(max(align, 1)))
}

func (pe *packEmit) holdsNonnull(t types.TypeID) bool {
	ty := pe.tt.Get(t)
	switch ty.Kind {
	case types.KStr, types.KSlice, types.KMutSlice, types.KRef, types.KMut:
		return true
	case types.KArray:
		return pe.holdsNonnull(ty.Elem)
	case types.KNamed, types.KRecord, types.KOptional, types.KErrorUnion, types.KErrorSet:
		if ty.Kind == types.KOptional && types.NicheWord(pe.tt.Kind(ty.Elem)) {
			return false
		}
		if l := pe.env.Layout(t); l != nil {
			for _, f := range l.Fields {
				if pe.holdsNonnull(f.Type) {
					return true
				}
			}
			for _, v := range l.Variants {
				for _, f := range v.Fields {
					if pe.holdsNonnull(f.Type) {
						return true
					}
				}
			}
		}
	}
	return false
}
