// Why: exported const handler tables imported across modules have closed-world
// visibility after monomorphization, so keeping preserve_nonecc promotion
// limited to module-private tables left cross-module VM dispatchers on C ABI;
// meanwhile PackFacts must scope promoted-table facts strictly to packs that
// reference them so unrelated packs keep cache hits.
//
// What: pnoneTableVisible, pnoneGlobalItem, and pnoneTablePackFacts.
//
// How: lifts !it.Exported for non-section, non-global-pinned const tables once
// unit-wide escape analysis confirms all reachable binary-wide uses are safe,
// and hashes promoted table shapes and element signatures per referencing pack.

package codegen

import (
	"slices"
	"strings"

	"mk/internal/source"
	"mk/internal/types"
)

// pnoneTableVisible reports whether constant item it/cd is eligible for
// closed-world preserve_nonecc handler table promotion. Module-exported const
// items emit private unnamed_addr storage unless pinned by a linker section or
// Unit.Globals, so closed-world Unit analysis sees every reachable use.
func (g *packGen) pnoneTableVisible(it *types.Item, cd *types.ConstDecl) bool {
	if it == nil || it.Kind != types.KindConst || cd == nil || !cd.HasValue || cd.Section != "" {
		return false
	}
	return !g.pnoneGlobalItem(it.ID)
}

func (g *packGen) pnoneGlobalItem(id types.ItemID) bool {
	for _, gl := range g.u.Globals {
		if gl.Item == id {
			return true
		}
	}
	return false
}

// pnoneTablePackFacts hashes preserve_nonecc dispatch table metadata strictly
// for promoted tables referenced by members of pack p, so edits to tables in
// other packs do not invalidate unrelated packs.
func pnoneTablePackFacts(ag *packGen, p int, s *pnoneSet, h *source.Hasher) {
	if s == nil || len(s.bodyTables) == 0 {
		h.Uvarint(0)
		return
	}
	seen := map[types.ItemID]bool{}
	var tabs []types.ItemID
	for _, fi := range ag.u.Packs[p] {
		for _, ti := range s.bodyTables[fi] {
			if ti != types.NoItem && !seen[ti] {
				seen[ti] = true
				tabs = append(tabs, ti)
			}
		}
	}
	slices.SortFunc(tabs, func(a, b types.ItemID) int {
		return strings.Compare(ag.items.Get(a).Key.String(), ag.items.Get(b).Key.String())
	})
	h.Uvarint(uint64(len(tabs)))
	for _, ti := range tabs {
		h.String(ag.items.Get(ti).Key.String())
		tb := s.tables[ti]
		h.Bool(tb != nil)
		if tb == nil {
			continue
		}
		h.Bool(tb.slice)
		h.Uvarint(uint64(len(tb.elems)))
		for _, elemFI := range tb.elems {
			ef := &ag.u.Funcs[elemFI]
			h.String(ef.Symbol)
			h.Bool(ef.Local)
			h.Bool(ef.Pack == p)
			h.Bool(s.funcs[elemFI])
			h.String(ag.items.Get(ef.Item).Key.String())
		}
	}
}
