// Why: a type parameter a declaration writes as an error (`fn(): E!int` in
// a signature, a field or an alias) is an error set in every instance, so
// a type argument that is no set gives that declaration no instance, and
// the substitution that would build one has nothing to put in the set.
//
// What: declSetParam (whether a declaration names its generic parameter in
// an error set), setArgOK (a type such a parameter takes), setArgDiag (the
// E0701), and the two judgements: setArgClash at a type expression's
// arguments and infer.setArgs at a call's, a construction's or a fn
// value's.
//
// How: setWalk reads a function's signature and bounds, an interface's
// method signatures, a struct's or an enum's fields and bounds, or an
// alias's type. Only the declaration is
// read: a parameter that only a function's body names in a set is judged
// per instance, where mono builds it, since a caller's check is kept while
// the callee's signature is unchanged. A const or global initializer is
// checked again with its module, so there a same-module callee's body is
// read as well.

package check

import (
	"mk/internal/diag"
	"mk/internal/source"
	"mk/internal/types"
)

// declSetParam reports whether item it's declaration names its generic
// parameter i in an error set: a function's parameters, result, errors or
// bounds, an interface's method signatures or bounds, a struct's or an
// enum's fields or bounds, an alias's type or bounds. incomplete is set
// when an interface, struct or enum read is still being declared, so a
// false answer may change once it is.
func (c *Checker) declSetParam(it *types.Item, i uint32, rec recorder) (set, incomplete bool) {
	w := setWalk{c: c, rec: rec}
	var gens []types.GenericParam
	switch d := c.declOfItem(it).(type) {
	case *types.FuncDecl:
		if w.sigSet(&d.Sig, i) {
			return true, false
		}
		gens = d.Sig.Generics
	case *types.InterfaceDecl:
		if m := c.module(it.Module); m != nil && m.d != nil && !m.final && m.d.state[it.ID] == declBusy {
			w.incomplete = true
		}
		for k := range d.Methods {
			if w.sigSet(&d.Methods[k], i) {
				return true, false
			}
		}
		gens = d.Generics
	case *types.StructDecl:
		if w.fieldSet(it.ID, i) {
			return true, false
		}
		gens = d.Generics
	case *types.EnumDecl:
		if w.fieldSet(it.ID, i) {
			return true, false
		}
		gens = d.Generics
	case *types.AliasDecl:
		if w.member(d.Type, i) {
			return true, false
		}
		gens = d.Generics
	case nil:
		return false, true
	}
	for _, g := range gens {
		for _, b := range g.Bounds {
			for _, a := range b.Args {
				if !a.IsConst && w.member(a.Type, i) {
					return true, false
				}
			}
		}
	}
	return false, w.incomplete
}

// sigSet reports whether signature s names generic parameter i in an
// error set: in a parameter, the result or the errors.
func (w *setWalk) sigSet(s *types.Signature, i uint32) bool {
	for _, p := range s.Params {
		if w.member(p.Type, i) {
			return true
		}
	}
	if w.member(s.Result, i) {
		return true
	}
	for _, m := range w.c.cfg.Types.Members(s.Errors) {
		if m.IsParam && m.Param == i {
			return true
		}
	}
	return false
}

// setArgOK reports whether t can stand for an error-set parameter: a set,
// a type parameter (judged where it is given a type), or a type an earlier
// error or an open inference left.
func setArgOK(tab *types.Table, t types.TypeID) bool {
	switch tab.Kind(t) {
	case types.KErrorSet, types.KParam, types.KPoison, types.KInfer:
		return true
	}
	return false
}

// setArgDiag is the E0701 for argument t of it's parameter named param,
// which it's declaration writes as an error.
func (c *Checker) setArgDiag(at source.Span, it *types.Item, param source.Symbol, t types.TypeID, gens []types.GenericParam) *diag.Diagnostic {
	pn := c.cfg.Interner.Str(param)
	ts := c.cfg.Types.TypeString(t, gens)
	return diag.New(diag.E0701, at, "`"+c.cfg.Interner.Str(it.Name)+"` writes `"+pn+"` as an error, so `"+pn+"` is an error set and never `"+ts+"`").
		Text("param", pn).Text("type", ts).
		Alt("give `" + pn + "` an error set")
}

// setArgClash reports E0701 at at for each argument of type expression
// it[args] that is no set where it's declaration writes the parameter as
// an error, and whether there was one: the type is then not built. A
// struct or enum still being declared is judged again from the queue.
func (m *Module) setArgClash(x *tctx, at source.Span, it *types.Item, args []types.GenericArg) bool {
	gens := m.c.genericsOf(it)
	judge := func() (clash, incomplete bool) {
		for i, a := range args {
			if i >= len(gens) || a.IsConst || setArgOK(m.c.cfg.Types, a.Type) {
				continue
			}
			set, inc := m.c.declSetParam(it, uint32(i), x.rec)
			incomplete = incomplete || inc
			if set {
				clash = true
				x.emit(m.c.setArgDiag(at, it, gens[i].Name, a.Type, x.gens))
			}
		}
		return clash, incomplete
	}
	clash, incomplete := judge()
	if incomplete && !clash && x.sink == nil {
		m.later(x.item, func() { judge() })
	}
	return clash
}

// setArgs reports E0701 at at for each argument of the callee (in.item)
// that is no set where its declaration writes the parameter as an error,
// and whether there was none. A slot whose type expression was judged
// where it was written is skipped. In a const or global initializer, which
// the evaluator runs as soon as it is checked, a same-module callee's body
// counts as its declaration.
func (in *infer) setArgs(at source.Span) bool {
	if in.item == types.NoItem {
		return true
	}
	u := in.u
	it := u.c.cfg.Items.Get(in.item)
	good := true
	for i, g := range in.gens {
		if g.Const || i < len(in.checked) && in.checked[i] || setArgOK(u.tab, in.binds[i].Type) {
			continue
		}
		set, _ := u.c.declSetParam(it, uint32(i), u.x.rec)
		if !set && it.Module == u.m.ID && (u.it.Kind == types.KindConst || u.it.Kind == types.KindGlobal) {
			// An initializer is evaluated as soon as it is checked, and is
			// checked again whenever its module is: a same-module callee's
			// body is read here too.
			set = u.m.setNamed(it, uint32(i))
		}
		if set {
			u.b.Diags = append(u.b.Diags, u.c.setArgDiag(at, it, g.Name, in.binds[i].Type, u.x.gens))
			good = false
		}
	}
	return good
}
