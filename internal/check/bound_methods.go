// Why: `x.M()` on a value of a type parameter calls the method of the
// interface bound that declares M. When two bounds declare it, no one
// meaning exists, and taking the first in bound order would make
// `T: A + B` and `T: B + A` call different code.
// What: boundMethods (each distinct interface bound declaring a method of
// the name) and boundAmbiguous (E0206 ambiguous-member, as for two impls
// of a concrete type).
// How: every interface bound is scanned and its signature recorded as
// read, so a cached caller is checked again when any bound gains or loses
// the method; one interface listed twice with the same arguments is one
// bound.

package check

import (
	"sort"

	"mk/internal/ast"
	"mk/internal/diag"
	"mk/internal/source"
	"mk/internal/types"
)

// boundMethod is one interface bound declaring the called method: the
// bound, and the method's index and signature in the interface.
type boundMethod struct {
	bound types.Bound
	index int
	sig   *types.Signature
}

// boundMethods returns, in bound order, each distinct interface bound
// among bounds that declares a method named name.
func (u *unit) boundMethods(bounds []types.Bound, name source.Symbol) []boundMethod {
	var out []boundMethod
	for _, b := range bounds {
		if b.Kind != types.BoundInterface || b.Item == types.NoItem {
			continue
		}
		it := u.c.cfg.Items.Get(b.Item)
		d, ok := u.c.declOfItem(it).(*types.InterfaceDecl)
		if !ok {
			continue
		}
		u.x.rec.signature(it.Key)
		k := -1
		for i := range d.Methods {
			if d.Methods[i].Name == name {
				k = i
				break
			}
		}
		if k < 0 || sameBoundListed(out, b) {
			continue
		}
		out = append(out, boundMethod{bound: b, index: k, sig: &d.Methods[k]})
	}
	return out
}

// sameBoundListed reports whether ms already holds bound b: the same
// interface with the same arguments.
func sameBoundListed(ms []boundMethod, b types.Bound) bool {
	for _, m := range ms {
		if m.bound.Item != b.Item || len(m.bound.Args) != len(b.Args) {
			continue
		}
		same := true
		for i := range b.Args {
			if m.bound.Args[i] != b.Args[i] {
				same = false
				break
			}
		}
		if same {
			return true
		}
	}
	return false
}

// boundAmbiguous is E0206 ambiguous-member for a method that two or more
// bounds of the type parameter v declare. Candidates are the interfaces,
// sorted by (module path, item key), so the message is the same whatever
// the bound order.
func (u *unit) boundAmbiguous(v types.TypeID, name *ast.Ident, ms []boundMethod) {
	items := u.c.cfg.Items
	its := make([]*types.Item, len(ms))
	for i, m := range ms {
		its[i] = items.Get(m.bound.Item)
	}
	sort.SliceStable(its, func(a, b int) bool {
		pa, pb := items.Module(its[a].Module).Path, items.Module(its[b].Module).Path
		if pa != pb {
			return pa < pb
		}
		return its[a].Key.String() < its[b].Key.String()
	})
	nm := u.c.cfg.Interner.Str(name.Name)
	d := u.err(diag.E0206, name.Span(), "`"+nm+"` names a method of more than one bound of `"+u.str(v)+"`").In(diag.PhaseTypes).
		Text("reason", "ambiguous-member")
	locs := make([]diag.Fact, len(its))
	for i, it := range its {
		locs[i] = diag.AtFact(it.Span)
	}
	d.Fact("candidates", diag.ListFact(locs...))
	d.Alt("rename one of the methods")
	d.Alt("keep one bound that declares `" + nm + "`")
}
