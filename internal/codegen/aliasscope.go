// Why: a slice parameter's data pointer gets noalias only when the ABI
// passes it as an LLVM ptr parameter, and struct or view parameters
// (&Struct, mut Struct, view struct, plain view struct) carry nested
// slice headers and references whose disjointness LLVM cannot see from
// raw pointers alone. Without borrow-driven scoped alias metadata across
// headers and nested projections, LLVM reloads invariant slice {ptr, len}
// headers across element stores inside VM and Pool loops and keeps
// runtime alias tests.
//
// What: aliasScopes (entry declarations and domain setup), aliasMD, and
// aliasAddr (step tagging for slice and array indexing).
//
// How: fieldalias.go analyzes bare slices and depth-1/depth-2 projections
// across &Struct, mut Struct, view struct, and plain view struct
// parameters into disjoint aliasRegions; aliasScopes emits one distinct
// domain per function, one !alias.scope per surviving region, and an
// llvm.experimental.noalias.scope.decl for each in the entry block. Each
// tagged header or element load/store carries !alias.scope of its own
// region and !noalias of the regions Mk's borrow rules prove disjoint.
//
// Nothing here depends on another pack or on a call site, so the pack's
// IR stays a function of its own instances, which its cache key relies on.

package codegen

import (
	"mk/internal/llvm"
	"mk/internal/types"
)

// aliasScopes declares the scopes of the function's tagged parameters and
// field regions in the entry block and records them in fg.alias; it emits
// nothing unless at least two regions have a disjoint !noalias pair.
func (fg *fnGen) aliasScopes() {
	g, b, f := fg.g, fg.b, fg.f
	if f == nil || f.Body == nil || g.isExtern(f) || g.nakedFn(f) || len(b.Asms) > 0 {
		return
	}
	fa := fg.buildFieldAlias()
	if fa == nil {
		return
	}
	md := g.m.Metadata()
	name := fg.fn.Name()
	dom := md.AliasDomain(name)
	for k := range fa.regions {
		fa.regions[k].scope = md.AliasScope(dom, name+": "+fa.regions[k].label)
		fa.regions[k].self = md.Tuple(llvm.MDRef(fa.regions[k].scope))
	}
	for k := range fa.regions {
		r := &fa.regions[k]
		ops := make([]llvm.MDOp, len(r.targets))
		for ti, tgt := range r.targets {
			ops[ti] = llvm.MDRef(fa.regions[tgt].scope)
		}
		if len(ops) > 0 {
			r.noalias = md.Tuple(ops...)
		}
		r.targets = nil
		fg.entry.NoAliasScopeDecl(r.self)
	}
	fg.alias = fa
}

// aliasMD is the attachments of a load or store at a: none when a carries
// no alias region scope.
func (fg *fnGen) aliasMD(a addr) []llvm.Attach {
	if a.scope == 0 || fg.alias == nil {
		return nil
	}
	p := &fg.alias.regions[a.scope-1]
	out := []llvm.Attach{llvm.AliasScope(p.self)}
	if !p.noalias.IsZero() {
		out = append(out, llvm.NoAlias(p.noalias))
	}
	return out
}

// aliasHeaderMD is aliasMD when a points inside a tracked struct or view
// header rather than a slice element, so slice-of-slice element indexing does
// not tag inner slice descriptor loads.
func (fg *fnGen) aliasHeaderMD(a addr) []llvm.Attach {
	if a.scope == 0 || fg.alias == nil || !fg.alias.regions[a.scope-1].header {
		return nil
	}
	return fg.aliasMD(a)
}

// aliasAddr updates elem's alias scope and projection cursor after indexing
// base of type t: an array index stays in base's region, while a slice or
// str index transitions along node's elem edge to the element leaf region.
func (fg *fnGen) aliasAddr(elem, base addr, t types.TypeID, node *aliasNode) (addr, *aliasNode) {
	if fg.alias == nil {
		elem.scope = 0
		return elem, nil
	}
	var next *aliasNode
	if !fg.g.tt.Get(t).IsSliceLike() {
		next = node.arrayStep(fg.alias)
		if next != nil {
			elem.scope = next.scope
		} else {
			elem.scope = base.scope
		}
		return elem, next
	}
	next = node.elemStep()
	elem.scope = nodeScope(next)
	return elem, next
}
