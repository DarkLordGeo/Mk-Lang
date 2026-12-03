// Why: a result that is a struct or record may carry loans from different
// sources in different fields; a per-field clause `from (f: a, g: b.c)`
// says which, so borrow can split the result instead of tying every field
// to every source.
//
// What: splitShape (the struct or record a clause names fields of, through
// ?T and E!T), perFieldFlows (stage 5: E0203 for an unknown field or a
// result with no fields, E0206 for a field named twice, E0607 for a field
// that holds no loans), fieldFlowText and fieldClauseText (spelling).
//
// How: each field's sources are read as a flat clause's (fromSource). The
// result is types.Flows.Fields, sorted by field, with Flows.Sources the
// union in that order, so two spellings that differ in clause order are one
// signature. A view result is split as a struct is.

package check

import (
	"slices"
	"strings"

	"mk/internal/diag"
	"mk/internal/source"
	"mk/internal/types"
)

// splitShape is the struct or record a per-field clause names fields of:
// the result through ?T and E!T (before substitution). Field types are
// as written, so a type parameter stays a parameter. A record has no owner.
type splitShape struct {
	t      types.TypeID
	owner  *types.Item
	fields []types.FieldDecl
}

func (fn flowFn) accessFrom() accessFrom {
	return accessFrom{module: fn.mod, item: fn.requester}
}

func (c *Checker) splitShapeOf(r types.TypeID) (splitShape, bool) {
	tab := c.cfg.Types
	for tab.Kind(r) == types.KOptional || tab.Kind(r) == types.KErrorUnion {
		r = tab.Get(r).Elem
	}
	sh := splitShape{t: r}
	ty := tab.Get(r)
	switch ty.Kind {
	case types.KNamed:
		it := c.cfg.Items.Get(ty.Item)
		d, ok := it.Decl.(*types.StructDecl)
		if !ok {
			return sh, false
		}
		sh.owner = it
		sh.fields = d.Fields
		return sh, true
	case types.KRecord:
		for _, f := range ty.Fields {
			sh.fields = append(sh.fields, types.FieldDecl{Name: f.Name, Type: f.Type})
		}
		return sh, true
	}
	return sh, false
}

// perFieldFlows is stage 5 for a per-field clause: it fills fl.Fields and
// fl.Sources (the union) and returns ds with the clause's diagnostics; any
// diagnostic marks fl.ClauseError, so borrow skips the body's boundary
// check as it does for E0607.
func (c *Checker) perFieldFlows(fn flowFn, p *preds, fields []fieldSrcClause, fl *types.Flows, ds []*diag.Diagnostic) []*diag.Diagnostic {
	sig := fn.sig
	tab := c.cfg.Types
	in := c.cfg.Interner
	sh, ok := c.splitShapeOf(sig.Result)
	if !ok {
		// A result that is no struct or record has no field to name.
		for _, f := range fields {
			name := in.Str(f.name)
			ds = append(ds, diag.New(diag.E0203, f.at, "no field `"+name+"` in "+tab.TypeString(sig.Result, sig.Generics)+
				": a per-field `from` names fields of a struct or record result").
				Text("type", tab.TypeString(sig.Result, sig.Generics)).Fact("members", diag.TextList()))
		}
		fl.ClauseError = true
		return ds
	}
	// A view result takes a per-field clause as a struct does: what it
	// keeps outside its fields is no field and
	// cannot be named, so borrow gives it every source of the clause
	// (internal/borrow fields.go shapeOf, resultFV).
	from := fn.accessFrom()
	visible := func(f types.FieldDecl) bool {
		if sh.owner == nil {
			return true
		}
		return (sh.owner.Module == from.module || f.Exported) && c.canSeeField(from, sh.owner, f) != accessSealed
	}
	var names []string // the fields this module may name
	for _, f := range sh.fields {
		if visible(f) {
			names = append(names, in.Str(f.Name))
		}
	}
	seen := map[int]bool{}
	var out []types.FieldSources
	for _, f := range fields {
		name := in.Str(f.name)
		idx := slices.IndexFunc(sh.fields, func(fd types.FieldDecl) bool { return fd.Name == f.name })
		if idx >= 0 && sh.owner != nil && c.canSeeField(from, sh.owner, sh.fields[idx]) == accessSealed {
			ds = append(ds, sealedField(f.at, sh.owner, name, tab.TypeString(sh.t, sig.Generics)))
			fl.ClauseError = true
			continue
		}
		if idx < 0 || !visible(sh.fields[idx]) {
			ds = append(ds, diag.New(diag.E0203, f.at, "no field `"+name+"` in "+tab.TypeString(sh.t, sig.Generics)).
				Text("type", tab.TypeString(sh.t, sig.Generics)).Fact("members", diag.TextList(names...)))
			fl.ClauseError = true
			continue
		}
		if seen[idx] {
			ds = append(ds, diag.New(diag.E0206, f.at, "field `"+name+"` is named twice in this `from` clause").
				Text("name", name).In(diag.PhaseTypes)) // stage 5, as decl.go's discriminants
			fl.ClauseError = true
			continue
		}
		seen[idx] = true
		if !c.isCarrier(sh.fields[idx].Type) {
			// Loan-holding is the field's type as written, a carrier
			// or a type parameter.
			ds = append(ds, diag.New(diag.E0607, f.at, "this `from` clause names `"+name+"`, which holds no loans").
				Text("field", name).Text("reason", "no-loans"))
			fl.ClauseError = true
			continue
		}
		var srcs []types.Source
		for _, fc := range f.from {
			src, d := c.fromSource(fn, fc)
			if d != nil {
				ds = append(ds, d)
				fl.ClauseError = true
				continue
			}
			if !p.carrier(sig.Result) || !p.carrier(sig.Param(fc.param).Type) {
				continue // accepted with no effect
			}
			srcs = append(srcs, src)
		}
		out = append(out, types.FieldSources{Field: uint32(idx), Sources: srcs})
	}
	// Sorted by field, and the union in that order, so two spellings
	// that differ in clause order are one signature and one fn type.
	slices.SortFunc(out, func(a, b types.FieldSources) int { return int(a.Field) - int(b.Field) })
	for _, f := range out {
		for _, src := range f.Sources {
			if !slices.ContainsFunc(fl.Sources, func(s types.Source) bool { return sameSource(s, src) }) {
				fl.Sources = append(fl.Sources, src)
			}
		}
	}
	fl.Fields = out
	return ds
}

func sameSource(a, b types.Source) bool {
	return a.Param == b.Param && a.Behind == b.Behind && slices.Equal(a.Path, b.Path)
}

// fieldFlowText spells a per-field clause as written: `from (f: a, g: b.c)`
// with each field's sources by sourceName.
func (c *Checker) fieldFlowText(s *types.Signature, sourceName func(types.Source) string) string {
	return c.fieldClauseText(s.Result, s.Flows.Fields, sourceName)
}

// fieldClauseText spells the per-field clause fields of a result of type
// result: `from (f: a, g: b)`, each field by its name in result's split
// shape and its sources by sourceName. E0608's expected and found facts
// use it too, for fn values and impl methods.
func (c *Checker) fieldClauseText(result types.TypeID, fields []types.FieldSources, sourceName func(types.Source) string) string {
	sh, ok := c.splitShapeOf(result)
	var parts []string
	for _, f := range fields {
		n := "?"
		if ok && int(f.Field) < len(sh.fields) {
			n = c.cfg.Interner.Str(sh.fields[f.Field].Name)
		}
		var srcs []string
		for _, src := range f.Sources {
			srcs = append(srcs, sourceName(src))
		}
		parts = append(parts, n+": "+strings.Join(srcs, ", "))
	}
	return "from (" + strings.Join(parts, ", ") + ")"
}

// fromSource checks one `from p.f.g` (E0607, E0203) and returns its
// Source: `from p` is H(p), a path is B(p) through the named fields.
func (c *Checker) fromSource(fn flowFn, fc fromClause) (types.Source, *diag.Diagnostic) {
	tab := c.cfg.Types
	sig := fn.sig
	pt := sig.Param(fc.param).Type
	if len(fc.steps) == 0 {
		return types.Source{Param: fc.param}, nil
	}
	pname := c.cfg.Interner.Str(sig.Param(fc.param).Name)
	e0607 := func(at source.Span, field, reason string) *diag.Diagnostic {
		d := diag.New(diag.E0607, at, "this `from` path cannot be a source: "+reason).
			Text("field", field).Text("reason", reason)
		d.Fix(diag.Fix{Class: diag.Proven, Why: "write `from " + pname + "`",
			Edits: []diag.Edit{{Span: fc.at, Text: pname}}})
		return d
	}
	cur, isRef := c.referent(pt)
	if !isRef || tab.Kind(pt) == types.KStr {
		return types.Source{}, e0607(fc.at, c.cfg.Interner.Str(fc.steps[0].name), "by-value")
	}
	src := types.Source{Param: fc.param, Behind: true}
	from := fn.accessFrom()
	for si, st := range fc.steps {
		for tab.Kind(cur) == types.KRef || tab.Kind(cur) == types.KMut {
			cur = tab.Get(cur).Elem
		}
		fname := c.cfg.Interner.Str(st.name)
		// A source path consults sealing only. Ordinary field privacy does
		// not hide a field from a source path.
		idx, ft, owner, access, ok := c.fieldOf(cur, st.name, from)
		if !ok {
			return types.Source{}, diag.New(diag.E0203, st.at, "no field `"+fname+"` in "+tab.TypeString(cur, nil)).
				Text("type", tab.TypeString(cur, nil)).Fact("members", diag.TextList(c.fieldNames(cur, from)...))
		}
		if access == accessSealed {
			return types.Source{}, sealedField(st.at, owner, fname, tab.TypeString(cur, sig.Generics))
		}
		last := si == len(fc.steps)-1
		view := false
		if d, ok := owner.Decl.(*types.StructDecl); ok {
			view = d.View
		}
		if reason := c.sourceFieldReason(ft, view); last && reason != "" {
			return types.Source{}, e0607(st.at, fname, reason)
		} else if !last && c.passesReference(ft) {
			// A reference or view before the last step can never cover
			// anything.
			return types.Source{}, e0607(st.at, fname, "not-a-reference")
		}
		src.Path = append(src.Path, types.FieldStep{Field: uint32(idx), Type: ft})
		cur = ft
	}
	return src, nil
}

// fieldOf finds a source-path field of a struct instance.
func (c *Checker) fieldOf(t types.TypeID, name source.Symbol, from accessFrom) (int, types.TypeID, *types.Item, accessReason, bool) {
	ty := c.cfg.Types.Get(t)
	if ty.Kind != types.KNamed {
		return 0, types.NoType, nil, accessAllowed, false
	}
	it := c.cfg.Items.Get(ty.Item)
	d, ok := it.Decl.(*types.StructDecl)
	if !ok {
		return 0, types.NoType, nil, accessAllowed, false
	}
	for i, f := range d.Fields {
		if f.Name == name {
			return i, c.subst(f.Type, ty.Args, types.NoType), it, c.canSeeField(from, it, f), true
		}
	}
	return 0, types.NoType, nil, accessAllowed, false
}

func (c *Checker) fieldNames(t types.TypeID, from accessFrom) []string {
	ty := c.cfg.Types.Get(t)
	var out []string
	if ty.Kind == types.KNamed {
		it := c.cfg.Items.Get(ty.Item)
		if d, ok := it.Decl.(*types.StructDecl); ok {
			for _, f := range d.Fields {
				if c.canSeeField(from, it, f) != accessSealed {
					out = append(out, c.cfg.Interner.Str(f.Name))
				}
			}
		}
	}
	return out
}

func (c *Checker) resolveTargetPath(fn flowFn, target types.ParamIndex, steps []stepRef, at source.Span, isStore bool) ([]types.FieldStep, *diag.Diagnostic) {
	sig := fn.sig
	tab := c.cfg.Types
	in := c.cfg.Interner
	if target == types.NoParam || int(target) > len(sig.Params) {
		return nil, nil
	}
	pt := sig.Param(target).Type
	pname := c.sigParam(sig, target)
	if len(steps) == 0 {
		if isStore {
			if !c.writableTarget(pt) {
				return nil, diag.New(diag.E0507, at, "`"+pname+"` cannot be written through, so nothing can be stored into it").
					In(diag.PhaseTypes).Text("place", pname).Text("reason", "store-target").Alt("make `" + pname + "` a `mut` parameter")
			}
			return nil, nil
		}
		if c.holdsPlainView(pt) && !c.writableTarget(pt) {
			return nil, diag.New(diag.E0507, at, "`"+pname+"` holds a `plain view struct` and cannot be written through, so nothing can be stored into it").
				In(diag.PhaseTypes).Text("place", pname).Text("reason", "store-target").Alt("make `" + pname + "` a `mut` parameter")
		}
		return nil, nil
	}
	if len(steps) > types.MaxBoundaryPathSteps {
		return nil, diag.New(diag.E0507, steps[types.MaxBoundaryPathSteps].at, "a boundary destination path takes at most 2 field steps").
			In(diag.PhaseTypes).Text("place", pname).Text("reason", "path-depth")
	}
	cur := pt
	mutHere := tab.Kind(cur) == types.KMut || tab.Kind(cur) == types.KMutSlice
	blockedPlainView := false
	peel := func() {
		for tab.Kind(cur) == types.KRef || tab.Kind(cur) == types.KMut || tab.Kind(cur) == types.KMutSlice {
			if tab.Kind(cur) == types.KRef {
				mutHere = false
			}
			if tab.Kind(cur) == types.KMutSlice {
				break
			}
			cur = tab.Get(cur).Elem
		}
		if !mutHere && c.isPlainViewStruct(cur) {
			blockedPlainView = true
		}
	}
	peel()
	path := make([]types.FieldStep, 0, len(steps))
	pathText := pname
	from := fn.accessFrom()
	for si, st := range steps {
		fname := in.Str(st.name)
		pathText += "." + fname
		idx, ft, sealed, members, ok := c.fieldVisibleOf(cur, st.name, from)
		if sealed != nil {
			return nil, sealedField(st.at, sealed, fname, tab.TypeString(cur, sig.Generics))
		}
		if !ok {
			return nil, diag.New(diag.E0203, st.at, "no field `"+fname+"` in "+tab.TypeString(cur, sig.Generics)).
				Text("type", tab.TypeString(cur, sig.Generics)).Fact("members", diag.TextList(members...))
		}
		path = append(path, types.FieldStep{Field: uint32(idx), Type: ft})
		cur = ft
		if si < len(steps)-1 {
			peel()
		}
	}
	endTy := cur
	if !mutHere {
		for tab.Kind(endTy) == types.KRef || tab.Kind(endTy) == types.KMut || tab.Kind(endTy) == types.KMutSlice {
			if endKind := tab.Kind(endTy); endKind != types.KMutSlice && c.isPlainViewStruct(tab.Get(endTy).Elem) {
				blockedPlainView = true
			}
			endTy = tab.Get(endTy).Elem
		}
		if c.isPlainViewStruct(endTy) {
			blockedPlainView = true
		}
	}
	if blockedPlainView || (!mutHere && !c.writableTarget(endTy)) {
		return nil, diag.New(diag.E0507, at, "`"+pathText+"` cannot be written through, so nothing can be stored into it").
			In(diag.PhaseTypes).Text("place", pathText).Text("reason", "store-target")
	}
	return path, nil
}

func (c *Checker) isPlainViewStruct(t types.TypeID) bool {
	ty := c.cfg.Types.Get(t)
	if ty.Kind != types.KNamed {
		return false
	}
	d, ok := c.declOfItem(c.cfg.Items.Get(ty.Item)).(*types.StructDecl)
	return ok && d.PlainView
}

func (c *Checker) fieldVisibleOf(t types.TypeID, name source.Symbol, from accessFrom) (int, types.TypeID, *types.Item, []string, bool) {
	tab := c.cfg.Types
	in := c.cfg.Interner
	ty := tab.Get(t)
	switch ty.Kind {
	case types.KNamed:
		it := c.cfg.Items.Get(ty.Item)
		d, ok := it.Decl.(*types.StructDecl)
		if !ok {
			return 0, types.NoType, nil, nil, false
		}
		members := make([]string, 0, len(d.Fields))
		found := -1
		var ft types.TypeID
		for i, f := range d.Fields {
			access := c.canSeeField(from, it, f)
			if access == accessSealed && f.Name == name {
				return 0, types.NoType, it, nil, false
			}
			if access == accessAllowed {
				members = append(members, in.Str(f.Name))
				if f.Name == name {
					found = i
					ft = c.subst(f.Type, ty.Args, types.NoType)
				}
			}
		}
		if found >= 0 {
			return found, ft, nil, members, true
		}
		return 0, types.NoType, nil, members, false
	case types.KRecord:
		members := make([]string, 0, len(ty.Fields))
		found := -1
		var ft types.TypeID
		for i, f := range ty.Fields {
			members = append(members, in.Str(f.Name))
			if f.Name == name {
				found = i
				ft = f.Type
			}
		}
		if found >= 0 {
			return found, ft, nil, members, true
		}
		return 0, types.NoType, nil, members, false
	}
	return 0, types.NoType, nil, nil, false
}

func cloneIntoTargets(ts []types.IntoTarget) []types.IntoTarget {
	if len(ts) == 0 {
		return nil
	}
	out := make([]types.IntoTarget, len(ts))
	for i, tgt := range ts {
		out[i] = types.IntoTarget{Param: tgt.Param, Path: append([]types.FieldStep(nil), tgt.Path...)}
	}
	return out
}
