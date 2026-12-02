// Why: an error-set parameter of a generic callee can appear in a parameter
// type only inside error sets (`f: fn(int): E!int`). While it is unbound,
// at drops it from those sets, so the substituted type looks closed and
// smaller than the instance's: an argument judged against it alone would be
// judged against the wrong set.
// What: setsOpen, the openness of a declared parameter type through its
// error sets, openDecl, and poisonSets.
// How: walks the callee's declared type (before substitution) for error-set
// members naming a slot nothing has bound yet.

package check

import "mk/internal/types"

// setsOpen reports whether declared callee type p names, in an error set at
// any depth, an error-set parameter of this call not bound yet.
func (in *infer) setsOpen(p types.TypeID) bool {
	open := false
	in.eachSetParam(p, func(int) { open = true })
	return open
}

// openDecl reports whether declared callee type p is still open: its
// substitution mentions a variable, or one of its error sets names an
// unbound error-set parameter.
func (in *infer) openDecl(p types.TypeID) bool {
	return in.open(in.at(p)) || in.setsOpen(p)
}

// poisonSets marks every unbound error-set parameter p names as met by a
// Poison argument (poison does this for the variables of at(p)).
func (in *infer) poisonSets(p types.TypeID) {
	in.eachSetParam(p, func(i int) {
		if in.poisoned == nil {
			in.poisoned = make([]bool, len(in.binds))
		}
		in.poisoned[i] = true
	})
}

// eachSetParam calls f with the slot of each unbound error-set parameter
// named in an error set of declared type p, at any depth.
func (in *infer) eachSetParam(p types.TypeID, f func(int)) {
	tab := in.u.tab
	sets := func(es types.ErrorSetID) {
		for _, m := range tab.Members(es) {
			if i := int(m.Param); m.IsParam && i < len(in.binds) && !in.bound[i] {
				f(i)
			}
		}
	}
	ty := tab.Get(p)
	switch ty.Kind {
	case types.KRef, types.KMut, types.KSlice, types.KMutSlice, types.KRawPtr, types.KOptional, types.KArray:
		in.eachSetParam(ty.Elem, f)
	case types.KErrorUnion:
		sets(ty.Errors)
		in.eachSetParam(ty.Elem, f)
	case types.KErrorSet:
		sets(ty.Errors)
	case types.KRecord:
		for _, fd := range ty.Fields {
			in.eachSetParam(fd.Type, f)
		}
	case types.KNamed:
		for _, a := range ty.Args {
			if !a.IsConst {
				in.eachSetParam(a.Type, f)
			}
		}
	case types.KFn:
		for _, fp := range ty.Fn.Params {
			in.eachSetParam(fp.Type, f)
		}
		in.eachSetParam(ty.Fn.Result, f)
		sets(ty.Fn.Errors)
	}
}
