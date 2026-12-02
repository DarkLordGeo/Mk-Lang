// Why: a fn type's flows are part of its identity, so a spliced fn type
// must spell every flow it has (a per-field from, every into target and
// path, a store's path) or the generated code names another type.
// What: fnToks (a fn type as tokens with its flows), fieldsFromToks (a
// per-field from), pathToks (a parameter and its field path), fieldNameOf
// (a step's field and whether the line's module may name it) and
// noSpelling.
// How: flows are positional in the type and written with names, so a fn
// type with any flow names its parameters p1, p2, ... and is
// parenthesized, which keeps its flows from taking the rest of a comma
// list. A flow the line's module cannot write fails the run through
// r.unspelled, as valueResult does.

package gen

import (
	"mk/internal/ast"
	"mk/internal/source"
	"mk/internal/types"
)

// fnToks spells a fn type with its parameter, result and error types pinned
// like any other spliced type (as Type.Name pins it), and its flows: into
// with every target and path, a per-field from field by field (else the
// flat from), stores with their paths, ends. The stage-4 view builds fn
// types of the line's own module without flows (check's stage-4 fnType); a
// checked fn type of another module has them.
func (r *run) fnToks(fn *types.FnType) []tok {
	named := len(fn.Sources) > 0 || len(fn.Fields) > 0 || len(fn.Stores) > 0 || len(fn.Ends) > 0
	for _, p := range fn.Params {
		named = named || p.HasInto()
	}
	what := func() string { return "the fn type `" + r.c.Types.TypeString(r.c.Types.Fn(*fn), nil) + "`" }
	var ts []tok
	if named {
		ts = append(ts, tok{kind: ast.TokLParen})
	}
	ts = append(ts, tok{kind: ast.TokFn}, tok{kind: ast.TokLParen})
	for i, p := range fn.Params {
		if i > 0 {
			ts = append(ts, tok{kind: ast.TokComma})
		}
		if named {
			ts = append(ts, pnameTok(types.ParamIndex(i+1)), tok{kind: ast.TokColon})
		}
		ts = append(ts, r.typeToks(p.Type)...)
		for j, tgt := range p.AllIntoTargets() {
			if j == 0 {
				ts = append(ts, flowWord("into"))
			} else {
				ts = append(ts, tok{kind: ast.TokComma})
			}
			ts = append(ts, r.pathToks(fn, tgt.Param, tgt.Path, true, what)...)
		}
	}
	ts = append(ts, tok{kind: ast.TokRParen})
	if fn.Result != types.Void || fn.Errors != types.EmptyErrors {
		r.valueResult(fn.Result, fn.Errors, what)
		ts = append(ts, tok{kind: ast.TokColon})
		ts = append(ts, r.typeToks(r.c.Types.ReturnType(fn.Result, fn.Errors))...)
	}
	if len(fn.Fields) > 0 {
		ts = append(ts, r.fieldsFromToks(fn, what)...)
	} else {
		for i, s := range fn.Sources {
			if i == 0 {
				ts = append(ts, flowWord("from"))
			} else {
				ts = append(ts, tok{kind: ast.TokComma})
			}
			ts = append(ts, r.pathToks(fn, s.Param, s.Path, false, what)...)
		}
	}
	for _, st := range fn.Stores {
		ts = append(ts, tok{kind: ast.TokStar}, pnameTok(st.From), flowWord("into"))
		ts = append(ts, r.pathToks(fn, st.Into, st.IntoPath, true, what)...)
	}
	for _, e := range fn.Ends {
		ts = append(ts, flowWord("ends"), pnameTok(e))
	}
	if named {
		ts = append(ts, tok{kind: ast.TokRParen})
	}
	return ts
}

// fieldsFromToks spells a per-field clause, `from (f: p1, g: p2.x)`: each
// field by its name in the result's struct or record (through ?T and E!T),
// each source as a flat clause's. A field whose sources all held no loans
// (kept with none) has no spelling, nor has a field of another module's
// struct that is not exported.
func (r *run) fieldsFromToks(fn *types.FnType, what func() string) []tok {
	tab := r.c.Types
	res := fn.Result
	for tab.Kind(res) == types.KOptional || tab.Kind(res) == types.KErrorUnion {
		res = tab.Get(res).Elem
	}
	ts := []tok{flowWord("from"), {kind: ast.TokLParen}}
	for i, f := range fn.Fields {
		if i > 0 {
			ts = append(ts, tok{kind: ast.TokComma})
		}
		name, visible, found := r.fieldNameOf(res, f.Field)
		if !found {
			source.ICEf(r.line.Span, "gen: a fn type's per-field from names field %d of %s, which has none", f.Field,
				tab.TypeString(res, nil))
		}
		if !visible {
			r.noSpelling(what, "its per-field `from` names the field `"+name+"`, which is not exported")
		}
		if len(f.Sources) == 0 {
			r.noSpelling(what, "its per-field `from` keeps the field `"+name+"` with no source")
		}
		ts = append(ts, identTok(name), tok{kind: ast.TokColon})
		for j, s := range f.Sources {
			if j > 0 {
				ts = append(ts, tok{kind: ast.TokComma})
			}
			ts = append(ts, r.pathToks(fn, s.Param, s.Path, false, what)...)
		}
	}
	return append(ts, tok{kind: ast.TokRParen})
}

// pathToks spells parameter p and a field path from it, each step's field
// named in the type before it (through references). A store destination
// (dest) names only fields the line's module may name, as check's
// destination paths do; a source path may name any field.
func (r *run) pathToks(fn *types.FnType, p types.ParamIndex, path []types.FieldStep, dest bool, what func() string) []tok {
	ts := []tok{pnameTok(p)}
	owner := types.NoType
	if int(p) >= 1 && int(p) <= len(fn.Params) {
		owner = fn.Params[p-1].Type
	}
	for _, st := range path {
		for owner != types.NoType && (r.c.Types.Kind(owner) == types.KRef || r.c.Types.Kind(owner) == types.KMut) {
			owner = r.c.Types.Get(owner).Elem
		}
		name, visible, found := r.fieldNameOf(owner, st.Field)
		if !found {
			source.ICEf(r.line.Span, "gen: a fn type's flow path names field %d of %s, which has none", st.Field,
				r.c.Types.TypeString(owner, nil))
		}
		if dest && !visible {
			r.noSpelling(what, "its `into` path names the field `"+name+"`, which is not exported")
		}
		ts = append(ts, tok{kind: ast.TokDot}, identTok(name))
		owner = st.Type
	}
	return ts
}

// fieldNameOf is the name of field i of a struct (its declared Fields) or
// a record (its canonical Fields); visible says the line's module may name
// it; found is false when t has no field i.
func (r *run) fieldNameOf(t types.TypeID, i uint32) (name string, visible, found bool) {
	if t == types.NoType {
		return "", false, false
	}
	ty := r.c.Types.Get(t)
	switch ty.Kind {
	case types.KNamed:
		it := r.c.Items.Get(ty.Item)
		if d, ok := it.Decl.(*types.StructDecl); ok && int(i) < len(d.Fields) {
			f := d.Fields[i]
			return r.sym(f.Name), f.Exported || it.Module == r.module, true
		}
	case types.KRecord:
		if int(i) < len(ty.Fields) {
			return r.sym(ty.Fields[i].Name), true, true
		}
	}
	return "", false, false
}

// noSpelling records, as valueResult does, that what has no spelling in
// generated code; the first one fails the run (spellFailed).
func (r *run) noSpelling(what func() string, why string) {
	if r.unspelled == nil {
		r.unspelled = fail("gen: %s has no spelling in generated code: %s", what(), why)
	}
}

// pnameTok names parameter i of a fn type with flows: p1, p2, ...
func pnameTok(i types.ParamIndex) tok { return identTok("p" + itoa(int(i))) }

// flowWord is a flow's word (from, into, ends), never looked up.
func flowWord(s string) tok { return tok{kind: ast.TokIdent, text: s} }
