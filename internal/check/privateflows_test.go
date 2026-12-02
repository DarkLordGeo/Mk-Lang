// Why: pins stage-5 private flow eligibility: omitted clauses on private
// functions become Pending (or trivial empty) without E0601, while exported,
// foreign, interface, impl, literal, and indirect fn boundaries keep explicit
// E0601 enforcement.
//
// What: TestPrivateFlowPendingAndBoundaries.
//
// How: checks small single-module worlds through Signatures and verifies
// IsFlowPending and diagnostics for each boundary category.

package check

import (
	"testing"

	"mk/internal/diag"
	"mk/internal/types"
)

func TestPrivateFlowPendingAndBoundaries(t *testing.T) {
	t.Parallel()
	w := newWorld(t, true)
	src := `
Pick(a: &i32, b: &i32, first: bool): &i32 {
	if first {
		return a
	}
	return b
}

export ExportedPick(a: &i32, b: &i32, first: bool): &i32 {
	if first {
		return a
	}
	return b
}

AddScalar(x: int, y: int): int {
	return x + y
}

PrivateWithClause(a: &i32, b: &i32): &i32 from a {
	return a
}

extern ExtPick(a: &i32, b: &i32): &i32

interface I {
	Pick(&self, a: &i32, b: &i32): &i32
}

IndirectAlias(f: fn(a: &i32, b: &i32): &i32): int {
	return 0
}
`
	b := w.add("m", opt{}, src)
	pickID := b.item("Pick")
	expPickID := b.item("ExportedPick")
	addScalarID := b.item("AddScalar")
	withClauseID := b.item("PrivateWithClause")
	extPickID := b.item("ExtPick")

	pick := w.items.Get(pickID)
	addScalar := w.items.Get(addScalarID)

	if !b.m.IsFlowPending(pickID) {
		t.Fatalf("Pick should be Pending (Exported=%v, Kind=%v)", pick.Exported, pick.Kind)
	}
	if b.m.IsFlowPending(expPickID) {
		t.Fatal("ExportedPick must not be Pending")
	}
	if b.m.IsFlowPending(addScalarID) {
		t.Fatal("AddScalar should use fast-path empty summary, not Pending")
	}
	fd := addScalar.Decl.(*types.FuncDecl)
	if fd.Sig.Boundary == nil || !fd.Sig.Boundary.Equal(&types.BoundarySummary{NumParams: 2}) {
		t.Fatalf("AddScalar Boundary = %+v, want empty NumParams=2", fd.Sig.Boundary)
	}
	if b.m.IsFlowPending(withClauseID) {
		t.Fatal("PrivateWithClause wrote explicit from clause and must not be Pending")
	}
	if b.m.IsFlowPending(extPickID) {
		t.Fatal("extern ExtPick must not be Pending")
	}

	e0601Count := 0
	for _, d := range b.m.Diags {
		if d.Code == diag.E0601 {
			e0601Count++
		}
	}
	if e0601Count != 4 {
		t.Fatalf("got %d E0601 diagnostics (want ExportedPick, ExtPick, I.Pick, IndirectAlias = 4):\n%s", e0601Count, dump(w, b.m.Diags))
	}
}
