// Why: Mk's borrow rules guarantee non-overlapping access paths not only
// between bare slice parameters (aliasscope.go) but also across depth-1 and
// depth-2 projections inside &Struct, mut Struct, view struct, and plain view
// struct parameters, and between a struct's header words and its mutable slice
// elements. Without scoped alias metadata on these nested loads and stores,
// LLVM reloads invariant slice {ptr, len} headers and scalar fields across
// element stores inside VM and bump-pool loops and keeps runtime alias checks.
//
// What: fieldHeld, inlineFreezeSafe, depth-1 and depth-2 projection discovery
// (collectAliasRegions / computeAliasPairs), the fnAlias projection trie, and
// the step helpers used by placeAddr and aliasAddr.
//
// How: walk eligible non-var, non-held parameters in deterministic declaration
// order up to two pointer/slice indirection hops past each struct root,
// assigning one aliasRegion per header or leaf slice/reference target while
// rejecting any path that traverses !Freeze, Interior, LoanInterior, MutView,
// or raw pointers. Pair regions symmetrically with !noalias only when at least
// one side has an exclusive (mut) path not behind a shared & or [], then
// prune regions with no disjoint partners so pure read-only or single-region
// functions emit no extra metadata.

package codegen

import (
	"strconv"

	"mk/internal/abi"
	"mk/internal/llvm"
	"mk/internal/mir"
	"mk/internal/types"
)

const maxAliasDepth = 2

// aliasRegion is one disjoint memory region tracked for scoped alias metadata.
type aliasRegion struct {
	local   mir.LocalID
	label   string
	mut     bool // exclusive access path (mut root / mut field not behind &)
	header  bool // struct/value header words rather than element/pointee targets
	scope   llvm.MD
	self    llvm.MD
	noalias llvm.MD
	targets []int
}

// aliasNode is a cursor node in a parameter's projection trie so placeAddr
// resolves scopes step by step without path allocations.
type aliasNode struct {
	scope  int32
	leaf   bool
	fields map[uint32]*aliasNode
	deref  *aliasNode
	elem   *aliasNode
}

// fnAlias holds the active scoped alias regions and parameter projection tries
// for one function body.
type fnAlias struct {
	regions []aliasRegion
	params  []*aliasNode
	leaves  map[int32]*aliasNode
}

func (a *fnAlias) localNode(l mir.LocalID) *aliasNode {
	if a == nil || int(l) >= len(a.params) {
		return nil
	}
	return a.params[l]
}

func (a *fnAlias) leafOf(scope int32) *aliasNode {
	if scope == 0 || a == nil {
		return nil
	}
	if n := a.leaves[scope]; n != nil {
		return n
	}
	if a.leaves == nil {
		a.leaves = map[int32]*aliasNode{}
	}
	n := &aliasNode{scope: scope, leaf: true}
	a.leaves[scope] = n
	return n
}

func nodeScope(n *aliasNode) int32 {
	if n == nil {
		return 0
	}
	return n.scope
}

func (n *aliasNode) fieldStep(fa *fnAlias, idx uint32) *aliasNode {
	if n == nil {
		return nil
	}
	if n.leaf {
		return n
	}
	if ch := n.fields[idx]; ch != nil {
		return ch
	}
	return fa.leafOf(n.scope)
}

func (n *aliasNode) arrayStep(fa *fnAlias) *aliasNode {
	if n == nil {
		return nil
	}
	if n.leaf {
		return n
	}
	return fa.leafOf(n.scope)
}

func (n *aliasNode) derefStep() *aliasNode {
	if n == nil || n.leaf {
		return nil
	}
	return n.deref
}

func (n *aliasNode) elemStep() *aliasNode {
	if n == nil || n.leaf {
		return nil
	}
	return n.elem
}

func (n *aliasNode) downcastStep() *aliasNode {
	if n == nil || !n.leaf {
		return nil
	}
	return n
}

// inlineFreezeSafe reports whether values of type t cannot mutate via interior
// mutability (Cell, Mutex, Chan, Atomic, Scope, mut view struct, or inline
// raw pointers) when accessed through a shared reference or unchanged header.
func (g *packGen) inlineFreezeSafe(t types.TypeID) bool {
	return g.inlineFreezeWalk(t, map[types.TypeID]bool{})
}

func (g *packGen) inlineFreezeWalk(t types.TypeID, seen map[types.TypeID]bool) bool {
	if t == types.NoType {
		return false
	}
	f := g.env.Facts(t)
	if !f.Freeze || f.Interior || f.LoanInterior || f.MutView || f.Allocator {
		return false
	}
	ty := g.tt.Get(t)
	switch ty.Kind {
	case types.KNone, types.KParam, types.KSelf, types.KInfer, types.KPoison, types.KRawPtr:
		return false
	case types.KInt, types.KIntPtr, types.KFloat, types.KBool, types.KChar, types.KVoid,
		types.KStr, types.KFn, types.KRef, types.KMut, types.KSlice, types.KMutSlice:
		return true
	case types.KErrorSet:
		for _, vr := range g.layout(t).Variants {
			for _, fl := range vr.Fields {
				if !g.inlineFreezeWalk(fl.Type, seen) {
					return false
				}
			}
		}
		return true
	case types.KErrorUnion:
		if !g.inlineFreezeWalk(ty.Elem, seen) {
			return false
		}
		for _, vr := range g.layout(t).Variants {
			for _, fl := range vr.Fields {
				if !g.inlineFreezeWalk(fl.Type, seen) {
					return false
				}
			}
		}
		return true
	case types.KArray, types.KOptional:
		return g.inlineFreezeWalk(ty.Elem, seen)
	case types.KRecord:
		for _, fl := range g.layout(t).Fields {
			if !g.inlineFreezeWalk(fl.Type, seen) {
				return false
			}
		}
		return true
	case types.KNamed:
		if seen[t] {
			return true
		}
		seen[t] = true
		it := g.items.Get(ty.Item)
		if sd, ok := it.Decl.(*types.StructDecl); ok {
			if sd.MutView {
				return false
			}
			for _, fl := range g.layout(t).Fields {
				if !g.inlineFreezeWalk(fl.Type, seen) {
					return false
				}
			}
			return true
		}
		if _, ok := it.Decl.(*types.EnumDecl); ok {
			for _, vr := range g.layout(t).Variants {
				for _, fl := range vr.Fields {
					if !g.inlineFreezeWalk(fl.Type, seen) {
						return false
					}
				}
			}
			return true
		}
		return false
	}
	return false
}

// holdsPtrOrSlice reports whether t directly is or contains a reference, slice,
// raw pointer, function value, or non-Freeze interior-mutable value.
func (g *packGen) holdsPtrOrSlice(t types.TypeID) bool {
	return g.holdsPtrOrSliceWalk(t, map[types.TypeID]bool{})
}

func (g *packGen) holdsPtrOrSliceWalk(t types.TypeID, seen map[types.TypeID]bool) bool {
	if t == types.NoType {
		return false
	}
	f := g.env.Facts(t)
	if f.Carrier || f.Interior || f.LoanInterior || !f.Freeze || f.MutView || f.Allocator {
		return true
	}
	ty := g.tt.Get(t)
	switch ty.Kind {
	case types.KRef, types.KMut, types.KSlice, types.KMutSlice, types.KStr, types.KRawPtr, types.KFn:
		return true
	case types.KErrorSet:
		for _, vr := range g.layout(t).Variants {
			for _, fl := range vr.Fields {
				if g.holdsPtrOrSliceWalk(fl.Type, seen) {
					return true
				}
			}
		}
		return false
	case types.KErrorUnion:
		if g.holdsPtrOrSliceWalk(ty.Elem, seen) {
			return true
		}
		for _, vr := range g.layout(t).Variants {
			for _, fl := range vr.Fields {
				if g.holdsPtrOrSliceWalk(fl.Type, seen) {
					return true
				}
			}
		}
		return false
	case types.KArray, types.KOptional:
		return g.holdsPtrOrSliceWalk(ty.Elem, seen)
	case types.KRecord:
		for _, fl := range g.layout(t).Fields {
			if g.holdsPtrOrSliceWalk(fl.Type, seen) {
				return true
			}
		}
		return false
	case types.KNamed:
		if seen[t] {
			return false
		}
		seen[t] = true
		it := g.items.Get(ty.Item)
		if sd, ok := it.Decl.(*types.StructDecl); ok && sd.MutView {
			return true
		}
		lay := g.layout(t)
		for _, fl := range lay.Fields {
			if g.holdsPtrOrSliceWalk(fl.Type, seen) {
				return true
			}
		}
		for _, vr := range lay.Variants {
			for _, fl := range vr.Fields {
				if g.holdsPtrOrSliceWalk(fl.Type, seen) {
					return true
				}
			}
		}
		return false
	}
	return false
}

// isStructLikeAggregate reports whether t is a struct or record whose fields
// follow StructDecl / Record layout without tagged downcasts.
func (g *packGen) isStructLikeAggregate(t types.TypeID) bool {
	ty := g.tt.Get(t)
	if ty.Kind == types.KRecord {
		return true
	}
	if ty.Kind != types.KNamed {
		return false
	}
	sd, ok := g.items.Get(ty.Item).Decl.(*types.StructDecl)
	return ok && !sd.MutView
}

// hasAliasableSubfields reports whether t (or inline fields within t) contains
// at least one Freeze-safe slice or reference field.
func (g *packGen) hasAliasableSubfields(t types.TypeID) bool {
	return g.hasAliasableSubWalk(t, map[types.TypeID]bool{})
}

func (g *packGen) hasAliasableSubWalk(t types.TypeID, seen map[types.TypeID]bool) bool {
	ty := g.tt.Get(t)
	if ty.IsSliceLike() {
		if ty.Kind == types.KStr {
			return true
		}
		return g.inlineFreezeSafe(ty.Elem)
	}
	if ty.IsReference() {
		return g.inlineFreezeSafe(ty.Elem)
	}
	if !g.isStructLikeAggregate(t) || seen[t] {
		return false
	}
	seen[t] = true
	for _, fl := range g.layout(t).Fields {
		if g.hasAliasableSubWalk(fl.Type, seen) {
			return true
		}
	}
	return false
}

// fieldHeld reports which parameter locals (indexed by LocalID) have their
// headers modified or borrowed in a way that invalidates header or field
// alias assumptions. Assignments to non-carrier scalar/plain fields inside
// mut Struct (such as vm.ip or pool.top) and element accesses behind ProjIndex
// are permitted.
func (fg *fnGen) fieldHeld() []bool {
	b, g := fg.b, fg.g
	held := make([]bool, int(b.ParamCount)+1)
	hasSliceIndex := func(local mir.LocalID, projs []mir.Projection) bool {
		curT := b.Locals[local].Type
		for _, st := range projs {
			if st.Kind == mir.ProjIndex && g.tt.Get(curT).IsSliceLike() {
				return true
			}
			curT = st.Type
		}
		return false
	}
	markWrite := func(p mir.Place) {
		if p.Local < 1 || int(p.Local) > int(b.ParamCount) || held[p.Local] {
			return
		}
		projs := b.Proj(p)
		if len(projs) == 0 {
			held[p.Local] = true
			return
		}
		if hasSliceIndex(p.Local, projs) {
			return
		}
		pt := g.tt.Get(b.Locals[p.Local].Type)
		if !pt.IsReference() {
			for _, st := range projs {
				if st.Kind == mir.ProjDeref {
					if projs[len(projs)-1].Kind == mir.ProjDeref || g.holdsPtrOrSlice(b.PlaceType(p)) {
						held[p.Local] = true
					}
					return
				}
			}
			held[p.Local] = true
			return
		}
		if pt.Kind != types.KMut || len(projs) == 1 || projs[len(projs)-1].Kind == mir.ProjDeref || g.holdsPtrOrSlice(b.PlaceType(p)) {
			held[p.Local] = true
		}
	}
	markRef := func(p mir.Place) {
		if p.Local < 1 || int(p.Local) > int(b.ParamCount) || held[p.Local] {
			return
		}
		if hasSliceIndex(p.Local, b.Proj(p)) {
			return
		}
		held[p.Local] = true
	}
	markSlice := func(p mir.Place) {
		if p.Local < 1 || int(p.Local) > int(b.ParamCount) || held[p.Local] {
			return
		}
		// Taking a slice of an inline KArray inside a parameter borrows the
		// parameter's header/payload storage; slicing an already-indirect slice
		// only copies and offsets its existing data pointer.
		projs := b.Proj(p)
		curT := b.Locals[p.Local].Type
		if len(projs) > 0 {
			curT = projs[len(projs)-1].Type
		}
		if g.tt.Get(curT).Kind == types.KArray {
			markRef(p)
		}
	}
	for bi := range b.Blocks {
		blk := &b.Blocks[bi]
		for si := range blk.Stmts {
			s := &blk.Stmts[si]
			switch s.Kind {
			case mir.StAssign:
				markWrite(s.Place)
				switch s.Rvalue.Kind {
				case mir.RvRef:
					markRef(s.Rvalue.Place)
				case mir.RvSlice:
					markSlice(s.Rvalue.Place)
				}
			case mir.StAsm:
				for _, o := range b.Asms[s.Asm].Operands {
					if o.Kind == mir.AsmOut || o.Kind == mir.AsmLateOut || o.Kind == mir.AsmInOut || o.Kind == mir.AsmInLateOut {
						if o.Out.Local != mir.NoLocal {
							markWrite(o.Out)
						}
					}
				}
			}
		}
		if t := &blk.Term; isCall(t) {
			markWrite(t.Dest)
			if t.HasErr {
				markWrite(mir.LocalPlace(t.Err.Error))
			}
			// A reborrowed struct reference, a `mut Struct` parameter passed
			// on whole included, lets the callee rewrite the struct's slice
			// and pointer fields (Swap(mut p.a, mut p.b)), so the same memory
			// is reached under another field's scope after the call. A
			// reborrowed slice leaves the headers alone, and a `mut T` whose
			// T holds no pointer or slice only has T's own bytes rewritten.
			for _, a := range b.Args[t.Args.Start:t.Args.End()] {
				if a.Mode == mir.ArgReborrow && (a.Operand.Kind == mir.OpCopy || a.Operand.Kind == mir.OpMove) {
					p := a.Operand.Place
					pt := g.tt.Get(b.PlaceType(p))
					if !pt.IsSliceLike() && (pt.Kind != types.KMut || g.holdsPtrOrSlice(pt.Elem)) {
						markRef(p)
					}
				}
			}
		}
	}
	return held
}

type aliasBuilder struct {
	fg      *fnGen
	regions []aliasRegion
	params  []*aliasNode
}

func (ab *aliasBuilder) addRegion(local mir.LocalID, label string, mut, header bool) int32 {
	ab.regions = append(ab.regions, aliasRegion{
		local:  local,
		label:  label,
		mut:    mut,
		header: header,
	})
	return int32(len(ab.regions))
}

func (ab *aliasBuilder) expandStructFields(node *aliasNode, t types.TypeID, local mir.LocalID, prefix string, ownerMut bool, hop int, inlineSeen map[types.TypeID]bool) {
	if hop >= maxAliasDepth || node == nil || inlineSeen[t] {
		return
	}
	g := ab.fg.g
	if !g.isStructLikeAggregate(t) {
		return
	}
	inlineSeen[t] = true
	defer delete(inlineSeen, t)

	fields := g.layout(t).Fields
	for fi, fl := range fields {
		ft := fl.Type
		if g.reprOf(ft).kind == rZero {
			continue
		}
		ftTag := g.tt.Get(ft)
		fName := prefix + ".f" + strconv.Itoa(fi)
		switch {
		case ftTag.IsSliceLike():
			elem := types.U8
			if ftTag.Kind != types.KStr {
				elem = ftTag.Elem
			}
			if !g.inlineFreezeSafe(elem) || g.reprOf(elem).kind == rZero {
				continue
			}
			elemMut := ownerMut && ftTag.Kind == types.KMutSlice
			sc := ab.addRegion(local, fName, elemMut, false)
			child := &aliasNode{scope: node.scope}
			child.elem = &aliasNode{scope: sc, leaf: true}
			if node.fields == nil {
				node.fields = map[uint32]*aliasNode{}
			}
			node.fields[uint32(fi)] = child
		case ftTag.IsReference():
			pointee := ftTag.Elem
			if !g.inlineFreezeSafe(pointee) || g.reprOf(pointee).kind == rZero {
				continue
			}
			derefMut := ownerMut && ftTag.Kind == types.KMut
			sc := ab.addRegion(local, fName+" header", derefMut, true)
			child := &aliasNode{scope: node.scope}
			derefNode := &aliasNode{scope: sc}
			child.deref = derefNode
			if node.fields == nil {
				node.fields = map[uint32]*aliasNode{}
			}
			node.fields[uint32(fi)] = child
			if g.isStructLikeAggregate(pointee) {
				ab.expandStructFields(derefNode, pointee, local, fName, derefMut, hop+1, map[types.TypeID]bool{})
			} else if ptTag := g.tt.Get(pointee); ptTag.Kind == types.KArray {
				// Fixed array behind a ref stays in derefNode's scope via arrayStep.
				_ = ptTag
			}
		case g.isStructLikeAggregate(ft):
			if !g.inlineFreezeSafe(ft) || !g.hasAliasableSubfields(ft) {
				continue
			}
			child := &aliasNode{scope: node.scope}
			ab.expandStructFields(child, ft, local, fName, ownerMut, hop, inlineSeen)
			if len(child.fields) > 0 {
				if node.fields == nil {
					node.fields = map[uint32]*aliasNode{}
				}
				node.fields[uint32(fi)] = child
			}
		}
	}
}

// buildFieldAlias constructs parameter regions, computes borrow-sound !noalias
// pairs, prunes unpaired regions, and returns nil when nothing qualifies.
func (fg *fnGen) buildFieldAlias() *fnAlias {
	g, b, sig := fg.g, fg.b, fg.sig
	held := fg.fieldHeld()

	hasStruct := false
	for i := 0; i < int(b.ParamCount); i++ {
		l := mir.LocalID(i + 1)
		if b.Locals[l].Var || held[l] || (fg.promoted != nil && fg.promoted[l] != 0) {
			continue
		}
		t := b.Locals[l].Type
		if g.reprOf(t).kind == rZero {
			continue
		}
		ty := g.tt.Get(t)
		switch {
		case g.isStructLikeAggregate(t):
			if g.inlineFreezeSafe(t) && g.hasAliasableSubfields(t) {
				hasStruct = true
			}
		case ty.IsReference():
			pt := ty.Elem
			if (g.isStructLikeAggregate(pt) || g.tt.Kind(pt) == types.KArray) && g.inlineFreezeSafe(pt) {
				hasStruct = true
			}
		}
	}

	ab := &aliasBuilder{
		fg:     fg,
		params: make([]*aliasNode, int(b.ParamCount)+1),
	}

	for i := 0; i < int(b.ParamCount); i++ {
		l := mir.LocalID(i + 1)
		if b.Locals[l].Var || held[l] || (fg.promoted != nil && fg.promoted[l] != 0) {
			continue
		}
		t := b.Locals[l].Type
		if g.reprOf(t).kind == rZero {
			continue
		}
		ty := g.tt.Get(t)
		sl := sig.s.Params[i]
		pName := "param " + strconv.Itoa(i)

		switch {
		case ty.IsSliceLike():
			if !hasStruct && (sl.Kind == abi.Ignore || (sl.Kind == abi.Direct && !sig.array[i])) {
				continue
			}
			var elemMut, ok bool
			switch ty.Kind {
			case types.KMutSlice:
				elemMut = true
				ok = g.inlineFreezeSafe(ty.Elem)
			case types.KStr:
				ok = true
			case types.KSlice:
				ok = g.inlineFreezeSafe(ty.Elem)
			}
			if ok {
				if hasStruct && ty.Kind != types.KStr && g.reprOf(ty.Elem).kind == rZero {
					continue
				}
				sc := ab.addRegion(l, pName, elemMut, false)
				ab.params[l] = &aliasNode{elem: &aliasNode{scope: sc, leaf: true}}
			}

		case g.isStructLikeAggregate(t):
			if !g.inlineFreezeSafe(t) || !g.hasAliasableSubfields(t) {
				continue
			}
			sc := ab.addRegion(l, pName+" header", false, true)
			root := &aliasNode{scope: sc}
			ab.params[l] = root
			ab.expandStructFields(root, t, l, pName, true, 0, map[types.TypeID]bool{})

		case ty.IsReference():
			pointee := ty.Elem
			if !g.inlineFreezeSafe(pointee) || g.reprOf(pointee).kind == rZero {
				continue
			}
			isStructRef := g.isStructLikeAggregate(pointee) || g.tt.Kind(pointee) == types.KArray
			if !isStructRef && (!hasStruct || g.tt.Get(pointee).IsSliceLike()) {
				continue
			}
			mutRoot := ty.Kind == types.KMut
			sc := ab.addRegion(l, pName+" header", mutRoot, true)
			derefNode := &aliasNode{scope: sc}
			ab.params[l] = &aliasNode{deref: derefNode}
			if g.isStructLikeAggregate(pointee) {
				ab.expandStructFields(derefNode, pointee, l, pName, mutRoot, 0, map[types.TypeID]bool{})
			}
		}
	}

	n := len(ab.regions)
	if n < 2 {
		return nil
	}

	anyEdge := false
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			if !ab.regions[i].mut && !ab.regions[j].mut {
				continue
			}
			ab.regions[i].targets = append(ab.regions[i].targets, j)
			ab.regions[j].targets = append(ab.regions[j].targets, i)
			anyEdge = true
		}
	}
	if !anyEdge {
		return nil
	}

	// Prune regions with no !noalias partners and remap remaining scope IDs.
	remap := make([]int32, n+1)
	var kept []aliasRegion
	for idx := range ab.regions {
		if len(ab.regions[idx].targets) == 0 {
			continue
		}
		remap[idx+1] = int32(len(kept) + 1)
		kept = append(kept, ab.regions[idx])
	}
	for k := range kept {
		old := kept[k].targets
		kept[k].targets = make([]int, len(old))
		for ti, oldIdx := range old {
			kept[k].targets[ti] = int(remap[oldIdx+1] - 1)
		}
	}
	var remapNode func(*aliasNode) *aliasNode
	seenNodes := map[*aliasNode]bool{}
	remapNode = func(nd *aliasNode) *aliasNode {
		if nd == nil || seenNodes[nd] {
			return nd
		}
		seenNodes[nd] = true
		if nd.scope > 0 {
			nd.scope = remap[nd.scope]
		}
		for _, ch := range nd.fields {
			remapNode(ch)
		}
		remapNode(nd.deref)
		remapNode(nd.elem)
		return nd
	}
	for li := range ab.params {
		remapNode(ab.params[li])
	}

	return &fnAlias{
		regions: kept,
		params:  ab.params,
	}
}
