// Why: an instance's key, hash and symbol must not depend on the order in
// which types and consts were interned, or incremental builds would miss
// their cache.
//
// What: keyOf (an instance's identity), symbolOf (its link symbol) and
// nameOf (its readable spelling).
//
// How: a generic instance is named nominally, by its item key and
// iface.Hasher.InstanceName over its arguments; a fn literal is named by
// its content hash, so identical literals at different sites are one
// instance. An impl owner longer than maxImplSymbolKeyLen is spelled, for
// linkage only, as a readable head plus the SHA-256 of its full key.

package mono

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"unicode/utf8"

	"mk/internal/types"
)

// keyOf is the identity of item at args. A non-generic function's Text is its
// item key; a generic instance's is the item key, "@" and the first 32 hex
// digits of iface.Hasher.GenericArgs(args). Hash is InstanceName(item key,
// args). A fn literal is keyed by its content: Text is "fn@" and the first 32
// hex digits of its mk.fn hash, Hash that hash, so identical literals at
// different sites are one instance.
func keyOf(env Env, item types.ItemID, args []types.GenericArg) Key {
	h := env.Hasher()
	it := env.Items().Get(item)
	if it.Kind == types.KindLiteral {
		fh := [32]byte(h.FnRef(types.FnRef{Item: item, Args: args}))
		return Key{Text: "fn@" + hex.EncodeToString(fh[:16]), Hash: fh}
	}
	k := Key{Hash: [32]byte(h.InstanceName(it.Key, args))}
	if len(args) == 0 {
		k.Text = it.Key.String()
		return k
	}
	ah := [32]byte(h.GenericArgs(args))
	k.Text = it.Key.String() + "@" + hex.EncodeToString(ah[:16])
	return k
}

// symbolOf is the link symbol of an instance: the Mk name as written
// for an extern or export extern; "mk.fn." and 16 hex digits of the content
// hash for a fn literal (content-named); "mk." and the link spelling of the
// item key for a non-generic function; that and "." and the first 16 hex
// digits of Key.Hash for an instance with arguments.
func symbolOf(env Env, item types.ItemID, k Key, args []types.GenericArg) string {
	it := env.Items().Get(item)
	if fd, ok := it.Decl.(*types.FuncDecl); ok && fd.Sig.Extern {
		return env.Table().Interner().Str(it.Name)
	}
	if it.Kind == types.KindLiteral {
		return "mk.fn." + hex.EncodeToString(k.Hash[:8])
	}
	key := itemSymbolKey(env.Items(), it)
	if len(args) == 0 {
		return "mk." + key
	}
	return "mk." + key + "." + hex.EncodeToString(k.Hash[:8])
}

// maxImplSymbolKeyLen bounds the impl portion of a link symbol in bytes.
// The method name and any instance suffix are added separately.
const maxImplSymbolKeyLen = 200

// itemSymbolKey abbreviates an oversized impl owner only for linkage. The
// full item key still names the item and keys its instances.
func itemSymbolKey(items *types.Items, it *types.Item) string {
	key := it.Key.String()
	if len(key) <= maxImplSymbolKeyLen {
		return key
	}
	for id := it.Owner; id != types.NoItem; {
		owner := items.Get(id)
		if owner.Kind == types.KindImpl {
			impl := owner.Key.String()
			if len(impl) <= maxImplSymbolKeyLen {
				return key
			}
			if tail, ok := strings.CutPrefix(key, impl); ok {
				return shortImplSymbolKey(impl) + tail
			}
			return key
		}
		id = owner.Owner
	}
	return key
}

// shortImplSymbolKey abbreviates an impl key over maxImplSymbolKeyLen bytes.
func shortImplSymbolKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	// '@' cannot start a bracket argument, so the abbreviation cannot
	// collide with an exact spelling. Keep both heads when they fit so
	// tools can still attribute a profile record to its interface and type.
	digest := "@" + hex.EncodeToString(sum[:])
	if open, sep := strings.IndexByte(key, '['), strings.LastIndex(key, " for "); open >= 0 && sep > open {
		head, tail := key[:open+1], key[sep:]
		if len(head)+len(digest)+1+len(tail) <= maxImplSymbolKeyLen {
			return head + digest + "]" + tail
		}
	}
	end := maxImplSymbolKeyLen - len(digest)
	for !utf8.RuneStart(key[end]) {
		end--
	}
	return key[:end] + digest
}

// nameOf is the readable spelling of an instance: the item key, then its
// arguments in brackets, consts by value. Never identity.
func nameOf(env Env, item types.ItemID, args []types.GenericArg) string {
	it := env.Items().Get(item)
	if len(args) == 0 {
		return it.Key.String()
	}
	var b strings.Builder
	b.WriteString(it.Key.String())
	b.WriteByte('[')
	for i, a := range args {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(env.Table().GenericArgString(a, nil))
	}
	b.WriteByte(']')
	return b.String()
}
