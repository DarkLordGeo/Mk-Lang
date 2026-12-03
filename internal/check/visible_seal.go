// Why: sealing is independent of whether a declaration is exported.
// What: the sealing checks for item and field access.
// How: private names in sealed output are available to the items of that
// generator invocation, including their lexical children.

package check

import (
	"mk/internal/diag"
	"mk/internal/source"
	"mk/internal/types"
)

func (c *Checker) sealOK(from accessFrom, it *types.Item, private bool) bool {
	return !private || it.Kind != types.KindFunc || c.sameSealedOutput(from, it)
}

func (c *Checker) sealFieldOK(from accessFrom, owner *types.Item, private bool) bool {
	return !private || owner.Kind != types.KindStruct || c.sameSealedOutput(from, owner)
}

func (c *Checker) sameSealedOutput(from accessFrom, target *types.Item) bool {
	origin := target.Origin
	if origin == nil || !origin.Sealed {
		return true
	}
	if target.Module != from.module {
		return false
	}
	items := c.cfg.Items
	for id := from.item; id != types.NoItem; {
		it := items.Get(id)
		if it.Origin != nil {
			// A declaration assembled from multiple runs has a location for
			// diagnostics but has no single generator's authority.
			return !it.Origin.GenModule.IsZero() && it.Origin.Gen == origin.Gen
		}
		id = it.Owner
		if id != types.NoItem && it.Kind == types.KindFunc && it.Name.IsValid() && items.Get(id).Kind != types.KindImpl {
			// An inherent method's receiver is its namespace, not an
			// enclosing declaration. It cannot confer permission.
			return false
		}
	}
	return false
}

func sealedField(at source.Span, owner *types.Item, field, typ string) *diag.Diagnostic {
	return diag.New(diag.E0204, at, "field `"+field+"` of `"+typ+"` is private to its generated output").In(diag.PhaseTypes).
		Text("field", field).Text("type", typ).Loc("gen_line", owner.Origin.Gen)
}

func (u *unit) sealedName(at source.Span, it *types.Item, name string) {
	u.err(diag.E0204, at, "`"+name+"` is private to its generated output").In(diag.PhaseTypes).
		Text("item", name).Loc("gen_line", it.Origin.Gen)
}

func (u *unit) checkSealedFunc(at source.Span, it *types.Item) {
	if u.c.canSee(u.accessFrom(), it) == accessSealed {
		u.sealedName(at, it, u.c.cfg.Interner.Str(it.Name))
	}
}
