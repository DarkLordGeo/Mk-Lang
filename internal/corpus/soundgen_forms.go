// Why: module-private functions given as fn values, held in composites or
// spawned as tasks carry flows the checker infers, and a const may hold a
// dyn.SharedRef whose pointee type its key names; the other profiles never
// draw these forms, so no generated program shows a rule that guards them
// is needed.
//
// What: profile gen's shapes S90 to S93, dispatched by formShape, with
// formWeight: S90 (privFn), S91 (privComp), S92 (spawnPriv) and S93
// (constRef).
//
// How: S90 to S92 write a function of their own and a call to it from Run,
// as the hole strata of soundholes.go do. One time in holeOdds the function
// holds its hole, a block-local's loan stored through the form, which the
// tree rejects with E0505 inside it; otherwise the loan stored outlives the
// place it lands in. The forms whose unsound version is a rejection in the
// types group (E0608 for a conversion that loses a module-private
// function's flows, E1002 for a const SharedRef of an atomic) are drawn in
// their sound version only, since a types-group diagnostic is a generator
// defect to the run's classifier; their unsound versions are the GEN-
// witnesses of tests/soundness/witness/. Profile gen is full's shapes S01
// to S43 with these four; no other profile draws them, so every other
// profile keeps its text.

package corpus

import "fmt"

// formWeight is shape id's weight (id above S89) in profile p, from its
// base weight w: profile gen's only.
func formWeight(id int, p Profile, w int) int {
	if p != ProfileGen {
		return 0
	}
	return w
}

// formShape writes profile gen's shape id (S90 to S93) when it is ready.
// Each is written in Run only.
func (g *sgen) formShape(id int) bool {
	if g.cur != nil {
		return false
	}
	switch id {
	case sPrivFn:
		return g.privFn()
	case sPrivComp:
		return g.privComp()
	case sSpawnPriv:
		return g.spawnPriv()
	case sConstRef:
		return g.constRef()
	}
	return false
}

// formLoan is what a hole function of S90 or S91 stores through its form
// inside its block: its block-local z's loan (the hole, holeDraw), else its
// parameter r, with z read so it is used.
func (g *sgen) formLoan() (loan, after string) {
	if g.holeDraw() {
		return "&z", ""
	}
	return "r", "        _ = z\n"
}

// formFn writes hole function name(r: &i64): i64 around the lines pre
// (after keep is declared) and call (inside the block that declares z),
// and folds name(<ref>) in Run.
func (g *sgen) formFn(name, pre, call, after string) {
	g.use(itemYes)
	g.hgen = append(g.hgen, fmt.Sprintf("%s(r: &i64): i64 {\n    var keep: &i64 = r\n%s    if Yes() {\n        z: i64 = %s\n%s%s    }\n    return *keep\n}\n",
		name, pre, g.lit(), call, after))
	r, _ := g.ref()
	g.fold(name + "(" + r + ")")
}

// pvFn writes Pvn(dst: mut &i64, v: &i64), which stores v into *dst and
// declares no clause, so its flow `v into dst` is inferred.
func (g *sgen) pvFn() string {
	pv := g.holeName("Pv")
	g.hgen = append(g.hgen, fmt.Sprintf("%s(dst: mut &i64, v: &i64) {\n    *dst = v\n}\n", pv))
	return pv
}

// storeFnType is the fn type of a Pv function with its inferred flow
// declared.
const storeFnType = "fn(dst: mut &i64, v: &i64 into dst)"

// privFn is S90: Pfn(r: &i64): i64 stores a loan into its local keep
// through a module-private function given as a fn value, then returns
// *keep. The value is one of four, each one time in four: an exact local
// bound to Pvn (`f := Pvn`), a local typed with Pvn's flow declared, Pvn
// passed to Pan, whose parameter's fn type declares the flow, or Psn, which
// returns b, bound to a local whose fn type's result is from b and called
// with z's loan (the hole) or r as b. Run folds Pfn(<ref>).
func (g *sgen) privFn() bool {
	if g.holeFull("Pf") || !g.refable() {
		return false
	}
	name := g.holeName("Pf")
	loan, after := g.formLoan()
	var pre, call string
	switch g.rng.intn(4) {
	case 0:
		pre = fmt.Sprintf("    f := %s\n", g.pvFn())
		call = fmt.Sprintf("        f(mut keep, %s)\n", loan)
	case 1:
		pre = fmt.Sprintf("    f: %s = %s\n", storeFnType, g.pvFn())
		call = fmt.Sprintf("        f(mut keep, %s)\n", loan)
	case 2:
		pv, pa := g.pvFn(), g.holeName("Pa")
		g.hgen = append(g.hgen, fmt.Sprintf("%s(g: %s, dst: mut &i64, v: &i64 into dst) {\n    g(dst, v)\n}\n", pa, storeFnType))
		call = fmt.Sprintf("        %s(%s, mut keep, %s)\n", pa, pv, loan)
	default:
		ps := g.holeName("Ps")
		g.hgen = append(g.hgen, fmt.Sprintf("%s(a: &i64, b: &i64): &i64 {\n    _ = *a\n    return b\n}\n", ps))
		pre = fmt.Sprintf("    f: fn(a: &i64, b: &i64): &i64 from b = %s\n", ps)
		call = fmt.Sprintf("        keep = f(r, %s)\n", loan)
	}
	g.formFn(name, pre, call, after)
	return true
}

// privComp is S91: Pcn(r: &i64): i64 stores a loan into keep through a
// module-private function Pvn held in a composite whose fn type declares
// its flow: an array of two, an optional, or a field of a struct Phn of
// its own, one time in three each. Run folds Pcn(<ref>).
func (g *sgen) privComp() bool {
	if g.holeFull("Pc") || !g.refable() {
		return false
	}
	name := g.holeName("Pc")
	loan, after := g.formLoan()
	pv := g.pvFn()
	var pre, call string
	switch g.rng.intn(3) {
	case 0:
		pre = fmt.Sprintf("    fs: [2]%[1]s = [%[2]s, %[2]s]\n", storeFnType, pv)
		call = fmt.Sprintf("        fs[1](mut keep, %s)\n", loan)
	case 1:
		pre = fmt.Sprintf("    o: ?%s = some(%s)\n", storeFnType, pv)
		call = fmt.Sprintf("        if g := o {\n            g(mut keep, %s)\n        }\n", loan)
	default:
		ph := g.holeName("Ph")
		g.hgen = append(g.hgen, fmt.Sprintf("struct %s {\n    g: %s\n}\n", ph, storeFnType))
		pre = fmt.Sprintf("    h := %s(g: %s)\n", ph, pv)
		call = fmt.Sprintf("        h.g(mut keep, %s)\n", loan)
	}
	g.formFn(name, pre, call, after)
	return true
}

// spawnPriv is S92: Tgn(io: Io, p: mut &i64): i64 spawns, under a scope of
// its own, a module-private function that stores its second argument into
// *p: Twn by name, Twn through an exact local, or Thn, which forwards to
// Twn, one time in three each. The argument is the loan of Tgn's local
// short (the hole, E0505 at the spawn) or of a static. Run passes a
// reference var of its own (a new one when none is free), folds Tgn's
// result and then reads the var.
func (g *sgen) spawnPriv() bool {
	if g.holeFull("Tg") {
		return false
	}
	var cand []*sname
	for _, s := range g.pools[kRef] {
		if !s.fixed && !s.moved && !s.inQ {
			cand = append(cand, s)
		}
	}
	var q *sname
	if len(cand) > 0 {
		q = cand[g.rng.intn(len(cand))]
	} else {
		if !g.refable() {
			return false
		}
		e, _ := g.ref()
		q = g.declare(kRef, "r")
		g.linef("var %s := %s", q.name, e)
	}
	g.usesIO = true
	name, tw := g.holeName("Tg"), g.holeName("Tw")
	g.hgen = append(g.hgen, fmt.Sprintf("%s(out: mut &i64, v: &i64) {\n    *out = v\n}\n", tw))
	loan := "&short"
	if !g.holeDraw() {
		loan = "&" + g.static()
	}
	var pre, spawn string
	switch g.rng.intn(3) {
	case 0:
		spawn = fmt.Sprintf("        s.go %s(p, %s)\n", tw, loan)
	case 1:
		pre = fmt.Sprintf("    f := %s\n", tw)
		spawn = fmt.Sprintf("        s.go f(p, %s)\n", loan)
	default:
		th := g.holeName("Th")
		g.hgen = append(g.hgen, fmt.Sprintf("%s(out: mut &i64, v: &i64) {\n    %s(out, v)\n}\n", th, tw))
		spawn = fmt.Sprintf("        s.go %s(p, %s)\n", th, loan)
	}
	g.hgen = append(g.hgen, fmt.Sprintf("%s(io: Io, p: mut &i64): i64 {\n    short: i64 = %s\n%s    scope s := io.Scope() {\n%s    }\n    return short\n}\n",
		name, g.lit(), pre, spawn))
	q.used = true
	g.fold(fmt.Sprintf("%s(io, mut %s)", name, q.name))
	g.fold("*" + q.name)
	return true
}

// constRef is S93: a const dyn.SharedRef Rdn of a static's loan, and one
// time in two a const that copies it; Run reads the object back as an i64
// through the const, the copy or a local copy of either.
func (g *sgen) constRef() bool {
	g.sharedRef = true
	k := g.static()
	r := g.holeName("Rd")
	g.consts = append(g.consts, fmt.Sprintf("const %s: dyn.SharedRef = dyn.SharedRef.Of(&%s)", r, k))
	if g.chance(1, 2) {
		c := g.holeName("Rd")
		g.consts = append(g.consts, fmt.Sprintf("const %s: dyn.SharedRef = %s", c, r))
		r = c
	}
	if g.chance(1, 2) {
		d := g.fresh("d")
		g.linef("%s := %s", d, r)
		r = d
	}
	g.fold("*" + r + ".Get[i64]()")
	return true
}
