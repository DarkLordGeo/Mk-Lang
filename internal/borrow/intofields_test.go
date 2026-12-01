// Why: public multi-destination and pathed `into` flows must isolate stores to
// the targeted parameter or field root in both callees and callers.
//
// What: MIR-level borrow tests for `into a, b`, 1- and 2-step pathed `into c.field`,
// pathed store flows `*q into c.field`, sibling carrier-field isolation on
// callers, and E0604 rejection on mismatched field writes.
//
// How: builds small struct hierarchies (`State`, `Ctx`, `Outer`) via newKit and
// runs borrow.Check on callee and caller bodies.

package borrow

import (
	"testing"

	"mk/internal/diag"
	"mk/internal/mir"
	"mk/internal/types"
)

func setupIntoFixtures(t *testing.T) (*kit, types.TypeID, types.TypeID, types.TypeID, types.TypeID) {
	t.Helper()
	k := newKit(t)
	ri := k.tab.Ref(types.I32)
	k.structItem(k.main, "State", 0, false, false, field("r", ri))
	state := k.named("State")
	k.structItem(k.main, "Ctx", 0, false, false, field("a", state), field("b", state))
	ctx := k.named("Ctx")
	k.structItem(k.main, "Outer", 0, false, false, field("c", ctx), field("d", state))
	outer := k.named("Outer")

	// types.ParamIndex is 1-based (0 == NoParam).
	mkState := k.fn("MakeState", []types.Param{k.param("r", ri)}, state, types.EmptyErrors)
	mkState.Flows.Sources = []types.Source{{Param: 1}}

	mkCtx := k.fn("MakeCtx", []types.Param{k.param("a", state), k.param("b", state)}, ctx, types.EmptyErrors)
	mkCtx.Flows.Fields = []types.FieldSources{
		{Field: 0, Sources: []types.Source{{Param: 1}}},
		{Field: 1, Sources: []types.Source{{Param: 2}}},
	}
	mkCtx.Flows.Sources = []types.Source{{Param: 1}, {Param: 2}}
	return k, ri, state, ctx, outer
}

func TestIntoFieldsMultiTargets(t *testing.T) {
	t.Parallel()
	k, ri, state, _, _ := setupIntoFixtures(t)
	mState := k.tab.Mut(state)

	// Callee declares `x: &i32 into a, b` (Params 2 and 3) and stores into `*a.r` and `*b.r`.
	px := k.param("x", ri)
	px.Into = types.NoParam
	px.IntoTargets = []types.IntoTarget{{Param: 2}, {Param: 3}}
	putBoth := k.fn("PutBoth", []types.Param{px, k.param("a", mState), k.param("b", mState)}, types.Void, types.EmptyErrors)

	m := k.body(putBoth)
	m.assign(m.pl(mir.LocalID(2), deref(state), fld(0, ri)), use(cp(m.local(mir.LocalID(1)))))
	m.assign(m.pl(mir.LocalID(3), deref(state), fld(0, ri)), use(cp(m.local(mir.LocalID(1)))))
	m.ret(mir.ExitNormal)
	m.expect(t, m.check(t))

	// Callee declaring only `x: &i32 into a` must reject writing into `*b.r` with E0604.
	pxOne := k.param("x", ri)
	pxOne.Into = 2
	putOne := k.fn("PutOne", []types.Param{pxOne, k.param("a", mState), k.param("b", mState)}, types.Void, types.EmptyErrors)
	m2 := k.body(putOne)
	m2.assign(m2.pl(mir.LocalID(2), deref(state), fld(0, ri)), use(cp(m2.local(mir.LocalID(1)))))
	badWrite := m2.assign(m2.pl(mir.LocalID(3), deref(state), fld(0, ri)), use(cp(m2.local(mir.LocalID(1)))))
	m2.ret(mir.ExitNormal)
	m2.expect(t, m2.check(t), diag.E0604, badWrite)

	// Caller passes `&short` to `PutBoth`, overwrites only `stA`, and reads `stB`:
	// `stB` must still hold `&short` and report E0505 on `&short` when `short` ends before Use(stB.r).
	callerSig := k.sig("CallerMulti", nil, types.Void, types.EmptyErrors)
	mc := k.body(callerSig)
	long := mc.user("long", types.I32, false)
	mc.set(long, use(imm(types.I32, 1)))
	longRef := mc.temp(ri)
	mc.set(longRef, ref(mc.local(long)))
	stA := mc.user("stA", state, true)
	stB := mc.user("stB", state, true)
	next := mc.block()
	mc.call(k.item("MakeState"), nil, []mir.Arg{argCopy(mc.local(longRef))}, mc.local(stA), next)
	mc.at(next)
	next2 := mc.block()
	mc.call(k.item("MakeState"), nil, []mir.Arg{argCopy(mc.local(longRef))}, mc.local(stB), next2)
	mc.at(next2)

	short := mc.user("short", types.I32, false)
	mc.set(short, use(imm(types.I32, 2)))
	shortRef := mc.temp(ri)
	loanSpan := mc.set(shortRef, ref(mc.local(short)))
	ma := mc.temp(mState)
	mbp := mc.temp(mState)
	mc.set(ma, mutRef(mc.local(stA)))
	mc.set(mbp, mutRef(mc.local(stB)))
	mc.callv("PutBoth", nil, argCopy(mc.local(shortRef)), argMove(mc.local(ma)), argMove(mc.local(mbp)))
	mc.end(mbp, ma)
	next3 := mc.block()
	mc.call(k.item("MakeState"), nil, []mir.Arg{argCopy(mc.local(longRef))}, mc.local(stA), next3)
	mc.at(next3)
	mc.end(shortRef, short)
	mc.useRef(mc.pl(stB, fld(0, ri)), ri)
	mc.ret(mir.ExitNormal)
	mc.expect(t, mc.check(t), diag.E0505, loanSpan)
}

func TestIntoFieldsPathedAndSiblingIsolation(t *testing.T) {
	t.Parallel()
	k, ri, state, ctx, outer := setupIntoFixtures(t)
	mCtx := k.tab.Mut(ctx)
	mOuter := k.tab.Mut(outer)
	rState := k.tab.Ref(state)

	pxA := k.param("x", ri)
	pxA.Into = types.NoParam
	pxA.IntoTargets = []types.IntoTarget{{
		Param: 2,
		Path:  []types.FieldStep{{Field: 0, Type: state}},
	}}
	putA := k.fn("PutA", []types.Param{pxA, k.param("c", mCtx)}, types.Void, types.EmptyErrors)

	pxAB := k.param("x", ri)
	pxAB.Into = types.NoParam
	pxAB.IntoTargets = []types.IntoTarget{
		{Param: 2, Path: []types.FieldStep{{Field: 0, Type: state}}},
		{Param: 2, Path: []types.FieldStep{{Field: 1, Type: state}}},
	}
	k.fn("PutAB", []types.Param{pxAB, k.param("c", mCtx)}, types.Void, types.EmptyErrors)

	t.Run("callee_accepts_declared_field", func(t *testing.T) {
		m := k.body(putA)
		m.assign(m.pl(mir.LocalID(2), deref(ctx), fld(0, state), fld(0, ri)), use(cp(m.local(mir.LocalID(1)))))
		m.ret(mir.ExitNormal)
		m.expect(t, m.check(t))
	})

	t.Run("callee_rejects_sibling_field", func(t *testing.T) {
		m := k.body(putA)
		bad := m.assign(m.pl(mir.LocalID(2), deref(ctx), fld(1, state), fld(0, ri)), use(cp(m.local(mir.LocalID(1)))))
		m.ret(mir.ExitNormal)
		m.expect(t, m.check(t), diag.E0604, bad)
	})

	t.Run("two_step_store_path", func(t *testing.T) {
		putNested := k.fn("PutNested", []types.Param{k.param("q", rState), k.param("o", mOuter)}, types.Void, types.EmptyErrors)
		putNested.Flows.Stores = []types.Store{{
			From: 1,
			Into: 2,
			IntoPath: []types.FieldStep{
				{Field: 0, Type: ctx},
				{Field: 1, Type: state},
			},
		}}

		ok := k.body(putNested)
		val := ok.temp(ri)
		ok.set(val, use(cp(ok.pl(mir.LocalID(1), deref(state), fld(0, ri)))))
		ok.assign(ok.pl(mir.LocalID(2), deref(outer), fld(0, ctx), fld(1, state), fld(0, ri)), use(cp(ok.local(val))))
		ok.end(val)
		ok.ret(mir.ExitNormal)
		ok.expect(t, ok.check(t))

		wrong := k.body(putNested)
		wVal := wrong.temp(ri)
		wrong.set(wVal, use(cp(wrong.pl(mir.LocalID(1), deref(state), fld(0, ri)))))
		bad := wrong.assign(wrong.pl(mir.LocalID(2), deref(outer), fld(0, ctx), fld(0, state), fld(0, ri)), use(cp(wrong.local(wVal))))
		wrong.end(wVal)
		wrong.ret(mir.ExitNormal)
		wrong.expect(t, wrong.check(t), diag.E0604, bad)
	})

	// Helper builds a caller that writes `&short` via `callee`, optionally
	// overwrites `c.a` with `&long`, ends `short`, and reads `readField`.
	runCaller := func(name, callee string, overwriteA bool, readField uint32) (*mb, *Result, mir.SpanID) {
		sig := k.sig(name, nil, types.Void, types.EmptyErrors)
		m := k.body(sig)
		long := m.user("long", types.I32, false)
		m.set(long, use(imm(types.I32, 1)))
		longRef := m.temp(ri)
		m.set(longRef, ref(m.local(long)))
		stA := m.temp(state)
		stB := m.temp(state)
		b1 := m.block()
		m.call(k.item("MakeState"), nil, []mir.Arg{argCopy(m.local(longRef))}, m.local(stA), b1)
		m.at(b1)
		b2 := m.block()
		m.call(k.item("MakeState"), nil, []mir.Arg{argCopy(m.local(longRef))}, m.local(stB), b2)
		m.at(b2)
		c := m.user("c", ctx, true)
		b3 := m.block()
		m.call(k.item("MakeCtx"), nil, []mir.Arg{argCopy(m.local(stA)), argCopy(m.local(stB))}, m.local(c), b3)
		m.at(b3)

		short := m.user("short", types.I32, false)
		m.set(short, use(imm(types.I32, 2)))
		shortRef := m.temp(ri)
		loanSpan := m.set(shortRef, ref(m.local(short)))
		mc := m.temp(mCtx)
		m.set(mc, mutRef(m.local(c)))
		m.callv(callee, nil, argCopy(m.local(shortRef)), argMove(m.local(mc)))
		m.end(mc)

		if overwriteA {
			freshA := m.temp(state)
			b4 := m.block()
			m.call(k.item("MakeState"), nil, []mir.Arg{argCopy(m.local(longRef))}, m.local(freshA), b4)
			m.at(b4)
			m.assign(m.pl(c, fld(0, state)), use(mv(m.local(freshA))))
			m.end(freshA)
		}
		m.end(shortRef, short)
		m.useRef(m.pl(c, fld(readField, state), fld(0, ri)), ri)
		m.ret(mir.ExitNormal)
		return m, m.check(t), loanSpan
	}

	t.Run("caller_target_a_cleared_by_overwrite_isolated_from_b", func(t *testing.T) {
		m, res, _ := runCaller("CallerClearedReadB", "PutA", true, 1)
		m.expect(t, res)
	})

	t.Run("caller_target_a_cleared_by_overwrite", func(t *testing.T) {
		m, res, _ := runCaller("CallerClearedReadA", "PutA", true, 0)
		m.expect(t, res)
	})

	t.Run("caller_multi_pathed_ab_still_taints_b_after_a_overwrite", func(t *testing.T) {
		m, res, loanSpan := runCaller("CallerMultiPathStillB", "PutAB", true, 1)
		m.expect(t, res, diag.E0505, loanSpan)
	})

	t.Run("caller_target_a_still_borrowed_without_overwrite", func(t *testing.T) {
		m, res, loanSpan := runCaller("CallerUnchanged", "PutA", false, 0)
		m.expect(t, res, diag.E0505, loanSpan)
	})
}
