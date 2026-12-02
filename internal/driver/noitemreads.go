// Why: a lookup that missed a name of another module or of another
// module's type depends on that name staying absent, private items and
// methods included, which no API or shape hash of the module prefix names;
// the module's stored reads must keep that negative read, and keep the part
// it holds, so that adding the name misses and nothing else does.
//
// What: build.ownNamespace (which ReadNoItem reads the prefix covers) and
// fillNoItem (the part a ReadNoItem read keeps, filled at store time).
//
// How: a ReadNoItem read's Key is a module path or a type's member
// namespace (iface.TypeNamespaceKey, the type's key and ':'); one of m's own
// is covered by m's tokens in its prefix. The part is the world's answer:
// the hash of the names that fold equal to the missed one, which must still
// be absent when the read is stored.

package driver

import (
	"strings"

	"mk/internal/iface"
	"mk/internal/source"
	"mk/internal/types"
)

// ownNamespace reports whether k, the Key of a ReadNoItem read, names m's
// own module namespace or the member namespace of one of m's types.
func (b *build) ownNamespace(m *modNode, k types.Key) bool {
	tk, isType := strings.CutSuffix(k.String(), ":")
	if !isType {
		return tk == m.path
	}
	id, ok := b.w.items.ByKey(types.KeyFromString(tk))
	return ok && b.w.items.Get(id).Module == m.id
}

// fillNoItem is the hash a ReadNoItem read r keeps: its folded-name
// neighbourhood as world answers it now. False when world says the name
// exists, or its namespace is not one world sees: the read could never
// hold, so it is not answerable.
func fillNoItem(world iface.World, r types.Read) (source.Hash, bool) {
	h, exists := world.Part(r)
	if exists {
		return source.Hash{}, false
	}
	return h, true
}
