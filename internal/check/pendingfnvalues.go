// Why: a flow-pending module-private function has a fn type with no flows
// while bodies are checked, and borrow judges a call through any fn value it
// cannot trace to one item by that type alone. Each place such a function
// becomes a value must therefore be judged (E0608, stage 7) against the type
// the value takes, also where that type is the function's own: an array
// element, some(..), an if or match arm, a field, a var, an argument of the
// same type, a capture.
//
// What: pendingFnValue (the conversion every checked expression naming a
// flow-pending function makes), dropOwnFnConvs, and settlePendingFnConvs (the
// end of a unit: captures and other reads of exact locals, and reads of a
// function that no checked expression recorded, become conversions, and the
// callee of a call converts nothing).
//
// How: expr calls pendingFnValue after fnConvert; with no expected type the
// conversion is to the expression's own type and is marked own, so that a
// declared target met later (deferFnFlowsCovered), an exact binding
// (recordPendingFnBind) or a call of the value replaces it. run calls
// settlePendingFnConvs last, which walks the unit's syntax once for callees
// and for reads of exact locals or of functions that no checked expression
// recorded (an operand of a conversion or of `&`).

package check

import (
	"slices"

	"mk/internal/ast"
	"mk/internal/types"
)

// pendingFnValue records the conversion of e, checked against want with type
// t, when e names flow-pending functions and fnConvert recorded none: to want
// when e fits it, or to t, marked own, when nothing was expected. A
// parenthesised expression is recorded by its operand; a mismatch is E0301's.
func (u *unit) pendingFnValue(e ast.Expr, want, t types.TypeID) {
	if _, paren := e.(*ast.ParenExpr); paren {
		return
	}
	own := want == types.NoType
	target := t
	if !own {
		if want == types.Poison || !u.assignable(want, t) {
			return
		}
		target = want
	}
	if t == types.Poison || u.tab.Kind(target) != types.KFn {
		return
	}
	for _, ref := range u.pendingFnSources(e) {
		u.b.PendingFnConvs = append(u.b.PendingFnConvs, PendingFnConv{
			At:       e.Span(),
			Item:     ref.item,
			Args:     ref.args,
			WantType: target,
			node:     e.ID(),
			own:      own,
		})
	}
}

// dropOwnFnConvs removes the conversions to its own type recorded for the
// expression node.
func (u *unit) dropOwnFnConvs(node ast.NodeID) {
	u.b.PendingFnConvs = slices.DeleteFunc(u.b.PendingFnConvs, func(c PendingFnConv) bool {
		return c.own && c.node == node
	})
}

// settlePendingFnConvs ends the unit's conversions. A capturing literal reads
// an exact local through its environment, where a call is judged by the
// local's type: a conversion to that type, at the binding. Any other read of
// an exact local that no checked expression recorded (an operand of `&`) is a
// conversion to the local's type at the read, and so is a read of a
// flow-pending function (an operand of a conversion or of `&`, checked with
// no expected type) to its own type: a conversion between fn types accepts
// only an equal one, and a copy made through a reference has that type. The
// callee of a call converts nothing: its own conversions are dropped.
func (u *unit) settlePendingFnConvs() {
	if len(u.pendingFnLocals) == 0 && (u.m == nil || len(u.m.pendingFlows) == 0) {
		return
	}
	for _, env := range u.b.Envs {
		for _, src := range env.Sources {
			if src.Kind == UseLocal {
				u.convertExactLocal(src.Local, nil)
			}
		}
	}
	recorded := map[ast.NodeID]bool{}
	for _, c := range u.b.PendingFnConvs {
		recorded[c.node] = true
	}
	callees := map[ast.NodeID]bool{}
	var reads []*ast.Ident
	var items []ast.Expr
	ast.Inspect(u.b.Node, func(n ast.Node) bool {
		switch n := n.(type) {
		case nil:
			return false
		case *ast.FnLit:
			// A literal's body is its own unit.
			return ast.Node(n) == u.b.Node
		case *ast.CallExpr:
			if f := unparenExpr(n.Fun); f != nil {
				callees[f.ID()] = true
			}
			return true
		case *ast.Ident:
			if len(u.pendingFnLocals) > 0 && u.declLocal[n.ID()] == 0 {
				reads = append(reads, n)
			}
		}
		if e, ok := n.(ast.Expr); ok {
			if use, ok := u.useAt(e.ID()); ok && use.Kind == UseItem && u.m != nil && u.m.IsFlowPending(use.Item) {
				items = append(items, e)
			}
		}
		return true
	})
	for _, id := range reads {
		if callees[id.ID()] || recorded[id.ID()] {
			continue
		}
		if use, ok := u.useAt(id.ID()); ok && use.Kind == UseLocal {
			u.convertExactLocal(use.Local, id)
		}
	}
	for _, e := range items {
		if !callees[e.ID()] && !recorded[e.ID()] {
			u.convertItemRead(e)
		}
	}
	u.b.PendingFnConvs = slices.DeleteFunc(u.b.PendingFnConvs, func(c PendingFnConv) bool {
		return c.own && callees[c.node]
	})
}

// convertExactLocal records the conversion of exact local l to its own type:
// at the read at, or at its binding when at is nil.
func (u *unit) convertExactLocal(l LocalID, at *ast.Ident) {
	refs := u.pendingFnLocals[l]
	if len(refs) == 0 || int(l) >= len(u.b.Locals) {
		return
	}
	want := u.b.Locals[l].Type
	if u.tab.Kind(want) != types.KFn {
		return
	}
	for _, ref := range refs {
		c := PendingFnConv{At: ref.at, Item: ref.item, Args: ref.args, WantType: want}
		if at != nil {
			c.At, c.node = at.Span(), at.ID()
		}
		u.b.PendingFnConvs = append(u.b.PendingFnConvs, c)
	}
}

// convertItemRead records the conversion of e, a read of a flow-pending
// function that no checked expression recorded, to e's own fn type.
func (u *unit) convertItemRead(e ast.Expr) {
	t := u.b.TypeOf(e.ID())
	if t == types.NoType || t == types.Poison || u.tab.Kind(t) != types.KFn {
		return
	}
	for _, ref := range u.pendingFnSources(e) {
		u.b.PendingFnConvs = append(u.b.PendingFnConvs, PendingFnConv{
			At:       e.Span(),
			Item:     ref.item,
			Args:     ref.args,
			WantType: t,
			node:     e.ID(),
		})
	}
}

// useAt is the Use recorded for node id, if id is in the unit's range.
func (u *unit) useAt(id ast.NodeID) (Use, bool) {
	i := int(id) - int(u.b.Base)
	if i < 0 || i >= len(u.b.Uses) {
		return Use{}, false
	}
	return u.b.Uses[i], true
}
