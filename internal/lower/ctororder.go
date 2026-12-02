// Why: a constructor's fields and a record literal's fields evaluate as a
// call's arguments do (R13): every ordinary field left to right, then the
// written &p and mut p fields, each place with its index expressions and
// bounds checks formed only then. Pair(r: mut n, k: Get(&n)) reads n before
// the exclusive borrow begins, so it is no conflict.
//
// What: fieldOperands (the operands of construct and recordLit, in written
// order) and fieldBorrow (whether a written field is a pass-2 borrow form).
//
// How: two passes over the written fields. Pass 1 lowers each ordinary
// field, reading a place into a slot when a later ordinary field or any
// borrow form is not inert for it (the slot rule of operandsInOrder and of
// a call's pass 1). Pass 2 lowers each borrow form, left to right.

package lower

import (
	"mk/internal/ast"
	"mk/internal/mir"
	"mk/internal/types"
)

// fieldOperands lowers the written fields es of a construction or record
// literal and returns their operands in written order: ordinary fields
// first, left to right, then the &p and mut p fields, left to right.
func (bl *builder) fieldOperands(es []ast.Expr) []mir.Operand {
	ops := make([]mir.Operand, len(es))
	late := make([]bool, len(es))
	var borrows []ast.Expr
	for i, e := range es {
		if bl.fieldBorrow(e) {
			late[i] = true
			borrows = append(borrows, e)
		}
	}
	if len(borrows) == 0 {
		return bl.operandsInOrder(es)
	}
	// Pass 1: the ordinary fields. A read runs before every later field
	// and before every borrow form, an earlier one included.
	for i, e := range es {
		if late[i] {
			continue
		}
		op := bl.operand(e)
		if bl.readsLate(op) && (!bl.inertAfter(es[i+1:], op.Place) || !bl.inertAfter(borrows, op.Place)) {
			op = bl.slot(op, e.Span())
		}
		ops[i] = op
	}
	// Pass 2: the borrow forms, whole place and all.
	for i, e := range es {
		if late[i] {
			ops[i] = bl.operand(e)
		}
	}
	return ops
}

// fieldBorrow reports whether a written field is a borrow form formed in
// pass 2: &p or mut p, mut xs[a..b] and &xs[a..b] included. &C of a const
// and &name of an extern var (a *T value) are not borrows, as for a call's
// arguments.
func (bl *builder) fieldBorrow(e ast.Expr) bool {
	u, ok := unparen(e).(*ast.UnaryExpr)
	if !ok || (u.Op != ast.TokAmp && u.Op != ast.TokMut) {
		return false
	}
	return bl.in.Use(u.X.ID()).Kind != UseConst && bl.tab.Kind(bl.typeOf(u)) != types.KRawPtr
}
