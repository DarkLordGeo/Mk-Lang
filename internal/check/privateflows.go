// Why: module-private functions without explicit flow clauses infer their
// algebraic boundary summaries after stage 5, while exported, foreign,
// interface, impl, and indirect fn boundaries keep explicit checked contracts.
//
// What: stage-5 eligibility and trivial empty classification for private flows,
// Module.IsFlowPending and Module.PendingFlows, Body.PendingFnConvs tracking,
// deferred E0608 source lookup on Pending function references and locals, and
// the exact bindings whose calls borrow resolves to one function.
//
// How: runFlows calls classifyPrivateFlow before signatureFlows when a function
// qualifies as an unannotated module-private body; trivial scalar leaves get an
// immediate empty BoundarySummary, and everything else is recorded in
// Module.pendingFlows for stage-7 SCC solving while fnFlowsCovered defers E0608.

package check

import (
	"slices"

	"mk/internal/ast"
	"mk/internal/resolve"
	"mk/internal/source"
	"mk/internal/types"
)

// PendingFnConv records a conversion from a flow-pending module-private
// function (or local holding one) to an expected fn type, verified for E0608
// after the source function's boundary summary settles in stage 7.
// WantType is types.NoType for an unconstrained value binding whose inferred
// summary must still be representable as an indirect fn type.
type PendingFnConv struct {
	At       source.Span
	Item     types.ItemID
	Args     []types.GenericArg
	WantType types.TypeID
	// node is the converted expression without its parentheses (NoNode for a
	// capture); own marks a conversion to the expression's own type, made
	// where no type was expected, which a declared target, a call of the
	// value or an exact binding supersedes (pendingfnvalues.go).
	node ast.NodeID
	own  bool
}

// pendingFnRef is one flow-pending function a value may hold; at is the
// value of the binding that made a local hold it.
type pendingFnRef struct {
	item types.ItemID
	args []types.GenericArg
	at   source.Span
}

// IsFlowPending reports whether unit id in m is an eligible module-private
// function whose omitted flow clauses are inferred in stage 7.
func (m *Module) IsFlowPending(id types.ItemID) bool {
	return m != nil && m.pendingFlows[id]
}

// PendingFlows returns the sorted ItemIDs in m whose omitted flow clauses await
// stage-7 inference.
func (m *Module) PendingFlows() []types.ItemID {
	if m == nil || len(m.pendingFlows) == 0 {
		return nil
	}
	out := make([]types.ItemID, 0, len(m.pendingFlows))
	for id := range m.pendingFlows {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

// classifyPrivateFlow handles eligible module-private functions that wrote no
// flow clauses: trivial leaves get an empty BoundarySummary without entering
// pendingFlows, and all other eligible definitions are marked Pending.
func (m *Module) classifyPrivateFlow(j *flowJob) (handled bool) {
	if !m.isEligiblePrivateFlow(j) {
		return false
	}
	p := &preds{c: m.c, env: j.x.env(), mod: m.ID, exportedOnly: false}
	if m.isTrivialEmptyPrivateFlow(j, p) {
		j.sig.Flows = types.Flows{}
		j.sig.Boundary = &types.BoundarySummary{NumParams: uint32(len(j.sig.Params))}
		return true
	}
	if m.pendingFlows == nil {
		m.pendingFlows = map[types.ItemID]bool{}
	}
	m.pendingFlows[j.it.ID] = true
	j.sig.Flows = types.Flows{}
	j.sig.Boundary = nil
	return true
}

func (x *tctx) env() *Env {
	return x.m.c.NewEnv(x.gens)
}

func (m *Module) isEligiblePrivateFlow(j *flowJob) bool {
	if j == nil || j.lit || j.it == nil || j.it.ID == types.NoItem || j.sig == nil {
		return false
	}
	if j.it.Kind != types.KindFunc {
		return false
	}
	if j.sig.Exported || j.it.Exported || j.sig.Extern {
		return false
	}
	if j.it.Owner != types.NoItem && m.c.cfg.Items.Get(j.it.Owner).Kind == types.KindImpl {
		return false
	}
	fd, ok := j.it.Decl.(*types.FuncDecl)
	if !ok || fd.Bodiless {
		return false
	}
	return !hasWrittenFlowClauses(j.sig, j.cl)
}

func hasWrittenFlowClauses(sig *types.Signature, cl *flowClauses) bool {
	if cl != nil && (cl.hasFrom || len(cl.fields) > 0 || len(cl.stores) > 0 || len(cl.ends) > 0) {
		return true
	}
	if sig == nil {
		return false
	}
	for _, p := range sig.Params {
		if p.Into != types.NoParam || len(p.IntoTargets) > 0 {
			return true
		}
	}
	return false
}

// isTrivialEmptyPrivateFlow reports whether j provably returns no carrier,
// receives no stores through any parameter, touches no globals or calls, and
// needs no boundary inference.
func (m *Module) isTrivialEmptyPrivateFlow(j *flowJob, p *preds) bool {
	if p.carrier(j.sig.Result) {
		return false
	}
	seen := map[types.TypeID]bool{}
	for _, pr := range j.sig.Params {
		if p.carrier(pr.Type) || hasOpaqueOrWritableType(p, pr.Type, seen) {
			return false
		}
	}
	n, fx := m.nodeOf(j.it.ID)
	fd, ok := n.(*ast.FuncDecl)
	if !ok || fd.Body == nil || fx == nil {
		return false
	}
	unsafeOrCall := false
	ast.Inspect(fd.Body, func(c ast.Node) bool {
		if unsafeOrCall || c == nil {
			return false
		}
		switch node := c.(type) {
		case *ast.CallExpr, *ast.FnLit, *ast.ScopeStmt, *ast.AsmStmt:
			unsafeOrCall = true
			return false
		case *ast.UnaryExpr:
			if node.Op == ast.TokAmp || node.Op == ast.TokMut || node.Op == ast.TokStar {
				unsafeOrCall = true
				return false
			}
		}
		if cid := c.ID(); int(cid) < len(fx.info.Refs) {
			if r := fx.info.Refs[cid]; r.Kind == resolve.RefItem {
				it := m.c.cfg.Items.Get(types.ItemID(r.A))
				if it.Kind == types.KindGlobal {
					unsafeOrCall = true
					return false
				}
			}
		}
		return true
	})
	return !unsafeOrCall
}

func hasOpaqueOrWritableType(p *preds, t types.TypeID, seen map[types.TypeID]bool) bool {
	c := p.c
	if t == types.NoType || t == types.Void || t == types.Poison {
		return false
	}
	if p.carrier(t) {
		return true
	}
	ty := c.cfg.Types.Get(t)
	switch ty.Kind {
	case types.KRawPtr, types.KFn, types.KParam, types.KSelf, types.KInfer:
		return true
	case types.KArray, types.KOptional, types.KErrorUnion:
		return hasOpaqueOrWritableType(p, ty.Elem, seen)
	case types.KRecord:
		for _, f := range ty.Fields {
			if hasOpaqueOrWritableType(p, f.Type, seen) {
				return true
			}
		}
		return false
	case types.KNamed:
		if seen[t] {
			return true
		}
		seen[t] = true
		it := c.cfg.Items.Get(ty.Item)
		if it.Kind == types.KindInterface {
			return true
		}
		if (it.ID == c.known.Scope || it.ID == c.known.Arena || it.ID == c.known.Alloc || it.ID == c.known.Heap || it.ID == c.known.Box) && it.ID != types.NoItem {
			return true
		}
		if c.isInteriorWritable(t) {
			return true
		}
		fs, ok := p.fields(t)
		if !ok {
			return true
		}
		for _, f := range fs {
			if hasOpaqueOrWritableType(p, f, seen) {
				return true
			}
		}
	}
	return false
}

// isInteriorWritable reports whether t is a known interior-writable container
// (Cell, Mutex, SpinCore, Chan, Atomic).
func (c *Checker) isInteriorWritable(t types.TypeID) bool {
	ty := c.cfg.Types.Get(t)
	if ty.Kind != types.KNamed {
		return false
	}
	k := c.known
	return ty.Item == k.Cell || ty.Item == k.Mutex || ty.Item == k.SpinCore || ty.Item == k.Chan || ty.Item == k.Atomic
}

func (u *unit) pendingFnSources(e ast.Expr) []pendingFnRef {
	if e == nil || u.m == nil {
		return nil
	}
	cur := unparenExpr(e)
	if cur == nil {
		return nil
	}
	if _, isCall := cur.(*ast.CallExpr); isCall {
		return nil
	}
	if ty := u.b.TypeOf(cur.ID()); ty == types.NoType || u.tab.Get(ty).Kind != types.KFn {
		return nil
	}
	use := u.b.use(cur.ID())
	switch use.Kind {
	case UseItem:
		if u.m.IsFlowPending(use.Item) {
			var args []types.GenericArg
			if int(use.Inst) < len(u.b.Generic) && len(u.b.Generic[use.Inst]) > 0 {
				args = slices.Clone(u.b.Generic[use.Inst])
			}
			return []pendingFnRef{{item: use.Item, args: args}}
		}
	case UseLocal:
		if refs := u.pendingFnLocals[use.Local]; len(refs) > 0 {
			return refs
		}
	}
	return nil
}

// recordPendingFnBind makes the local of an exact binding hold the
// flow-pending functions its value names: an immutable binding with no
// written type whose value is a non-generic flow-pending function or another
// exact local. Borrow resolves a call through such a local to the function's
// own summary, so its value needs only to be representable as a fn value
// (WantType NoType), and the conversion to its own type expr recorded is
// dropped; every other read of the local is a conversion of its own
// (pendingfnvalues.go). Any other binding keeps that conversion: a call
// through it is judged by its type.
func (u *unit) recordPendingFnBind(s *ast.BindStmt) {
	if s.Name == nil || s.Value == nil || s.Type != nil || s.Var {
		return
	}
	id := u.declLocal[s.Name.ID()]
	if id == 0 || int(id) >= len(u.b.Locals) {
		return
	}
	refs := u.pendingFnSources(s.Value)
	if len(refs) == 0 {
		return
	}
	for _, ref := range refs {
		if len(ref.args) > 0 {
			return
		}
	}
	val := unparenExpr(s.Value)
	u.dropOwnFnConvs(val.ID())
	if u.pendingFnLocals == nil {
		u.pendingFnLocals = map[LocalID][]pendingFnRef{}
	}
	held := make([]pendingFnRef, len(refs))
	for i, ref := range refs {
		held[i] = pendingFnRef{item: ref.item, args: ref.args, at: s.Value.Span()}
		u.b.PendingFnConvs = append(u.b.PendingFnConvs, PendingFnConv{
			At:       s.Value.Span(),
			Item:     ref.item,
			Args:     ref.args,
			WantType: types.NoType,
			node:     val.ID(),
		})
	}
	u.pendingFnLocals[id] = held
}

// deferFnFlowsCovered records the conversion of e to want when e names
// flow-pending functions, superseding a conversion to e's own type recorded
// when e was checked with no expected type (an argument unified with a
// generic parameter).
func (u *unit) deferFnFlowsCovered(e ast.Expr, want types.TypeID) bool {
	refs := u.pendingFnSources(e)
	if len(refs) == 0 {
		return false
	}
	node := unparenExpr(e).ID()
	u.dropOwnFnConvs(node)
	for _, ref := range refs {
		u.b.PendingFnConvs = append(u.b.PendingFnConvs, PendingFnConv{
			At:       e.Span(),
			Item:     ref.item,
			Args:     ref.args,
			WantType: want,
			node:     node,
		})
	}
	return true
}
