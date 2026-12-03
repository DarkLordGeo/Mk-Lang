// Why: a type parameter written as an error (`E!int`, `A | E`) is an error
// set in every instance, so `if E is X` with X neither a set nor a type
// parameter never holds, and its narrowing would put X where a set must be
// in every type that reads E (`fn(): E!int` with E narrowed to int).
//
// What: setMember and setWalk (whether a type names a parameter as a
// member of an error set, through the fields of a struct or enum it
// fills), standsAsSet and declaredSet (whether a parameter of an item is
// an error set, under a narrowing and as written), setClash (the
// `if T is X` that narrows a set to a non-set), narrowsTo (whether a fn
// literal's `if T is X` narrows, by the rules of selfNarrowing and
// setClash) and setNamed and namesSet (the syntax side of declaredSet).
//
// How: a parameter stands as a set when the unit's signature, a bound of
// its generics, or the syntax of the declaration that holds it (the
// enclosing function of a fn literal, its body, and the header of its
// owner type or impl) names it in an error set, or when the narrowing in
// force puts it there: a narrowing that names it in a set, or a set
// parameter narrowed to it.

package check

import (
	"mk/internal/ast"
	"mk/internal/diag"
	"mk/internal/resolve"
	"mk/internal/types"
)

// setMember reports whether t names type parameter i as a member of an
// error set (an error union's, a fn type's or a bare set), at any depth;
// an argument of a struct or enum names it there when the parameter it
// fills is one in the type's fields.
func (c *Checker) setMember(t types.TypeID, i uint32) bool {
	w := setWalk{c: c}
	return w.member(t, i)
}

// setWalk is one setMember query; seen holds the (item, parameter) pairs
// whose fields are being read, so a recursive type ends. incomplete is set
// when it reads the fields of a struct or enum still being declared, whose
// fields may not all be there yet. rec records the fields read whether
// or not they name the parameter in an error set.
type setWalk struct {
	c          *Checker
	rec        recorder
	seen       map[[2]uint32]bool
	incomplete bool
}

func (w *setWalk) member(t types.TypeID, i uint32) bool {
	tab := w.c.cfg.Types
	inSet := func(es types.ErrorSetID) bool {
		for _, m := range tab.Members(es) {
			if m.IsParam && m.Param == i {
				return true
			}
		}
		return false
	}
	ty := tab.Get(t)
	switch ty.Kind {
	case types.KErrorSet:
		return inSet(ty.Errors)
	case types.KErrorUnion:
		return inSet(ty.Errors) || w.member(ty.Elem, i)
	case types.KRef, types.KMut, types.KSlice, types.KMutSlice, types.KRawPtr, types.KOptional, types.KArray:
		return w.member(ty.Elem, i)
	case types.KRecord:
		for _, f := range ty.Fields {
			if w.member(f.Type, i) {
				return true
			}
		}
	case types.KNamed:
		for k, a := range ty.Args {
			if a.IsConst {
				continue
			}
			if w.member(a.Type, i) {
				return true
			}
			if at := tab.Get(a.Type); at.Kind == types.KParam && at.Index == i && w.fieldSet(ty.Item, uint32(k)) {
				return true
			}
		}
	case types.KFn:
		if inSet(ty.Fn.Errors) {
			return true
		}
		for _, p := range ty.Fn.Params {
			if w.member(p.Type, i) {
				return true
			}
		}
		return w.member(ty.Fn.Result, i)
	}
	return false
}

// fieldSet reports whether a field of struct or enum item names its
// parameter k in an error set.
func (w *setWalk) fieldSet(item types.ItemID, k uint32) bool {
	key := [2]uint32{uint32(item), k}
	if w.seen[key] {
		return false
	}
	if w.seen == nil {
		w.seen = map[[2]uint32]bool{}
	}
	w.seen[key] = true
	it := w.c.cfg.Items.Get(item)
	if m := w.c.module(it.Module); m != nil && m.d != nil && !m.final && m.d.state[it.ID] == declBusy {
		w.incomplete = true
	}
	var fields []types.FieldDecl
	switch d := w.c.declOfItem(it).(type) {
	case *types.StructDecl:
		fields = d.Fields
	case *types.EnumDecl:
		for _, v := range d.Variants {
			fields = append(fields, v.Fields...)
		}
	default:
		return false
	}
	w.rec.fields(it.Key, true)
	for _, f := range fields {
		if w.member(f.Type, k) {
			return true
		}
	}
	return false
}

// setClash judges `if T is X` (T parameter idx, x read under the enclosing
// narrowing) where T stands as an error set and x is neither a set nor a
// type parameter: the branch never runs, E0701 at the `is`.
func (u *unit) setClash(c *ast.IsCond, idx int, x types.TypeID) bool {
	switch u.tab.Kind(x) {
	case types.KErrorSet, types.KParam, types.KPoison:
		return false
	}
	if !u.m.standsAsSet(u.it, u.sig, u.env, uint32(idx)) {
		return false
	}
	name := u.c.cfg.Interner.Str(u.env.gen[idx].Name)
	at := keywordSpan(u.fx, c.Name.Span().End, ast.TokIs)
	u.err(diag.E0701, at, "`"+name+"` is written as an error, so it is an error set and never `"+u.str(x)+"`; the branch never runs").
		Text("param", name).Text("type", u.str(x))
	return true
}

// narrowsTo reports whether `if T is X` in item it (T parameter idx of
// env, x read under env's narrowing; sig the item's signature, nil when not
// read yet) narrows T to x: not when x is T itself or names T other than
// as a bare set's member (selfNarrowing), nor when x is neither a set nor
// a type parameter while T stands as a set (setClash). It is the judgement
// of those two without their diagnostics, for a fn literal's narrowing.
func (m *Module) narrowsTo(it *types.Item, sig *types.Signature, env *Env, idx uint32, x types.TypeID) bool {
	switch k := m.c.cfg.Types.Kind(x); {
	case k != types.KErrorSet && m.c.namesParam(x, idx):
		return false
	case k == types.KErrorSet || k == types.KParam || k == types.KPoison:
		return true
	}
	return !m.standsAsSet(it, sig, env, idx)
}

// standsAsSet reports whether parameter i of env, in item it of signature
// sig (nil when not read yet), is an error set: named in one by the
// signature, a bound, the syntax that holds the item, or env's narrowing.
func (m *Module) standsAsSet(it *types.Item, sig *types.Signature, env *Env, i uint32) bool {
	if m.declaredSet(it, sig, env.gen, i) {
		return true
	}
	for j, n := range env.narrow {
		if n == types.NoType || uint32(j) == i {
			continue
		}
		if m.c.setMember(n, i) {
			return true
		}
		if t := m.c.cfg.Types.Get(n); t.Kind == types.KParam && t.Index == i && m.declaredSet(it, sig, env.gen, uint32(j)) {
			return true
		}
	}
	return false
}

// declaredSet reports whether parameter i is named in an error set by sig,
// a bound of gens or the syntax that holds item it, as written (no
// narrowing).
func (m *Module) declaredSet(it *types.Item, sig *types.Signature, gens []types.GenericParam, i uint32) bool {
	if sig != nil {
		for _, p := range sig.Params {
			if m.c.setMember(p.Type, i) {
				return true
			}
		}
		if m.c.setMember(sig.Result, i) {
			return true
		}
		for _, mb := range m.c.cfg.Types.Members(sig.Errors) {
			if mb.IsParam && mb.Param == i {
				return true
			}
		}
	}
	for _, g := range gens {
		for _, b := range g.Bounds {
			for _, a := range b.Args {
				if !a.IsConst && m.c.setMember(a.Type, i) {
					return true
				}
			}
		}
	}
	return m.setNamed(it, i)
}

// setNamed reports whether the declaration holding item it (the enclosing
// function of a fn literal, whole, and the header of its owner) names type
// parameter i in an error set: the errors of `E!T` or a member of `A | B`.
func (m *Module) setNamed(it *types.Item, i uint32) bool {
	if it == nil || m.byItem[it.ID] == nil {
		return false
	}
	n, fx := m.nodeOf(it.ID)
	for {
		if _, ok := n.(*ast.FnLit); !ok || it.Owner == types.NoItem || m.byItem[it.Owner] == nil {
			break
		}
		it = m.c.cfg.Items.Get(it.Owner)
		n, fx = m.nodeOf(it.ID)
	}
	if namesSet(fx, n, i) {
		return true
	}
	if it.Owner == types.NoItem || m.byItem[it.Owner] == nil {
		return false
	}
	on, ofx := m.nodeOf(it.Owner)
	if d, ok := on.(*ast.ImplDecl); ok {
		// The impl's header: its methods are units of their own.
		return d.TypeParams != nil && namesSet(ofx, d.TypeParams, i) ||
			d.Interface != nil && namesSet(ofx, d.Interface, i) ||
			d.For != nil && namesSet(ofx, d.For, i)
	}
	return namesSet(fx, on, i)
}

// namesSet reports whether the syntax under n names type parameter i in an
// error set.
func namesSet(fx *fileIndex, n ast.Node, i uint32) bool {
	found := false
	var member func(ast.Node)
	member = func(n ast.Node) {
		switch n := n.(type) {
		case *ast.ParenType:
			member(n.Type)
		case *ast.ParenExpr:
			member(n.X)
		case *ast.UnionType:
			for _, t := range n.Types {
				member(t)
			}
		case *ast.BinaryExpr:
			if n.Op == ast.TokPipe {
				member(n.X)
				member(n.Y)
			}
		case *ast.PathType, *ast.Ident, *ast.FieldExpr:
			if id := n.ID(); int(id) < len(fx.info.Refs) {
				if r := fx.info.Refs[id]; r.Kind == resolve.RefTypeParam && r.A == i {
					found = true
				}
			}
		}
	}
	ast.Inspect(n, func(n ast.Node) bool {
		switch n := n.(type) {
		case nil:
			return false
		case *ast.ErrorType:
			member(n.Errors)
		case *ast.UnionType:
			member(n)
		}
		return !found
	})
	return found
}
