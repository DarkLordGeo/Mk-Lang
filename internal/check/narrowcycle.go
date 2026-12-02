// Why: `if T is X` narrows T to X, and every reader of the narrowing (bounds,
// facts, type expressions) follows it; a narrowing whose X names T itself
// (`if T is T`, `if T is ?T`, `if T is U { if U is T { .. } }`) would be
// followed forever. A bound of a type parameter that names a narrowed
// parameter (`U: Get[T]` inside `if T is int`) must read as the branch
// reads T, or it disagrees with the bounds asked of U there.
//
// What: namesParam and constNames (whether a type names parameter i at any
// depth), selfNarrowing (the `if T is X` whose X names T), hasNarrowing,
// narrowedBounds (a parameter's bounds under the narrowing in force) and
// narrowedGens (all of them, for the then-branch's Env).
//
// How: X is read under the enclosing narrowing first, so one test of X
// against T's own index finds a cycle through any chain of branches. X that
// is T itself always holds and narrows nothing; a bare set holding T among
// its members (`E | A`) narrows as any set; X that holds T inside a
// constructor or an error set's members never holds, E0701 at the `is`.
// Bounds are substituted through narrowArgs, the identity but for the
// narrowed parameters.

package check

import (
	"mk/internal/ast"
	"mk/internal/diag"
	"mk/internal/types"
)

// namesParam reports whether t names type parameter i, in elements,
// arguments, record fields, fn parameters and results, error sets (an error
// union's, a fn type's, a bare set's) and the type of a SizeOf length or
// const argument: every place substitution replaces it.
func (c *Checker) namesParam(t types.TypeID, i uint32) bool {
	tab := c.cfg.Types
	ty := tab.Get(t)
	switch ty.Kind {
	case types.KParam:
		return ty.Index == i
	case types.KErrorSet:
		return c.setMember(t, i)
	case types.KErrorUnion:
		return c.setMember(t, i) || c.namesParam(ty.Elem, i)
	case types.KArray:
		return c.namesParam(ty.Elem, i) || c.constNames(ty.Len, i)
	case types.KRef, types.KMut, types.KSlice, types.KMutSlice, types.KRawPtr, types.KOptional:
		return c.namesParam(ty.Elem, i)
	case types.KRecord:
		for _, f := range ty.Fields {
			if c.namesParam(f.Type, i) {
				return true
			}
		}
	case types.KNamed:
		for _, a := range ty.Args {
			if a.IsConst && c.constNames(a.Const, i) || !a.IsConst && c.namesParam(a.Type, i) {
				return true
			}
		}
	case types.KFn:
		for _, m := range tab.Members(ty.Fn.Errors) {
			if m.IsParam && m.Param == i {
				return true
			}
		}
		for _, p := range ty.Fn.Params {
			if c.namesParam(p.Type, i) {
				return true
			}
		}
		return c.namesParam(ty.Fn.Result, i)
	}
	return false
}

// constNames reports whether const argument a is a SizeOf of a type naming
// type parameter i.
func (c *Checker) constNames(a types.ConstArg, i uint32) bool {
	return a.Kind == types.CASizeOf && a.Type != types.NoType && c.namesParam(a.Type, i)
}

// selfNarrowing judges `if T is X` (T parameter idx, x read under the
// enclosing narrowing) whose x names T: same is true when x is T itself,
// which always holds and narrows nothing; bad is true when x holds T
// inside a constructor or an error union's or fn type's set, which no type
// argument meets, reported E0701. A bare set naming T is neither.
func (u *unit) selfNarrowing(c *ast.IsCond, idx int, x types.TypeID) (same, bad bool) {
	if !u.c.namesParam(x, uint32(idx)) {
		return false, false
	}
	switch t := u.tab.Get(x); {
	case t.Kind == types.KParam && int(t.Index) == idx:
		return true, false
	case t.Kind == types.KErrorSet:
		// A set holding T among its members (`E | A`) is T where T holds
		// the rest; a set's members hold nothing inside.
		return false, false
	}
	name := u.c.cfg.Interner.Str(u.env.gen[idx].Name)
	at := keywordSpan(u.fx, c.Name.Span().End, ast.TokIs)
	u.err(diag.E0701, at, "`"+u.str(x)+"` holds `"+name+"` itself, so `"+name+"` is never `"+u.str(x)+"` and the branch never runs").
		Text("param", name).Text("type", u.str(x))
	return false, true
}

// hasNarrowing reports whether env narrows any parameter.
func hasNarrowing(env *Env) bool {
	if env == nil {
		return false
	}
	for _, n := range env.narrow {
		if n != types.NoType {
			return true
		}
	}
	return false
}

// narrowedBounds is bs with every narrowed parameter of env read as its
// narrowing; bs itself when env narrows nothing.
func (c *Checker) narrowedBounds(env *Env, bs []types.Bound) []types.Bound {
	if !hasNarrowing(env) || len(bs) == 0 {
		return bs
	}
	return c.substBounds(bs, narrowArgs(c.cfg.Types, env.gen, env.narrow), types.NoType)
}

// narrowedGens is a copy of env's generics whose bounds are read under its
// narrowing, so every reader of a parameter's bounds (a loop over U:
// It[T], a fields visit, a method call) sees `It[int]` inside
// `if T is int`; env's own generics when it narrows nothing. The copy
// never aliases the signature's generics.
func (c *Checker) narrowedGens(env *Env) []types.GenericParam {
	if !hasNarrowing(env) {
		return env.gen
	}
	out := append([]types.GenericParam(nil), env.gen...)
	for j := range out {
		out[j].Bounds = c.narrowedBounds(env, out[j].Bounds)
	}
	return out
}
