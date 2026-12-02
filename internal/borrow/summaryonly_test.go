// Why: the SCC fixpoint runs InferSummary, which records no diagnostics;
// its summary must be exactly the one the verifying Check(InferBoundary)
// infers, or the settled summaries and the verification disagree.
// What: TestSummaryOnlyEqualsVerify over a pick, a field store and a pick
// that leaves an error-union binding unread, and over generated union
// bodies.
// How: runs both on each body and compares Boundary (Equal) and
// HasLocalEscape; the summary-only run must report nothing, and the
// boundary rows are produced by the report pass, so they are non-empty
// where the body returns or stores a parameter's loan.

package borrow

import (
	"testing"

	"mk/internal/diag"
	"mk/internal/mir"
	"mk/internal/types"
)

func TestSummaryOnlyEqualsVerify(t *testing.T) {
	t.Parallel()
	type built struct {
		m     *mb
		rows  bool // the boundary has a return or write row
		codes []diag.Code
	}
	pick := func(k *kit, unread bool) built {
		ri := refI32(k)
		u := k.tab.ErrorUnion(k.errorItem("Bad"), types.I32)
		s := k.fn("Pick", []types.Param{k.param("a", ri), k.param("b", ri), k.param("first", types.Bool), k.param("e", u)}, ri, types.EmptyErrors)
		m := k.body(s)
		var codes []diag.Code
		if unread {
			c := m.user("c", u, true)
			m.set(c, use(cp(m.local(4))))
			m.end(c)
			codes = []diag.Code{diag.E0802}
		}
		tArm, fArm := m.block(), m.block()
		m.branch(cp(m.local(3)), tArm, fArm)
		m.at(tArm)
		m.set(0, use(cp(m.local(1))))
		m.ret(mir.ExitNormal)
		m.at(fArm)
		m.set(0, use(cp(m.local(2))))
		m.ret(mir.ExitNormal)
		return built{m, true, codes}
	}
	for _, tc := range []struct {
		name  string
		build func(k *kit) built
	}{
		{"pick", func(k *kit) built { return pick(k, false) }},
		{"pick with an unread union", func(k *kit) built { return pick(k, true) }},
		{"field store", func(k *kit) built {
			ri := refI32(k)
			mri := k.tab.Mut(ri)
			k.structItem(k.main, "Slot", 0, false, false, field("r", mri))
			slotT := k.named("Slot")
			s := k.fn("Set", []types.Param{k.param("s", k.tab.Mut(slotT)), k.param("v", ri)}, types.Void, types.EmptyErrors)
			m := k.body(s)
			m.assign(m.pl(1, deref(slotT), fld(0, mri), deref(ri)), use(cp(m.local(2))))
			m.ret(mir.ExitNormal)
			return built{m, true, nil}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := newKit(t)
			b := tc.build(k)
			b.m.validate(t)
			compareSummaryOnly(t, k, b.m, b.rows)
			env := k.env(b.m.sig)
			env.InferBoundary = true
			r := Check(b.m.b, env)
			var codes []diag.Code
			for _, d := range r.Diags {
				codes = append(codes, d.Code)
			}
			if len(codes) != len(b.codes) || (len(codes) > 0 && codes[0] != b.codes[0]) {
				t.Fatalf("verify diagnostics %v, want %v", got(r), b.codes)
			}
		})
	}
	genUnionSeeds(t, 200, func(_ uint64, k *kit, m *mb) { compareSummaryOnly(t, k, m, false) })
}

// compareSummaryOnly runs InferSummary and Check(InferBoundary) on m and
// fails unless their summaries agree and the summary-only run is silent.
func compareSummaryOnly(t *testing.T, k *kit, m *mb, rows bool) {
	t.Helper()
	sum := InferSummary(m.b, k.env(m.sig))
	env := k.env(m.sig)
	env.InferBoundary = true
	ver := Check(m.b, env)
	if len(sum.Diags) != 0 {
		t.Fatalf("summary-only run reported %v", got(sum))
	}
	if sum.Boundary == nil || ver.Boundary == nil || !sum.Boundary.Equal(ver.Boundary) || sum.HasLocalEscape != ver.HasLocalEscape {
		t.Fatalf("summary-only %+v (escape %v), verify %+v (escape %v)", sum.Boundary, sum.HasLocalEscape, ver.Boundary, ver.HasLocalEscape)
	}
	if has := len(sum.Boundary.Returns)+len(sum.Boundary.Writes) > 0; has != rows {
		t.Fatalf("boundary rows %v, want %v: %+v", has, rows, sum.Boundary)
	}
}
