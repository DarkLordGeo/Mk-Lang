// Why: a generic instance's field types are its declaration's with the
// instance's arguments in place, and every part of a type takes them, the
// error-set parameters of error unions, error sets and fn types and the
// field steps of fn types' flows included, or a spliced field is not the
// instance's type.
// What: run.subst and the substituter (types, const arguments, error sets,
// flow paths), as internal/mono's Subst does it; it marks the fn types it
// made whose sources the automatic rule found (run.instAuto).
// How: bottom-up, each rebuilt type interned through Context.Types and an
// unchanged one returned as it is. An error-set parameter stands for the
// members of the error set its argument names; an argument that is no
// error set fails the run, since stage 4 has not checked the arguments.

package gen

import (
	"slices"

	"mk/internal/source"
	"mk/internal/types"
)

// subst rewrites a declaration's field type for an instance: KParam index i
// becomes the instance's i-th argument, an error-set parameter i the
// members of the set the i-th argument names.
func (r *run) subst(id types.TypeID, args []types.GenericArg) (types.TypeID, *types.EvalError) {
	s := substituter{r: r, args: args}
	t := s.typ(id)
	return t, s.err
}

// substituter is one substitution; err is its first failure.
type substituter struct {
	r    *run
	args []types.GenericArg
	err  *types.EvalError
}

func (s *substituter) typ(id types.TypeID) types.TypeID {
	tab := s.r.c.Types
	t := tab.Get(id)
	switch t.Kind {
	case types.KParam:
		if int(t.Index) >= len(s.args) || s.args[t.Index].IsConst {
			source.ICEf(s.r.line.Span, "gen: type parameter %d left after substitution", t.Index)
		}
		return s.args[t.Index].Type
	case types.KRef, types.KMut, types.KSlice, types.KMutSlice, types.KRawPtr, types.KOptional:
		e := s.typ(t.Elem)
		if e == t.Elem {
			return id
		}
		return tab.Intern(types.Type{Kind: t.Kind, Elem: e})
	case types.KArray:
		e, n := s.typ(t.Elem), s.constArg(t.Len)
		if e == t.Elem && n == t.Len {
			return id
		}
		return tab.Array(n, e)
	case types.KErrorUnion:
		e, es := s.typ(t.Elem), s.errors(t.Errors)
		if e == t.Elem && es == t.Errors {
			return id
		}
		return tab.ErrorUnion(es, e)
	case types.KErrorSet:
		if es := s.errors(t.Errors); es != t.Errors {
			return tab.ErrorSetType(es)
		}
		return id
	case types.KNamed:
		if len(t.Args) == 0 {
			return id
		}
		as := make([]types.GenericArg, len(t.Args))
		changed := false
		for i, a := range t.Args {
			if a.IsConst {
				as[i] = types.ConstGenericArg(s.constArg(a.Const))
			} else {
				as[i] = types.TypeArg(s.typ(a.Type))
			}
			changed = changed || as[i] != a
		}
		if !changed {
			return id
		}
		return tab.Named(t.Item, as)
	case types.KRecord:
		fs := make([]types.RecordField, len(t.Fields))
		changed := false
		for i, f := range t.Fields {
			fs[i] = types.RecordField{Name: f.Name, Type: s.typ(f.Type)}
			changed = changed || fs[i].Type != f.Type
		}
		if !changed {
			return id
		}
		return tab.Record(fs)
	case types.KFn:
		return s.fn(id, t.Fn)
	}
	return id
}

// fn substitutes a fn type: its parameters, result and errors, and the
// step types of its flows' paths, which are part of its identity.
func (s *substituter) fn(id types.TypeID, f *types.FnType) types.TypeID {
	out := types.FnType{Params: make([]types.FnParam, len(f.Params)), Result: s.typ(f.Result), Errors: s.errors(f.Errors),
		Sources: s.sources(f.Sources), Stores: make([]types.Store, len(f.Stores)), Ends: f.Ends}
	changed := out.Result != f.Result || out.Errors != f.Errors || !slices.EqualFunc(out.Sources, f.Sources, sameSource)
	for i, p := range f.Params {
		out.Params[i] = types.FnParam{Type: s.typ(p.Type), Into: p.Into, IntoTargets: make([]types.IntoTarget, len(p.IntoTargets))}
		changed = changed || out.Params[i].Type != p.Type
		for j, tgt := range p.IntoTargets {
			out.Params[i].IntoTargets[j] = types.IntoTarget{Param: tgt.Param, Path: s.steps(tgt.Path)}
			changed = changed || !slices.Equal(out.Params[i].IntoTargets[j].Path, tgt.Path)
		}
		if len(p.IntoTargets) == 0 {
			out.Params[i].IntoTargets = nil
		}
	}
	if len(f.Fields) > 0 {
		out.Fields = make([]types.FieldSources, len(f.Fields))
		for i, fs := range f.Fields {
			out.Fields[i] = types.FieldSources{Field: fs.Field, Sources: s.sources(fs.Sources)}
			changed = changed || !slices.EqualFunc(out.Fields[i].Sources, fs.Sources, sameSource)
		}
	}
	for i, st := range f.Stores {
		out.Stores[i] = types.Store{From: st.From, Into: st.Into, IntoPath: s.steps(st.IntoPath)}
		changed = changed || !st.Equal(out.Stores[i])
	}
	if len(f.Stores) == 0 {
		out.Stores = f.Stores
	}
	if !changed {
		return id
	}
	nid := s.r.c.Types.Fn(out)
	if automatic(out.Sources) {
		// The automatic rule ran over the declaration's type parameters; the
		// line's module would run it over the arguments (fnToks).
		if s.r.instAuto == nil {
			s.r.instAuto = map[types.TypeID]bool{}
		}
		s.r.instAuto[nid] = true
	}
	return nid
}

func sameSource(a, b types.Source) bool {
	return a.Param == b.Param && a.Behind == b.Behind && slices.Equal(a.Path, b.Path)
}

func (s *substituter) sources(ss []types.Source) []types.Source {
	if len(ss) == 0 {
		return ss
	}
	out := make([]types.Source, len(ss))
	for i, src := range ss {
		out[i] = src
		out[i].Path = s.steps(src.Path)
	}
	return out
}

func (s *substituter) steps(steps []types.FieldStep) []types.FieldStep {
	if len(steps) == 0 {
		return steps
	}
	out := make([]types.FieldStep, len(steps))
	for i, st := range steps {
		out[i] = types.FieldStep{Field: st.Field, Type: s.typ(st.Type)}
	}
	return out
}

// errors replaces each error-set parameter member of es by the members of
// the error set its argument names.
func (s *substituter) errors(es types.ErrorSetID) types.ErrorSetID {
	tab := s.r.c.Types
	ms := tab.Members(es)
	if !slices.ContainsFunc(ms, func(m types.ErrorMember) bool { return m.IsParam }) {
		return es
	}
	out := make([]types.ErrorMember, 0, len(ms))
	for _, m := range ms {
		if !m.IsParam {
			out = append(out, m)
			continue
		}
		if int(m.Param) >= len(s.args) || s.args[m.Param].IsConst {
			source.ICEf(s.r.line.Span, "gen: error-set parameter %d left after substitution", m.Param)
		}
		a := s.args[m.Param].Type
		if tab.Kind(a) != types.KErrorSet {
			if s.err == nil {
				s.err = fail("gen: `%s` stands for an error set here, and is not an error set", tab.TypeString(a, nil))
			}
			return es
		}
		out = append(out, tab.Members(tab.Get(a).Errors)...)
	}
	return tab.ErrorSet(out)
}

func (s *substituter) constArg(c types.ConstArg) types.ConstArg {
	switch c.Kind {
	case types.CAParam:
		if int(c.Param) >= len(s.args) || !s.args[c.Param].IsConst {
			source.ICEf(s.r.line.Span, "gen: const parameter %d left after substitution", c.Param)
		}
		return s.args[c.Param].Const
	case types.CASizeOf:
		c.Type = s.typ(c.Type)
	}
	return c
}
