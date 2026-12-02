// Why: a callee that can fail must leave a by-value parameter's bytes as the
// caller passed them (R2), since the caller still owns them on the error
// edge. A cell changes its bytes through a shared borrow, so a callee that
// moves a non-plain value out of one and then fails hands the caller a value
// it already consumed: a shared borrow of a by-value parameter holding such
// a cell is a change.
//
// What: sharedMovesNonPlain, the cell test of holdsMutexNonPlain, with
// ownCell, rawLeaf, atomicWord and declFieldTypes.
//
// How: a cell is judged from its declaration alone (fields as written, before
// substitution) and the facts of its substituted fields, all of which the
// walk records as reads (ReadFields "all", ReadShape), never from the
// permission of the module that declares it.

package borrow

import "mk/internal/types"

// sharedMovesNonPlain reports whether t itself, not a field of it, is a cell
// through whose shared borrow a value that is not plain may be moved in or
// out: ownCell(t), with a field in its own bytes, other than the atomic word
// or raw pointer that makes it a cell, that is not plain after
// substitution (Mutex[Res], core.SpinCore[?Res], sync.Once[Res], a struct
// with a raw.Atomic beside a ?Res). Box[Res] holds Res behind its raw
// pointer, outside the bytes a by-value copy holds; a struct with no such
// field of its own, generic or not, is no cell, and a cell inside it is
// found among its fields.
func (w *walker) sharedMovesNonPlain(t types.TypeID) bool {
	ty := w.tab.Get(t)
	if ty.Kind != types.KNamed || w.items == nil {
		return false
	}
	if w.known != nil && ty.Item == w.known.Scope {
		return false // Scope's fields are synthesized (namedFields), never a cell's
	}
	w.inlineFields(t) // records the declaration's reads (ReadFields "all", ReadShape)
	decl := w.declFieldTypes(ty.Item)
	if !w.ownCell(t, decl) {
		return false
	}
	for _, d := range decl {
		if !w.rawLeaf(d) && !w.plain(w.subst(d, ty.Args)) {
			return true
		}
	}
	return false
}

// ownCell reports whether named type t changes its own bytes through a
// shared borrow: Mutex and SpinCore, and any struct or enum whose own fields
// as declared (decl) hold inline a raw pointer or an atomic word, which makes
// its bytes not Freeze by its own declaration, not by an argument's.
func (w *walker) ownCell(t types.TypeID, decl []types.TypeID) bool {
	if w.isKnown(t, func(k *types.KnownItems) types.ItemID { return k.Mutex }) ||
		w.isKnown(t, func(k *types.KnownItems) types.ItemID { return k.SpinCore }) {
		return true
	}
	for _, d := range decl {
		if w.rawLeaf(d) {
			return true
		}
	}
	return false
}

// rawLeaf reports whether declared field type d holds inline a raw pointer
// or an atomic word (atomicWord); a raw pointer counts only where the
// declaration writes it, never inside another named type.
func (w *walker) rawLeaf(d types.TypeID) bool {
	ty := w.tab.Get(d)
	switch ty.Kind {
	case types.KRawPtr:
		return true
	case types.KNamed:
		return w.atomicWord(d, map[types.TypeID]memoBit{})
	case types.KArray, types.KOptional, types.KErrorUnion:
		return ty.Elem != types.Void && ty.Elem != types.NoType && w.rawLeaf(ty.Elem)
	case types.KRecord:
		for _, f := range ty.Fields {
			if w.rawLeaf(f.Type) {
				return true
			}
		}
	}
	return false
}

// atomicWord reports whether every byte of t is an atomic word: t is a
// raw.Atomic, or an array of atomic words, or a struct or record whose
// fields, substituted, are all atomic words or void, at least one an atomic
// word (atomic.AtomicBool, atomic.Atomic[u32], Mutex[void], a struct of one
// raw.Atomic). A raw pointer is none, so a List, which holds one, is none;
// so is an enum, whose tag is no atomic word, and a type with any other
// field beside its word (Mutex[i32], an atomic word beside a plain count).
// memo holds this walk's answers; a type met again while its walk is in
// progress is none.
func (w *walker) atomicWord(t types.TypeID, memo map[types.TypeID]memoBit) bool {
	if w.isKnown(t, func(k *types.KnownItems) types.ItemID { return k.Atomic }) {
		return true
	}
	switch memo[t] {
	case memoTrue:
		return true
	case memoFalse, memoBusy:
		return false
	}
	memo[t] = memoBusy
	r := false
	ty := w.tab.Get(t)
	switch ty.Kind {
	case types.KArray:
		r = w.atomicWord(ty.Elem, memo)
	case types.KNamed, types.KRecord:
		if ty.Kind == types.KNamed {
			if _, isStruct := w.items.Get(ty.Item).Decl.(*types.StructDecl); !isStruct {
				break
			}
		}
		words, other := 0, false
		for _, f := range w.inlineFields(t) {
			if f == types.Void {
				continue
			}
			if !w.atomicWord(f, memo) {
				other = true
				break
			}
			words++
		}
		r = words > 0 && !other
	}
	memo[t] = bitOf(r)
	return r
}

// declFieldTypes is item id's fields as declared, in namedFields' order: a
// struct's fields, then every enum variant's payload fields.
func (w *walker) declFieldTypes(id types.ItemID) []types.TypeID {
	var out []types.TypeID
	switch d := w.items.Get(id).Decl.(type) {
	case *types.StructDecl:
		for _, f := range d.Fields {
			out = append(out, f.Type)
		}
	case *types.EnumDecl:
		for _, v := range d.Variants {
			for _, f := range v.Fields {
				out = append(out, f.Type)
			}
		}
	}
	return out
}
