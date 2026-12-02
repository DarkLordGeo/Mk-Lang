// Why: a match on one E!T is split at its discriminant into ok arms on the
// payload and err arms on the error, which is only right for arms that take
// it apart; an arm binding the whole value needs the E!T itself. And a match
// through a reference reads a referent that a guard may write, so a split
// taken before the guard ran no longer holds after it.
//
// What: unionSplits, which says whether matchStmt may split a match on an
// E!T by its arms' patterns; referentScrutinee, which says whether a match
// reads its scrutinees through references; guarded, which says whether an
// arm has a guard.
//
// How: each reads only the arms' top-level patterns and guards or the
// scrutinees' binding modes; matchStmt and decisionTree act on the answers.

package lower

import "mk/internal/ast"

// unionSplits reports whether no arm binds the whole scrutinee: no top-level
// pattern, nor an alternative of one, is a binding. A match whose arms are
// ok, err and _ splits at the discriminant; one with an arm x { } lowers
// over the whole E!T, which test and bindPat take apart where ok and err
// appear.
func (bl *builder) unionSplits(arms []*ast.Arm) bool {
	for _, a := range arms {
		pats := []ast.Pattern{a.Pat}
		if alt, ok := a.Pat.(*ast.AltPattern); ok {
			pats = alt.Alts
		}
		for _, q := range pats {
			if q != nil && bl.in.Pattern(q.ID()).Kind == PBind {
				return false
			}
		}
	}
	return true
}

// referentScrutinee reports whether a scrutinee is matched through a
// reference (match &e, match mut e, or a reference-typed e), whose referent
// a guard can write; match e tests a copy made when the match begins.
func referentScrutinee(modes []BindMode) bool {
	for _, m := range modes {
		if m != ByValue {
			return true
		}
	}
	return false
}

// guarded reports whether an arm has a guard. matchStmt does not split a
// match on an E!T through a reference with one: a guard that writes the
// referent may change its discriminant, which the split tested once, so the
// arms match the E!T itself and each tests the discriminant again.
func guarded(arms []*ast.Arm) bool {
	for _, a := range arms {
		if a.Guard != nil {
			return true
		}
	}
	return false
}
