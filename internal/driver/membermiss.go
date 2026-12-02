// Why: a member lookup that missed (E0203) reads more than the member
// namespace a foreign reader is given. check sees another module's private
// fields (a private field of the missed name is E0204), and on a miss it
// scans every interface of the reader and its closure, private ones
// included, for a method of that name (E0702 when one declares it). Neither
// is in the type's namespace read, so a stored miss must also cover what
// the scan read, or adding the field or the interface leaves it stale.
//
// What: frontWorld.noItemPart (a ReadNoItem's answer), ifaceScan (the
// closure's interfaces by method name) and build.memberScanReads (the reads
// that cover the scan where noItemPart cannot: the reader's own interfaces,
// and a module's misses on its own types).
//
// How: noItemPart takes the namespace world's answer and, for a type's
// member namespace, adds the private fields of another module's struct or
// error whose names fold equal to the missed one (an exact one is the name
// present) and the keys of the closure's interfaces, the reader's own left
// out, that declare a method of exactly that name; with neither the answer
// is unchanged. The reader's own interfaces are left out because a module
// lookup runs before its items exist: its own tokens, in its prefix, cover
// them there, and a unit keeps memberScanReads' reads of them instead (its
// module's namespace and each own interface's signature). A module's miss
// on one of its own types is dropped from its external reads (its tokens
// cover the type), so the module keeps, for every module of its closure,
// that module's namespace and its private interfaces' signatures (an
// exported interface is in its module's API hash).

package driver

import (
	"slices"
	"strings"
	"sync"

	"mk/internal/iface"
	"mk/internal/source"
	"mk/internal/types"
)

// ifaceScan maps a method name to the keys, sorted, of the interfaces of a
// reader's closure (the reader excluded) that declare it; built once per
// world on first use.
type ifaceScan struct {
	once     sync.Once
	byMethod map[string][]string
}

// ifacesDeclaring is the keys of the closure's interfaces declaring a
// method named n.
func (fw *frontWorld) ifacesDeclaring(n string) []string {
	fw.scan.once.Do(func() {
		fw.scan.byMethod = map[string][]string{}
		if fw.impls == nil || len(fw.impls.mods) == 0 {
			return
		}
		in := fw.Env.Interner
		for _, d := range fw.impls.mods[1:] {
			if d.mod == nil {
				continue
			}
			for _, id := range d.mod.Items {
				it := fw.w.items.Get(id)
				if it.Kind != types.KindInterface {
					continue
				}
				if decl, ok := it.Decl.(*types.InterfaceDecl); ok && decl != nil {
					for _, s := range decl.Methods {
						m := in.Str(s.Name)
						fw.scan.byMethod[m] = append(fw.scan.byMethod[m], it.Key.String())
					}
				}
			}
		}
		for _, ks := range fw.scan.byMethod {
			slices.Sort(ks)
		}
	})
	return slices.Compact(slices.Clone(fw.scan.byMethod[n]))
}

// noItemPart answers a ReadNoItem read r: the namespace world's answer
// (fw.names when set, lookupWorld) and, for a type's member namespace, the
// private fields of another module's struct or error whose names fold
// equal to r.Name and the closure's interfaces declaring a method r.Name.
func (fw *frontWorld) noItemPart(r types.Read) (source.Hash, bool) {
	sw := fw.SessionWorld
	if fw.names != nil {
		sw = fw.names
	}
	h, exists := sw.Part(r)
	tk, isType := strings.CutSuffix(r.Key.String(), ":")
	if exists || !isType {
		return h, exists
	}
	var near []string
	items := fw.w.items
	if id, ok := items.ByKey(types.KeyFromString(tk)); ok {
		it := items.Get(id)
		if fw.Sees(it.Module) && items.Module(it.Module).Path != fw.Reader {
			var fields []types.FieldDecl
			switch d := it.Decl.(type) {
			case *types.StructDecl:
				if d != nil {
					fields = d.Fields
				}
			case *types.ErrorDecl:
				if d != nil {
					fields = d.Fields
				}
			}
			in := fw.Env.Interner
			fold := iface.Fold(r.Name)
			for _, f := range fields {
				if f.Exported {
					continue
				}
				n := in.Str(f.Name)
				if n == r.Name {
					return source.Hash{}, true
				}
				if iface.Fold(n) == fold {
					near = append(near, n)
				}
			}
		}
	}
	ifaces := fw.ifacesDeclaring(r.Name)
	if len(near) == 0 && len(ifaces) == 0 {
		return h, false
	}
	slices.Sort(near)
	hs := source.NewHasher("mk.driver.membermiss.v1")
	hs.Hash(h)
	for _, l := range [][]string{near, ifaces} {
		hs.Uvarint(uint64(len(l)))
		for _, s := range l {
			hs.String(s)
		}
	}
	return hs.Sum(), false
}

// memberScanReads are the reads that cover a member miss's interface scan
// beyond noItemPart. For a unit's reads rs (external false) holding a miss
// on any type: m's namespace and its interfaces' signatures. For m's
// external reads (external true) holding a miss on one of m's own types:
// for every module of m's closure, its namespace and its private
// interfaces' signatures. None otherwise.
func (b *build) memberScanReads(m *modNode, rs []types.Read, external bool) []types.Read {
	if !slices.ContainsFunc(rs, func(r types.Read) bool {
		return r.Kind == types.ReadNoItem && strings.HasSuffix(r.Key.String(), ":") && (!external || b.ownNamespace(m, r.Key))
	}) {
		return nil
	}
	mods := []*modNode{m}
	if external {
		mods = closure(m)
	}
	var out []types.Read
	for _, d := range mods {
		if d.mod == nil {
			continue
		}
		out = append(out, types.Read{Kind: types.ReadExports, Key: types.ModuleKey(d.path)})
		for _, id := range d.mod.Items {
			it := b.w.items.Get(id)
			if it.Kind == types.KindInterface && !(external && it.Exported) {
				out = append(out, types.Read{Kind: types.ReadSignature, Key: it.Key})
			}
		}
	}
	return out
}
