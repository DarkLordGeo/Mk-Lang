// Why: module-private functions without explicit flow clauses compute and
// export an algebraic BoundarySummary instead of parameter-named syntax, while
// preserving local borrowing, aliasing, mutability, and public contract checks.
//
// What: InitBoundaryDictionary, InferMustEnd, InferSummary,
// BoundaryCoversFnType, and internal projection, caller write/result
// reconstruction, and fn-value origin tracking helpers in borrow.
//
// How: projects borrow checker loan sets onto symbolic BoundarySummary origins
// (LOCAL, STATIC_RO, GLOBAL_WRITABLE, H(i), B(i,*), and up to 64 2-step
// B(i,path) entries), runs anchored backward MustEndOnSuccess proof before
// may-flow extraction, and reconstructs caller effects and narrow field targets.

package borrow

import (
	"slices"

	"mk/internal/diag"
	"mk/internal/mir"
	"mk/internal/types"
)

// maxBoundarySummaryRows bounds sparse return + write rows before deterministic
// coarsening folds refinements to whole-result and wildcard per-param rows.
const maxBoundarySummaryRows = 256

// InitBoundaryDictionary builds an empty BoundarySummary with deterministic
// path origin dictionary slots selected from env.Sig.Params in declaration order.
func InitBoundaryDictionary(env *Env) *types.BoundarySummary {
	if env == nil || env.Sig == nil {
		return &types.BoundarySummary{}
	}
	return initBoundaryDictionaryWalker(newWalker(env, nil), env.Sig)
}

func initBoundaryDictionaryWalker(w *walker, sig *types.Signature) *types.BoundarySummary {
	if sig == nil {
		return &types.BoundarySummary{}
	}
	bs := &types.BoundarySummary{NumParams: uint32(len(sig.Params))}
	for i, p := range sig.Params {
		param := types.ParamIndex(i + 1)
		base := unwrapOuterRefOrOpt(w.tab, p.Type)
		fs1 := dictStructOrRecordFields(w, base)
		for f1, ft1 := range fs1 {
			if !dictFieldCarrier(w, ft1) {
				continue
			}
			path1 := []uint32{uint32(f1)}
			if _, ok := bs.AddPathOrigin(param, path1); !ok {
				return bs
			}
			sub := unwrapOuterRefOrOpt(w.tab, ft1)
			fs2 := dictStructOrRecordFields(w, sub)
			for f2, ft2 := range fs2 {
				if !dictFieldCarrier(w, ft2) {
					continue
				}
				path2 := []uint32{uint32(f1), uint32(f2)}
				if _, ok := bs.AddPathOrigin(param, path2); !ok {
					return bs
				}
			}
		}
	}
	return bs
}

func dictFieldCarrier(w *walker, t types.TypeID) bool {
	if w.envF != nil {
		return w.carrier(t)
	}
	if t == types.NoType || t == types.Void || t == types.Poison {
		return false
	}
	switch w.tab.Get(t).Kind {
	case types.KRef, types.KMut, types.KSlice, types.KMutSlice, types.KStr, types.KParam, types.KSelf, types.KRecord, types.KNamed:
		return true
	case types.KOptional, types.KArray, types.KErrorUnion:
		return dictFieldCarrier(w, w.tab.Get(t).Elem)
	}
	return false
}

func unwrapOuterRefOrOpt(tab *types.Table, t types.TypeID) types.TypeID {
	for range 3 {
		if t == types.NoType || t == types.Poison {
			return t
		}
		switch ty := tab.Get(t); ty.Kind {
		case types.KRef, types.KMut, types.KOptional:
			t = ty.Elem
		default:
			return t
		}
	}
	return t
}

func dictStructOrRecordFields(w *walker, t types.TypeID) []types.TypeID {
	if t == types.NoType || t == types.Poison {
		return nil
	}
	ty := w.tab.Get(t)
	if ty.Kind != types.KNamed && ty.Kind != types.KRecord {
		return nil
	}
	return w.inlineFields(t)
}

// InferMustEnd computes the anchored whole-parameter MustEndOnSuccess set of
// body before may-flow fixpoint solving.
func InferMustEnd(body *mir.Body, env *Env) []types.ParamIndex {
	if body == nil || env == nil || body.ParamCount == 0 {
		return nil
	}
	c := newChecker(body, env)
	c.setup()
	c.order()
	if len(c.rpo) == 0 {
		return nil
	}
	c.live = c.computeLiveness()
	c.findArgSlots()
	var out []types.ParamIndex
	for p := 1; p <= int(body.ParamCount); p++ {
		loc := mir.LocalID(p)
		grounded := false
		for _, b := range c.rpo {
			if c.blockEndsWhole(b, loc) {
				grounded = true
				break
			}
		}
		if grounded && c.endsProven(loc) {
			out = append(out, types.ParamIndex(p))
		}
	}
	return out
}

// InferSummary runs forward borrow solving and boundary projection on body with
// diagnostic rendering suppressed, returning Result.Boundary and Reads.
func InferSummary(body *mir.Body, env *Env) *Result {
	cp := *env
	cp.InferBoundary = true
	cp.CollectSummaryOnly = true
	return Check(body, &cp)
}

func (c *checker) finalizeSummary() {
	if c.inferSum == nil {
		return
	}
	if len(c.env.MustEndOnSuccess) > 0 {
		c.inferSum.MustEndOnSuccess = slices.Clone(c.env.MustEndOnSuccess)
	}
	c.coarsenBoundaryIfOverBudget()
	c.inferSum.Canonicalize()
	c.res.Boundary = c.inferSum
	c.res.HasLocalEscape = c.hasLocalEscape
}

func (c *checker) coarsenBoundaryIfOverBudget() {
	bs := c.inferSum
	if bs == nil || len(bs.Returns)+len(bs.Writes) <= maxBoundarySummaryRows {
		return
	}
	if len(bs.Returns) > 0 {
		var whole types.OriginPair
		for _, r := range bs.Returns {
			whole.Union(r.OriginPair)
		}
		bs.Returns = []types.ReturnDest{{Whole: true, OriginPair: whole}}
	}
	if len(bs.Writes) > 0 {
		byParam := make(map[types.ParamIndex]types.OriginPair)
		for _, w := range bs.Writes {
			cur := byParam[w.Param]
			cur.Union(w.OriginPair)
			byParam[w.Param] = cur
		}
		bs.Writes = make([]types.WriteDest, 0, len(byParam))
		for p, op := range byParam {
			bs.Writes = append(bs.Writes, types.WriteDest{Param: p, OriginPair: op})
		}
	}
}

func (c *checker) staticRONode() staticNode {
	if c.staticRO.root != noRoot {
		return c.staticRO
	}
	r := c.addRoot(rootInfo{kind: rkStatic, local: mir.NoLocal, carrier: true, takes: false})
	l := c.addLoan(loan{place: noPath, target: r, static: true, base: noLoan, loop: mir.NoLoop})
	c.staticRO = staticNode{root: r, loan: l}
	return c.staticRO
}

func (c *checker) calleeBoundary(item types.ItemID, s *types.Signature) *types.BoundarySummary {
	if c.env.PrivateCallee != nil {
		if bs := c.env.PrivateCallee(item); bs != nil {
			return bs
		}
	}
	if s != nil {
		return s.Boundary
	}
	return nil
}

func (c *checker) readPrivateFlow(item types.ItemID, bs *types.BoundarySummary) {
	if item == types.NoItem || c.tab == nil || c.tab.Items() == nil || bs == nil {
		return
	}
	c.res.Reads.Add(types.Read{Kind: types.ReadPrivateFlow, Key: c.tab.Items().Get(item).Key})
}

func boundaryHasGlobalWritable(bs *types.BoundarySummary) bool {
	if bs == nil {
		return false
	}
	if !bs.WriteGlobal.IsEmpty() {
		return true
	}
	for _, r := range bs.Returns {
		if r.Shared.Has(types.OriginIDGlobalWritable) || r.Exclusive.Has(types.OriginIDGlobalWritable) {
			return true
		}
	}
	return false
}

func boundaryHasAnyWrites(bs *types.BoundarySummary, q types.ParamIndex) bool {
	if bs == nil {
		return false
	}
	for _, w := range bs.Writes {
		if w.Param == q {
			return true
		}
	}
	return false
}

func boundaryOriginMovesParam(bs *types.BoundarySummary, q types.ParamIndex) bool {
	if bs == nil || q == types.NoParam || uint32(q) > bs.NumParams {
		return false
	}
	h := bs.HeldOrigin(q)
	for _, w := range bs.Writes {
		if w.Param != q && (w.Shared.Has(h) || w.Exclusive.Has(h)) {
			return true
		}
	}
	return false
}

// inferReturnBoundary checks local/capture escape on a return exit and projects
// whole and per-field return loan sets into c.inferSum.
func (c *checker) inferReturnBoundary(st *state, ctx *stmtCtx) {
	if c.inferSum == nil {
		return
	}
	held0 := c.held(st, 0)
	wholePair := c.projectBoundarySet(st, held0)
	failed := c.checkInferReturnLoans(ctx, held0)
	if fs := c.sets.fieldSets(st.get(0).fv); fs != nil {
		for fi, fset := range fs {
			fp := c.projectBoundarySet(st, fset)
			wholePair.Union(fp)
			if c.checkInferReturnLoans(ctx, fset) {
				failed = true
			}
			if !fp.IsEmpty() {
				c.inferSum.EnsureReturn(false, uint32(fi)).Union(fp)
			}
		}
	}
	if !wholePair.IsEmpty() {
		c.inferSum.EnsureReturn(true, 0).Union(wholePair)
	}
	if failed {
		c.boundaryFail = append(c.boundaryFail, ctx.span)
	}
}

func (c *checker) checkInferReturnLoans(ctx *stmtCtx, s setID) bool {
	failed := false
	for _, l := range c.sets.get(s) {
		lo := &c.loans[l]
		switch {
		case lo.abstract:
			if name, ok := c.loanCapture(loanID(l)); ok {
				failed = true
				c.captureE0609(ctx.span, name, "result-loan", "the literal's result could hold a loan on `"+name+
					"`, which it captured; a capture is no parameter, so no `from` can name it")
			}
		case c.loanIsLocalFrame(loanID(l)):
			failed = true
			c.hasLocalEscape = true
			name := "this value"
			if lo.target != noRoot {
				name = c.rootName(lo.target)
			}
			c.errAt(diag.E0603, ctx.span, "the result borrows %s, which ends when the function returns",
				name).Fact("loan", c.loanFact(loanID(l)))
		}
	}
	return failed
}

func (c *checker) loanIsLocalFrame(l loanID) bool {
	lo := &c.loans[l]
	if lo.abstract || lo.static {
		return false
	}
	if lo.target != noRoot && c.roots[lo.target].frame() {
		return true
	}
	return false
}

func (c *checker) projectBoundarySet(st *state, s setID) types.OriginPair {
	var out types.OriginPair
	if s == emptySet {
		return out
	}
	var seen map[loanID]bool
	for _, l := range c.sets.get(s) {
		c.projectLoanToPair(st, loanID(l), &out, &seen)
	}
	return out
}

func (c *checker) projectLoanToPair(st *state, l loanID, out *types.OriginPair, seen *map[loanID]bool) {
	if seen != nil && *seen != nil && (*seen)[l] {
		return
	}
	lo := &c.loans[l]
	addBit := func(id uint32) {
		if lo.excl {
			out.Exclusive.Set(id)
		} else {
			out.Shared.Set(id)
		}
	}
	switch {
	case lo.abstract:
		if _, cap := c.loanCapture(l); cap {
			return
		}
		if !lo.inner {
			if lo.param != types.NoParam && uint32(lo.param) <= c.inferSum.NumParams {
				addBit(c.inferSum.HeldOrigin(lo.param))
			}
			return
		}
		if lo.param != types.NoParam && uint32(lo.param) <= c.inferSum.NumParams {
			if len(lo.tag) > 0 && len(lo.tag) <= types.MaxBoundaryPathSteps {
				if id, ok := c.inferSum.FindPathOrigin(lo.param, lo.tag); ok {
					addBit(id)
					return
				}
			}
			addBit(c.inferSum.BehindAnyOrigin(lo.param))
		}
	case lo.static:
		if lo.target != noRoot && c.staticTakesStores(lo.target) {
			addBit(types.OriginIDGlobalWritable)
		} else {
			addBit(types.OriginIDStaticRO)
		}
	case lo.holder || lo.element:
		if seen != nil {
			if *seen == nil {
				*seen = map[loanID]bool{}
			}
			(*seen)[l] = true
		}
		if st != nil && lo.target != noRoot && !c.roots[lo.target].frame() {
			for _, sub := range c.sets.get(c.held(st, lo.target)) {
				c.projectLoanToPair(st, loanID(sub), out, seen)
			}
			return
		}
		if c.loanIsLocalFrame(l) {
			addBit(types.OriginIDLocal)
		}
	case lo.target != noRoot:
		ri := &c.roots[lo.target]
		if ri.frame() {
			addBit(types.OriginIDLocal)
		} else if ri.kind == rkAbstract && ri.param != types.NoParam && uint32(ri.param) <= c.inferSum.NumParams {
			if ri.depth <= 1 {
				addBit(c.inferSum.HeldOrigin(ri.param))
			} else {
				addBit(c.inferSum.BehindAnyOrigin(ri.param))
			}
		} else if ri.kind == rkStatic {
			if c.staticTakesStores(lo.target) {
				addBit(types.OriginIDGlobalWritable)
			} else {
				addBit(types.OriginIDStaticRO)
			}
		}
	}
}

func (c *checker) paramN2FieldIndex(p types.ParamIndex, t rootID) int {
	if p == types.NoParam || int(p) >= len(c.params) {
		return -1
	}
	for i, nf := range c.params[p].n2F {
		if nf == t {
			return i
		}
	}
	return -1
}

func (c *checker) writePathForRoot(t rootID, p types.ParamIndex) []uint32 {
	if idx := c.paramN2FieldIndex(p, t); idx >= 0 {
		return []uint32{uint32(idx)}
	}
	return nil
}

func (c *checker) recordAbstractWrite(t rootID, p types.ParamIndex, l loanID) {
	if c.inferSum == nil || p == types.NoParam || uint32(p) > c.inferSum.NumParams {
		return
	}
	path := c.writePathForRoot(t, p)
	dst := c.inferSum.EnsureWrite(p, path)
	var seen map[loanID]bool
	c.projectLoanToPair(nil, l, dst, &seen)
}

func (c *checker) computeFnValOrigins() {
	n := len(c.body.Locals)
	if n == 0 {
		return
	}
	defs := make([]int, n)
	conflict := make([]bool, n)
	direct := make([]types.ItemID, n)
	copyOf := make([]mir.LocalID, n)
	for bi := range c.body.Blocks {
		blk := &c.body.Blocks[bi]
		for si := range blk.Stmts {
			s := &blk.Stmts[si]
			if s.Kind != mir.StAssign {
				continue
			}
			l := s.Place.Local
			if int(l) >= n {
				continue
			}
			if s.Place.Proj.Len != 0 {
				conflict[l] = true
				continue
			}
			defs[l]++
			if defs[l] > 1 {
				conflict[l] = true
				continue
			}
			rv := &s.Rvalue
			switch rv.Kind {
			case mir.RvFnRef:
				if rv.Fn.Args.Len == 0 {
					direct[l] = rv.Fn.Item
				} else {
					conflict[l] = true
				}
			case mir.RvUse:
				if (rv.A.Kind == mir.OpCopy || rv.A.Kind == mir.OpMove) && rv.A.Place.Proj.Len == 0 {
					copyOf[l] = rv.A.Place.Local
				} else {
					conflict[l] = true
				}
			default:
				conflict[l] = true
			}
		}
		t := &blk.Term
		if isCall(t) && t.Dest.Local != mir.NoLocal && int(t.Dest.Local) < n {
			conflict[t.Dest.Local] = true
		}
	}
	var resolve func(l mir.LocalID, depth int) types.ItemID
	resolve = func(l mir.LocalID, depth int) types.ItemID {
		if depth > 16 || int(l) >= n || defs[l] != 1 || conflict[l] {
			return types.NoItem
		}
		if direct[l] != types.NoItem {
			return direct[l]
		}
		if copyOf[l] != mir.NoLocal {
			return resolve(copyOf[l], depth+1)
		}
		return types.NoItem
	}
	for i := range n {
		if item := resolve(mir.LocalID(i), 0); item != types.NoItem {
			if c.fnValOrigins == nil {
				c.fnValOrigins = map[mir.LocalID]types.ItemID{}
			}
			c.fnValOrigins[mir.LocalID(i)] = item
		}
	}
}

func (c *checker) indirectCalleeItem(t *mir.Terminator) types.ItemID {
	if t.Callee.Kind != mir.CallValue || c.fnValOrigins == nil {
		return types.NoItem
	}
	op := t.Callee.Value
	if (op.Kind != mir.OpCopy && op.Kind != mir.OpMove) || op.Place.Proj.Len != 0 {
		return types.NoItem
	}
	return c.fnValOrigins[op.Place.Local]
}

// applyBoundaryWrites reconstructs step-3/4 store effects from fv.boundary onto
// caller arguments and writable global root during one call-rule round.
func (c *checker) applyBoundaryWrites(st *state, ctx *stmtCtx, t *mir.Terminator, fv *flowView, args []mir.Arg,
	argH, argSh, own []setID, round int, endsRoots []rootID, endsStored []setID) bool {
	bs := fv.boundary
	grew := false
	type writeEval struct {
		dst    types.WriteDest
		S, sh  setID
		drop   setID
		dropAt rootID
	}
	evals := make([]writeEval, len(bs.Writes))
	for i, wd := range bs.Writes {
		if int(wd.Param) > len(args) || wd.Param == types.NoParam {
			continue
		}
		S, sh, drop, dropAt := c.boundaryOriginSetsForStore(st, t, fv, bs, wd.OriginPair, wd.Param, args, argH, own, round)
		evals[i] = writeEval{dst: wd, S: S, sh: sh, drop: drop, dropAt: dropAt}
	}
	for _, ev := range evals {
		if ev.S == emptySet {
			continue
		}
		p := int(ev.dst.Param) - 1
		var targetOverride setID
		if len(ev.dst.Path) > 0 {
			base := own[p]
			if round > 0 {
				base = c.sets.unite(own[p], c.sets.minus(c.sets.minus(argH[p], own[p]), argSh[p]))
			}
			if narrowed := c.narrowTargetPath(st, base, ev.dst.Path); narrowed != emptySet && narrowed != base {
				targetOverride = narrowed
			}
		}
		if c.storeArgTarget(st, ctx, targetOverride, argH, argSh, own, round, p, ev.S, ev.sh, endsRoots, endsStored, ev.drop, ev.dropAt) {
			grew = true
		}
	}
	if round == 0 && !bs.WriteGlobal.IsEmpty() {
		gs, _, _, _ := c.boundaryOriginSetsForStore(st, t, fv, bs, bs.WriteGlobal, types.NoParam, args, argH, own, round)
		if gs != emptySet {
			c.storeInto(st, ctx, c.globalNode().root, gs, -1)
		}
	}
	return grew
}

func (c *checker) boundaryOriginSetsForStore(st *state, t *mir.Terminator, fv *flowView, bs *types.BoundarySummary,
	pair types.OriginPair, targetParam types.ParamIndex, args []mir.Arg, argH, own []setID, round int) (S, sh, drop setID, dropAt rootID) {
	dropAt = noRoot
	addOrig := func(id uint32, isExcl bool) {
		switch {
		case id == types.OriginIDLocal:
			// Local escapes should be rejected by callee verification; ignore defensively.
		case id == types.OriginIDStaticRO:
			S = c.sets.add(S, uint32(c.staticRONode().loan))
		case id == types.OriginIDGlobalWritable:
			S = c.sets.add(S, uint32(c.globalNode().loan))
		default:
			orig := bs.Origin(id)
			switch orig.Kind {
			case types.OriginHeld:
				qi := int(orig.Param) - 1
				if qi < 0 || qi >= len(args) {
					return
				}
				if round == 0 {
					S = c.sets.unite(S, argH[qi])
					if isExcl {
						sh = c.sets.unite(sh, c.argShallow(args[qi], argH[qi]))
					} else {
						sh = c.sets.unite(sh, c.argShallow(args[qi], argH[qi]))
					}
				} else {
					added := c.sets.minus(argH[qi], own[qi])
					S = c.sets.unite(S, argH[qi])
					sh = c.sets.unite(sh, c.argShallow(args[qi], own[qi]))
					_ = added
				}
			case types.OriginBehindAny, types.OriginBehindPath:
				if int(orig.Param) > len(args) || !c.storesLoans(t, fv, orig.Param) {
					return
				}
				qi := int(orig.Param) - 1
				alloc := !c.allocReferent(args[qi])
				var rd setID
				if round == 0 {
					rd = c.behindOrigin(st, argH[qi], orig.Path, alloc)
				} else {
					base := c.behindOrigin(st, own[qi], orig.Path, alloc)
					rd = c.sets.unite(base, c.sets.minus(argH[qi], own[qi]))
				}
				S = c.sets.unite(S, rd)
				if !alloc && targetParam != types.NoParam && int(targetParam) <= len(args) {
					if r := c.handleOf(own[qi]); r != noRoot && r == c.handleOf(own[targetParam-1]) {
						drop, dropAt = c.allocMaking(st, r), r
					}
				}
				if c.referentShallow(args[qi], rd) {
					added := c.sets.minus(argH[qi], own[qi])
					rsh := c.sets.minus(c.sets.minus(c.sets.meet(rd, c.behind(st, own[qi])), c.behind(st, added)), added)
					sh = c.sets.unite(sh, rsh)
				}
			}
		}
	}
	pair.Shared.ForEach(func(id uint32) { addOrig(id, false) })
	pair.Exclusive.ForEach(func(id uint32) { addOrig(id, true) })
	return S, sh, drop, dropAt
}

func (c *checker) behindOrigin(st *state, src setID, path []uint32, alloc bool) setID {
	if len(path) == 0 {
		return c.behindKeep(st, src, alloc)
	}
	if narrowed := c.fieldBehindPath(st, src, path); narrowed != emptySet {
		return narrowed
	}
	return c.behindKeep(st, src, alloc)
}

func (c *checker) fieldBehindPath(st *state, src setID, path []uint32) setID {
	if src == emptySet || len(path) == 0 {
		return emptySet
	}
	cur := src
	for _, step := range path {
		var next setID
		for _, l := range c.sets.get(cur) {
			lo := &c.loans[l]
			t := lo.target
			if t == noRoot {
				return emptySet
			}
			ri := &c.roots[t]
			switch {
			case ri.nfields > 0:
				if fs := c.sets.fieldSets(st.get(t).fv); fs != nil && int(step) < len(fs) {
					next = c.sets.unite(next, fs[step])
				} else {
					next = c.sets.unite(next, c.held(st, t))
				}
			case ri.kind == rkAbstract && ri.param != types.NoParam && int(ri.param) < len(c.params):
				pi := &c.params[ri.param]
				if int(step) < len(pi.n2F) && pi.n2F[step] != noRoot {
					next = c.sets.unite(next, c.held(st, pi.n2F[step]))
				} else {
					next = c.sets.unite(next, c.held(st, t))
				}
			default:
				next = c.sets.unite(next, c.held(st, t))
			}
		}
		if next == emptySet {
			return emptySet
		}
		cur = next
	}
	return cur
}

func (c *checker) narrowTargetPath(st *state, src setID, path []uint32) setID {
	if src == emptySet || len(path) == 0 {
		return emptySet
	}
	cur := src
	for _, step := range path {
		var next setID
		for _, l := range c.sets.get(cur) {
			lo := &c.loans[l]
			t := lo.target
			if t == noRoot {
				return emptySet
			}
			ri := &c.roots[t]
			if ri.nfields > 0 {
				if fs := c.sets.fieldSets(st.get(t).fv); fs != nil && int(step) < len(fs) {
					next = c.sets.unite(next, fs[step])
					continue
				}
			}
			if ri.kind == rkAbstract && ri.param != types.NoParam && int(ri.param) < len(c.params) {
				pi := &c.params[ri.param]
				if int(step) < len(pi.n2F) && pi.n2F[step] != noRoot {
					// Point writable walk at the field-isolated loan when available.
					if fl := pi.n2FLoan[step]; fl != noLoan {
						next = c.sets.add(next, uint32(fl))
						continue
					}
				}
			}
			return emptySet
		}
		if next == emptySet {
			return emptySet
		}
		cur = next
	}
	return cur
}

func (c *checker) applyBoundaryResult(st *state, t *mir.Terminator, fv *flowView, argH []setID) (setID, fvID) {
	bs := fv.boundary
	var wholePair types.OriginPair
	for _, r := range bs.Returns {
		if r.Whole {
			wholePair = r.OriginPair
			break
		}
	}
	res := c.boundaryResultSet(st, bs, wholePair, argH)
	if t.Dest.Proj.Len != 0 || t.Dest.Local == mir.NoLocal {
		return res, 0
	}
	destRoot := rootID(t.Dest.Local)
	if c.roots[destRoot].nfields == 0 {
		return res, 0
	}
	fts, ok := c.shapeFields(c.body.PlaceType(t.Dest))
	if !ok {
		return res, 0
	}
	out := make([]setID, len(fts))
	for i, ft := range fts {
		if !c.w.carrier(ft) {
			continue
		}
		found := false
		for _, r := range bs.Returns {
			if !r.Whole && r.Field == uint32(i) {
				out[i] = c.boundaryResultSet(st, bs, r.OriginPair, argH)
				found = true
				break
			}
		}
		if !found {
			out[i] = res
		}
	}
	return res, c.sets.internFV(out)
}

func (c *checker) boundaryResultSet(st *state, bs *types.BoundarySummary, pair types.OriginPair, argH []setID) setID {
	var out setID
	addBit := func(id uint32) {
		switch {
		case id == types.OriginIDLocal:
		case id == types.OriginIDStaticRO:
			out = c.sets.add(out, uint32(c.staticRONode().loan))
		case id == types.OriginIDGlobalWritable:
			out = c.sets.add(out, uint32(c.globalNode().loan))
		default:
			orig := bs.Origin(id)
			if orig.Param == types.NoParam || int(orig.Param) > len(argH) {
				return
			}
			h := argH[orig.Param-1]
			switch orig.Kind {
			case types.OriginHeld:
				out = c.sets.unite(out, h)
			case types.OriginBehindAny:
				out = c.sets.unite(out, c.behind(st, h))
			case types.OriginBehindPath:
				out = c.sets.unite(out, c.behindOrigin(st, h, orig.Path, true))
			}
		}
	}
	pair.Shared.ForEach(addBit)
	pair.Exclusive.ForEach(addBit)
	return out
}

// BoundaryCoversFnType reports whether bs (instantiated by inst on sig) can be
// converted to target fn type want (for E0608 verification after stage-7
// inference). When want is nil, it checks universal representability as a fn
// value (no LOCAL escapes, no global/static writes).
func BoundaryCoversFnType(tab *types.Table, facts func(types.TypeID) types.Facts, sig *types.Signature, bs *types.BoundarySummary, inst []types.GenericArg, want *types.FnType) bool {
	if bs == nil {
		return true
	}
	if !bs.WriteGlobal.IsEmpty() {
		return false
	}
	if hasLocalBit(bs.WriteGlobal) {
		return false
	}
	w := newWalker(&Env{Types: tab, Sig: sig, Facts: facts}, nil)
	carrierOf := func(t types.TypeID) bool {
		if t == types.NoType || facts == nil {
			return true
		}
		return w.carrier(t)
	}
	resType := types.NoType
	if sig != nil {
		resType = sig.Result
		if len(inst) > 0 {
			resType = w.subst(resType, inst)
		}
	}
	resCarrier := carrierOf(resType)
	paramCarrier := func(p types.ParamIndex) bool {
		if sig == nil || p == types.NoParam || int(p) > len(sig.Params) {
			return true
		}
		pt := sig.Params[p-1].Type
		if len(inst) > 0 {
			pt = w.subst(pt, inst)
		}
		return carrierOf(pt)
	}
	// Check static/local write origins even when want == nil.
	for _, wd := range bs.Writes {
		if hasLocalBit(wd.OriginPair) {
			return false
		}
		badStatic := false
		forEachOriginBit(wd.OriginPair, func(id uint32) {
			if id == types.OriginIDStaticRO || id == types.OriginIDGlobalWritable {
				badStatic = true
			}
		})
		if badStatic {
			return false
		}
	}
	for _, r := range bs.Returns {
		if hasLocalBit(r.OriginPair) {
			return false
		}
	}
	if want == nil {
		return true
	}

	// Verify Ends coverage.
	for _, e := range bs.MustEndOnSuccess {
		if !slices.Contains(want.Ends, e) {
			return false
		}
	}

	// Verify Returns coverage.
	targetFlows := types.Flows{Sources: want.Sources, Fields: want.Fields, Stores: want.Stores, Ends: want.Ends}
	if resCarrier {
		for _, r := range bs.Returns {
			var targetSrcs []types.Source
			if r.Whole {
				targetSrcs = want.Sources
			} else {
				targetSrcs = types.FieldSourcesOf(targetFlows, r.Field)
			}
			ok := true
			forEachOriginBit(r.OriginPair, func(id uint32) {
				if !ok {
					return
				}
				switch {
				case id == types.OriginIDLocal:
					ok = false
				case id == types.OriginIDStaticRO:
					// Read-only statics may be returned under any fn type.
				case id == types.OriginIDGlobalWritable:
					if len(targetSrcs) > 0 {
						ok = false
					}
				default:
					orig := bs.Origin(id)
					if !paramCarrier(orig.Param) {
						return
					}
					if !boundaryOriginCoveredBySources(orig, want, targetSrcs) {
						ok = false
					}
				}
			})
			if !ok {
				return false
			}
		}
	}

	// Verify Writes coverage.
	for _, wd := range bs.Writes {
		ok := true
		forEachOriginBit(wd.OriginPair, func(id uint32) {
			if !ok {
				return
			}
			if id < types.NumFixedOrigins {
				ok = false
				return
			}
			orig := bs.Origin(id)
			if !paramCarrier(orig.Param) {
				return
			}
			switch orig.Kind {
			case types.OriginHeld:
				qi := int(orig.Param) - 1
				if qi < 0 || qi >= len(want.Params) {
					ok = false
					return
				}
				if !intoTargetsCover(want.Params[qi].AllIntoTargets(), wd.Param, wd.Path) {
					ok = false
				}
			case types.OriginBehindAny, types.OriginBehindPath:
				if !storesCoverWrite(want.Stores, orig.Param, wd.Param, wd.Path) {
					ok = false
				}
			}
		})
		if !ok {
			return false
		}
	}
	return true
}

func boundaryOriginCoveredBySources(orig types.BoundaryOrigin, want *types.FnType, srcs []types.Source) bool {
	for _, s := range srcs {
		if s.Param == orig.Param {
			switch orig.Kind {
			case types.OriginHeld:
				if !s.Behind {
					return true
				}
			case types.OriginBehindAny:
				if !s.Behind || len(s.Path) == 0 {
					return true
				}
			case types.OriginBehindPath:
				if !s.Behind || pathCovers(s.Path, orig.Path) {
					return true
				}
			}
		}
		if orig.Kind == types.OriginHeld && orig.Param != types.NoParam && int(orig.Param) <= len(want.Params) {
			for _, tgt := range want.Params[orig.Param-1].AllIntoTargets() {
				if tgt.Param == s.Param && !s.Behind {
					return true
				}
			}
		}
	}
	return false
}

func intoTargetsCover(targets []types.IntoTarget, dstParam types.ParamIndex, dstPath []uint32) bool {
	for _, t := range targets {
		if t.Param != dstParam {
			continue
		}
		if pathCoversSteps(t.Path, dstPath) {
			return true
		}
	}
	return false
}

func storesCoverWrite(stores []types.Store, fromParam, dstParam types.ParamIndex, dstPath []uint32) bool {
	for _, s := range stores {
		if s.From != fromParam || s.Into != dstParam {
			continue
		}
		if pathCoversSteps(s.IntoPath, dstPath) {
			return true
		}
	}
	return false
}

func pathCovers(cover []types.FieldStep, target []uint32) bool {
	if len(cover) == 0 {
		return true
	}
	if len(cover) > len(target) {
		return false
	}
	for i, step := range cover {
		if step.Field != target[i] {
			return false
		}
	}
	return true
}

func pathCoversSteps(cover []types.FieldStep, target []uint32) bool {
	return pathCovers(cover, target)
}

func hasLocalBit(p types.OriginPair) bool {
	return p.Shared.Has(types.OriginIDLocal) || p.Exclusive.Has(types.OriginIDLocal)
}

func forEachOriginBit(p types.OriginPair, fn func(id uint32)) {
	p.Shared.ForEach(fn)
	p.Exclusive.ForEach(fn)
}
