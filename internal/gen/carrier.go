// Why: whether a type holds loans decides which written `from` sources the
// checker keeps, so spelling a fn type's flows needs the same answer the
// checker gives, and gen may not import check.
// What: run.carrier, check's isCarrier over the types gen sees, with
// whether the answer is known.
// How: a reference, slice, str, view struct, type parameter or Self holds
// loans; ?T, [N]T and E!T hold what T holds; a record, struct or enum
// holds loans when a field does, under the instance's arguments (run.subst);
// Io holds none. A struct or enum of the line's own module has no checked
// declaration at stage 4: its stage-4 view answers when a field holds
// loans, or when an enum's fields are all known to hold none; a struct
// with none may still be a view, so that answer is unknown, as is any
// other type with no declaration.

package gen

import "mk/internal/types"

// carrier reports whether t holds loans, as check's isCarrier; known is
// false when stage 4 cannot tell.
func (r *run) carrier(t types.TypeID) (holds, known bool) {
	return r.carrierSeen(t, map[types.TypeID]bool{})
}

func (r *run) carrierSeen(t types.TypeID, seen map[types.TypeID]bool) (holds, known bool) {
	tab := r.c.Types
	ty := tab.Get(t)
	switch ty.Kind {
	case types.KStr, types.KRef, types.KMut, types.KSlice, types.KMutSlice, types.KParam, types.KSelf:
		return true, true
	case types.KArray, types.KOptional, types.KErrorUnion:
		return r.carrierSeen(ty.Elem, seen)
	case types.KRecord:
		fs := make([]types.TypeID, len(ty.Fields))
		for i, f := range ty.Fields {
			fs[i] = f.Type
		}
		return r.anyCarrier(fs, nil, seen)
	case types.KNamed:
		if seen[t] {
			return false, true
		}
		seen[t] = true
		if ty.Item == r.c.Known.Io && ty.Item != types.NoItem {
			return false, true
		}
		it := r.c.Items.Get(ty.Item)
		var fs []types.TypeID
		switch d := it.Decl.(type) {
		case *types.StructDecl:
			if d.View {
				return true, true
			}
			for _, f := range d.Fields {
				fs = append(fs, f.Type)
			}
			return r.anyCarrier(fs, ty.Args, seen)
		case *types.EnumDecl:
			for _, v := range d.Variants {
				for _, f := range v.Fields {
					fs = append(fs, f.Type)
				}
			}
			return r.anyCarrier(fs, ty.Args, seen)
		case nil:
			return r.stage4Carrier(it, ty.Args, seen)
		}
	}
	return false, true
}

// stage4Carrier answers for a struct or enum of the line's own module from
// its stage-4 view.
func (r *run) stage4Carrier(it *types.Item, args []types.GenericArg, seen map[types.TypeID]bool) (holds, known bool) {
	if it.Module != r.module {
		return false, false
	}
	v, ok := r.c.World.Decl(it.ID, r.module)
	if !ok || v == nil {
		return false, false
	}
	var fs []types.TypeID
	for _, f := range v.Fields {
		fs = append(fs, f.Type)
	}
	for _, vv := range v.Variants {
		for _, f := range vv.Fields {
			fs = append(fs, f.Type)
		}
	}
	holds, known = r.anyCarrier(fs, args, seen)
	if !holds && v.Kind == types.KindStruct {
		known = false // perhaps a view
	}
	return holds, known
}

// anyCarrier: one of the field types (declared, under args) holds loans;
// otherwise known says each is known to hold none. NoType is unknown.
func (r *run) anyCarrier(fs []types.TypeID, args []types.GenericArg, seen map[types.TypeID]bool) (holds, known bool) {
	known = true
	for _, ft := range fs {
		if ft == types.NoType {
			known = false
			continue
		}
		if len(args) > 0 {
			ft, _ = r.subst(ft, args) // an error set's members never decide
		}
		h, k := r.carrierSeen(ft, seen)
		if h {
			return true, true
		}
		known = known && k
	}
	return false, known
}
