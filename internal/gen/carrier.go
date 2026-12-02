// Why: whether a type holds loans decides which written `from` sources the
// checker keeps, so spelling a fn type's flows needs the same answer the
// checker gives, and gen may not import check.
// What: run.carrier, check's isCarrier over the types gen sees.
// How: a reference, slice, str, view struct, type parameter or Self holds
// loans; ?T, [N]T and E!T hold what T holds; a record, struct or enum
// holds loans when a field does, under the instance's arguments (run.subst);
// Io holds none. A struct or enum with no checked declaration (the line's
// own module at stage 4) counts as holding loans, the answer that never
// makes a spelling name a source the checker keeps.

package gen

import "mk/internal/types"

// carrier reports whether t holds loans, as check's isCarrier.
func (r *run) carrier(t types.TypeID) bool { return r.carrierSeen(t, map[types.TypeID]bool{}) }

func (r *run) carrierSeen(t types.TypeID, seen map[types.TypeID]bool) bool {
	tab := r.c.Types
	ty := tab.Get(t)
	switch ty.Kind {
	case types.KStr, types.KRef, types.KMut, types.KSlice, types.KMutSlice, types.KParam, types.KSelf:
		return true
	case types.KArray, types.KOptional, types.KErrorUnion:
		return r.carrierSeen(ty.Elem, seen)
	case types.KRecord:
		for _, f := range ty.Fields {
			if r.carrierSeen(f.Type, seen) {
				return true
			}
		}
	case types.KNamed:
		if seen[t] {
			return false
		}
		seen[t] = true
		if ty.Item == r.c.Known.Io && ty.Item != types.NoItem {
			return false
		}
		field := func(ft types.TypeID) bool {
			if len(ty.Args) > 0 {
				ft, _ = r.subst(ft, ty.Args) // an error set's members never decide
			}
			return r.carrierSeen(ft, seen)
		}
		switch d := r.c.Items.Get(ty.Item).Decl.(type) {
		case *types.StructDecl:
			if d.View {
				return true
			}
			for _, f := range d.Fields {
				if field(f.Type) {
					return true
				}
			}
		case *types.EnumDecl:
			for _, v := range d.Variants {
				for _, f := range v.Fields {
					if field(f.Type) {
						return true
					}
				}
			}
		case nil:
			return true
		}
	}
	return false
}
