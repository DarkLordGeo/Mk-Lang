// Why: a field read through a reference that holds a place's loan is read at
// the place's level, as a field of that place, and a call may hand back a
// reference to a value below the place that holds the same loan. That reading
// is right whatever the call did only when no value of the place's type can
// lie below a value of that type.
//
// What: selfReach, whether a type can reach a value of its own type through
// the references, boxes and collections it holds at any depth, or holds
// something whose referents the compiler cannot see.
//
// How: a closed-world walk of the type's components. Inline parts (fields,
// enum payloads, ?T, E!T, arrays, records) stay at the type's own level; a
// reference, a slice, and the type arguments of a std view (Box, List, Map
// and the other containers) lead below it. Meeting the type itself below its
// own level answers yes, so mutual recursion (H -> G -> ?&H) does. So does
// every opaque component, wherever it is met: a type parameter or Self, a raw
// pointer, a fn type, an allocator, a mut or loan-interior view, a view
// declared outside std, a std view with no type argument (dyn.SharedRef, a
// dyn.OfShared type), an item with no struct or enum declaration, or a std
// view whose type arguments are any of these. A view outside std keeps what
// its unsafe code makes of it, and neither its fields nor its type arguments
// need name it: Link[T] may keep a T's address as a uint or a &u8, Any[Tag]
// any T's. A walk past maxReferents types answers yes.

package borrow

import "mk/internal/types"

// selfReach reports whether a value of type t can reach a value of type t
// (both through any ?T) below its own bytes, or holds an opaque component;
// true for NoType. Memoized per type.
func (w *walker) selfReach(t types.TypeID) bool {
	if t == types.NoType {
		return true
	}
	for w.tab.Kind(t) == types.KOptional {
		t = w.tab.Get(t).Elem
	}
	if b, ok := w.selfR[t]; ok {
		return b
	}
	r := w.selfReachWalk(t)
	w.selfR[t] = r
	return r
}

// selfReachWalk is selfReach's walk from root: below is set on a type met
// behind at least one reference or std view.
func (w *walker) selfReachWalk(root types.TypeID) bool {
	type node struct {
		t     types.TypeID
		below bool
	}
	seen := map[node]bool{}
	work := []node{{root, false}}
	for len(work) > 0 {
		n := work[len(work)-1]
		work = work[:len(work)-1]
		if seen[n] {
			continue
		}
		if len(seen) >= maxReferents {
			return true
		}
		seen[n] = true
		if n.below && n.t == root {
			return true
		}
		ty := w.tab.Get(n.t)
		switch ty.Kind {
		case types.KParam, types.KSelf, types.KRawPtr, types.KFn, types.KInfer, types.KPoison, types.KNone:
			return true
		case types.KRef, types.KMut, types.KSlice, types.KMutSlice:
			work = append(work, node{ty.Elem, true})
		case types.KOptional, types.KArray, types.KErrorUnion:
			if ty.Elem != types.NoType {
				work = append(work, node{ty.Elem, n.below})
			}
		case types.KRecord:
			for _, f := range ty.Fields {
				work = append(work, node{f.Type, n.below})
			}
		case types.KNamed:
			args, opaque, std := w.selfReachNamed(n.t, ty)
			if opaque {
				return true
			}
			if std {
				for _, a := range args {
					work = append(work, node{a, true})
				}
				continue
			}
			for _, f := range w.inlineFields(n.t) {
				work = append(work, node{f, n.below})
			}
		}
	}
	return false
}

// selfReachNamed classifies named type t for selfReach: opaque when the walk
// cannot see what it reaches (an allocator, a mut or loan-interior view, a
// view declared outside std, a std view with no type argument, an item with
// no struct or enum declaration); std with its type arguments when it is a
// generic std view, whose storage holds values of those types; else neither,
// and its inline fields are walked.
func (w *walker) selfReachNamed(t types.TypeID, ty *types.Type) (args []types.TypeID, opaque, std bool) {
	f := w.factsOf(t)
	if f.Allocator || f.MutView || f.View && f.LoanInterior || w.items == nil || ty.Item == types.NoItem {
		return nil, true, false
	}
	it := w.items.Get(ty.Item)
	switch it.Decl.(type) {
	case *types.StructDecl, *types.EnumDecl:
	default:
		return nil, true, false
	}
	if !f.View {
		return nil, false, false
	}
	if m := w.items.Module(it.Module); m == nil || !m.Std {
		// A view outside std keeps what its own unsafe code makes of it; its
		// fields and type arguments need not show it (a T's address kept as
		// a uint, Any[Tag] keeping any T's).
		return nil, true, false
	}
	for _, a := range ty.Args {
		if !a.IsConst {
			args = append(args, a.Type)
		}
	}
	if len(args) == 0 {
		// A view's storage is what its unsafe code makes of it; with no type
		// argument its type names none of it (dyn.SharedRef holds the
		// address of any T as a &u8).
		return nil, true, false
	}
	return args, false, true
}
