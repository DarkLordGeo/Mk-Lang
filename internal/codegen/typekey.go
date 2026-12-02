// Why: std.dyn's type-erased references check the type at run time, so a
// Ref.Of in one pack and a Ref.Get in another must agree on a key for T.
//
// What: std.dyn.erased.Key[T]() (typeKeyIntrinsic), typeKey, and typeKeys,
// the program's table that catches collisions.
//
// How: T's type key is a compile-time constant, distinct for distinct
// types of one program and the same in every build and every object pack:
// the first 8 bytes of a SHA-256 hash of T's canonical encoding.

package codegen

import (
	"sort"
	"strings"
	"sync"

	"mk/internal/mir"
	"mk/internal/source"
	"mk/internal/types"
)

// typeKeyIntrinsic is the std item whose calls fold to typeKey.
const typeKeyIntrinsic = "std.dyn.erased.Key"

// typeKey delegates to types.TypeKey.
func typeKey(tt *types.Table, t types.TypeID) uint64 {
	return types.TypeKey(tt, t)
}

// typeKeys is the program's table of type keys, built on the first Key call
// any pack emits from every body of the unit (so it covers packs that came
// from the cache too) and shared by every pack. Two types of one program
// with one key are an ICE naming both, as iface's check of error
// identities is.
type typeKeys struct {
	once sync.Once
	keys map[types.TypeID]uint64
	ice  string
}

// typeKeysOf returns u's type key table, building it on first use.
func (u *Unit) typeKeysOf(tt *types.Table) *typeKeys {
	u.idxMu.Lock()
	if u.tkeys == nil {
		u.tkeys = &typeKeys{}
	}
	k := u.tkeys
	u.idxMu.Unlock()
	k.once.Do(func() { k.build(u, tt) })
	return k
}

// build collects the type argument of every Key call in u's bodies.
func (k *typeKeys) build(u *Unit, tt *types.Table) {
	k.keys = map[types.TypeID]uint64{}
	for i := range u.Funcs {
		b := u.Funcs[i].Body
		if b == nil {
			continue
		}
		for bi := range b.Blocks {
			t := &b.Blocks[bi].Term
			if !isCall(t) || t.Callee.Kind != mir.CallDirect || t.Callee.Fn.Args.Len == 0 {
				continue
			}
			if it := tt.Items().Get(t.Callee.Fn.Item); it == nil || it.Key.String() != typeKeyIntrinsic {
				continue
			}
			if t.Kind == mir.TermTailCall {
				source.ICEf(source.Span{}, "codegen: a tail call of the TypeKey intrinsic (check's E0314)")
			}
			ty := b.GenericArgs[t.Callee.Fn.Args.Start].Type
			if _, ok := k.keys[ty]; !ok {
				k.keys[ty] = typeKey(tt, ty)
			}
		}
	}
	k.ice = keyClashes(tt, k.keys)
}

// keyClashes names every set of types of keys that share a key, sorted,
// or is "" when the keys are distinct.
func keyClashes(tt *types.Table, keys map[types.TypeID]uint64) string {
	by := map[uint64][]string{}
	for ty, v := range keys {
		by[v] = append(by[v], tt.TypeString(ty, nil))
	}
	var clash []string
	for v, names := range by {
		if len(names) > 1 {
			sort.Strings(names)
			clash = append(clash, strings.Join(names, " and ")+" share the type key "+hex16(v))
		}
	}
	sort.Strings(clash)
	return strings.Join(clash, "; ")
}

// key is ty's type key, an ICE when the program has a key collision.
func (k *typeKeys) key(tt *types.Table, ty types.TypeID) uint64 {
	if k.ice != "" {
		source.ICEf(source.Span{}, "codegen: %s (std.dyn.erased.Key)", k.ice)
	}
	if v, ok := k.keys[ty]; ok {
		return v
	}
	return typeKey(tt, ty)
}

// hex16 spells v as 16 hex digits.
func hex16(v uint64) string {
	const digits = "0123456789abcdef"
	var b [16]byte
	for i := 15; i >= 0; i-- {
		b[i] = digits[v&15]
		v >>= 4
	}
	return string(b[:])
}
