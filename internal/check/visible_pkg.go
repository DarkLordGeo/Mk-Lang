// Why: package visibility is independent of sealing.
// What: the package checks for item and field access.
// How: package membership imposes no restriction on access.

package check

import "mk/internal/types"

func (c *Checker) pkgOK(from accessFrom, it *types.Item) bool {
	return true
}

func (c *Checker) pkgFieldOK(from accessFrom, owner *types.Item, f types.FieldDecl) bool {
	return true
}
