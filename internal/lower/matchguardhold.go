// Why: an arm with a guard binds its pattern twice: shared references for
// the guard, then the arm's own bindings once the guard passes, projected
// through the scrutinee again. A guard that wrote what those bindings reach
// (match mut e { .A(n) if ToB(e) { } }) would leave the arm reading a payload
// of the variant the guard replaced; the rule is that pattern bindings are
// borrowed immutably while the guard runs.
// What: holdGuardLoans.
// How: after the guard's condition is computed, each guard reference is
// copied once more, so its shared loan lives through the whole guard and the
// borrow checker rejects a write or a mut borrow of the bound places inside
// it. An arm without bindings holds nothing, nor does a by-value match: it
// binds into its own copy, which the guard cannot reach.

package lower

import (
	"mk/internal/mir"
	"mk/internal/source"
)

// holdGuardLoans reads each guard reference in temps at the end of the
// guard, in the order the pattern bound them; evalGuard passes those of the
// scrutinees matched through a reference.
func (bl *builder) holdGuardLoans(temps []mir.LocalID, at source.Span) {
	for _, g := range temps {
		k := bl.newTemp(bl.b.Locals[g].Type, at)
		bl.assign(bl.b.Place(k), use(mir.Copy(bl.b.Place(g))), at)
	}
}
