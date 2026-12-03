// Why: the checker names items and fields from several stages, and the
// same access rules apply in each.
// What: canSee and canSeeField, which return the access decision.
// How: check module visibility, then sealing and package visibility. The
// caller chooses how to report a denied access.

package check

import "mk/internal/types"

type accessReason uint8

const (
	accessAllowed accessReason = iota
	accessPrivate
	accessSealed
	accessPackage
)

// accessFrom identifies the module and, when there is one, the item making
// the access. Anonymous signatures and generator views may have no item.
type accessFrom struct {
	module types.ModuleID
	item   types.ItemID
}

func (u *unit) accessFrom() accessFrom {
	var from accessFrom
	if u.m != nil {
		from.module = u.m.ID
	}
	if u.it != nil {
		from.item = u.it.ID
	}
	return from
}

func (c *Checker) canSee(from accessFrom, it *types.Item) accessReason {
	switch {
	case it.Module != from.module && !it.Exported:
		return accessPrivate
	case !c.sealOK(from, it):
		return accessSealed
	case !c.pkgOK(from, it):
		return accessPackage
	}
	return accessAllowed
}

func (c *Checker) canSeeField(from accessFrom, owner *types.Item, f types.FieldDecl) accessReason {
	switch {
	case owner.Module != from.module && !f.Exported:
		return accessPrivate
	case !c.sealFieldOK(from, owner, f):
		return accessSealed
	case !c.pkgFieldOK(from, owner, f):
		return accessPackage
	}
	return accessAllowed
}
