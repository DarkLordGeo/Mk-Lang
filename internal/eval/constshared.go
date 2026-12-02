// Why: std.dyn.SharedRef erases its object's type: its p is declared &u8 but
// points at a whole T, the type its key names. A result holding one must
// copy all of T, as a T: a copy of one u8 is read past by Get[T], and the
// read-only rule (check's E1002) would judge u8 instead of T.
//
// What: sharedRefKey, serShared (a SharedRef's serialization), erasedType
// (the type a key names) and noteKey (Key[T]'s record of the keys it made).
//
// How: the SharedRef's fields are written as any struct's are; then p's
// pointee, still to be walked, is given the T its key names: the type
// Key[T]() gave that key in this evaluation, or else the type of the const
// p points at the start of, when that type's key is the key (a SharedRef
// read from another const, whose pointee was copied as its T). A key that
// names neither is refused: a pointee is never copied as a guessed type.

package eval

import (
	"mk/internal/source"
	"mk/internal/types"
)

// sharedRefKey is std.dyn.SharedRef's stable key.
const sharedRefKey = "std.dyn.SharedRef"

// serShared writes the SharedRef of type ti at (a, off) into fr's bytes at
// at, and gives the pointee of its p the type its key names.
func (m *Machine) serShared(fr *serFrame, at uint64, a, off uint32, ti *tinfo) {
	d, _ := m.items().Get(ti.ty.Item).Decl.(*types.StructDecl)
	lay := ti.layout
	pf, kf := -1, -1
	if d != nil && len(d.Fields) == len(lay.Fields) {
		for i, f := range d.Fields {
			switch m.tab().Interner().Str(f.Name) {
			case "p":
				pf = i
			case "key":
				kf = i
			}
		}
	}
	if pf < 0 || kf < 0 || m.ti(lay.Fields[kf].Type).size != 8 {
		source.ICEf(source.Span{}, "eval: %s is not a struct of p: &u8 and key: u64", sharedRefKey)
	}
	first := len(fr.kids)
	m.serFields(fr, at, a, off, lay.Fields)
	pAt := at + lay.Fields[pf].Offset
	key := types.LoadUint(fr.v.Bytes[at+lay.Fields[kf].Offset:], 8)
	for i := first; i < len(fr.kids); i++ {
		if kid := &fr.kids[i]; uint64(fr.v.Relocs[kid.reloc].Offset) == pAt {
			kid.ti = m.ti(m.erasedType(kid.w, key))
			return
		}
	}
}

// erasedType is the type key names for the object at pointer word w: the
// type Key[T]() gave key in this evaluation, else the type of the const w
// points at the start of when its key is key. Any other key is refused.
func (m *Machine) erasedType(w, key uint64) types.TypeID {
	if t, ok := m.keyTypes[key]; ok {
		return t
	}
	if a := ptrAlloc(w); ptrOff(w) == 0 && m.mem.kindOf(a) == allocConst && m.mem.isLive(a) {
		if t := m.cfg.Consts.Get(m.mem.at(a).cid).Type; typeKey(m.tab(), t) == key {
			return t
		}
	}
	refuse(types.RefuseRawAccess, "a dyn.SharedRef whose key names no type this evaluation made")
	return types.NoType
}

// noteKey is t's type key, recorded so a SharedRef made under it can be
// serialized as a t. Two types of one evaluation with one key are an ICE
// naming both, as codegen's table of keys makes them.
func (m *Machine) noteKey(t types.TypeID) uint64 {
	k := typeKey(m.tab(), t)
	if m.keyTypes == nil {
		m.keyTypes = make(map[uint64]types.TypeID)
	}
	if prev, ok := m.keyTypes[k]; ok && prev != t {
		source.ICEf(source.Span{}, "eval: %s and %s share the type key %#016x (std.dyn.erased.Key)",
			m.tab().TypeString(prev, nil), m.tab().TypeString(t, nil), k)
	}
	m.keyTypes[k] = t
	return k
}
