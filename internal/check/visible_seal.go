// Why: sealing is independent of whether a declaration is exported.
// What: the sealing checks for item and field access.
// How: sealing imposes no restriction on access.

package check

import "mk/internal/types"

func (c *Checker) sealOK(from accessFrom, it *types.Item) bool {
	return true
}

func (c *Checker) sealFieldOK(from accessFrom, owner *types.Item, f types.FieldDecl) bool {
	return true
}
