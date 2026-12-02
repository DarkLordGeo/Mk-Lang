// Why: the E0802 pass is a path-sensitive dataflow over error-union
// bindings and the references to them; its verdicts must not depend on how
// the fixpoint is reached, and the hand-written cases cover few shapes.
// What: genUnionBody, a seeded generator of bodies over error-union user
// locals (assignments, reads, shared and mut borrows, reborrows, reads
// through references, call hand-offs, narrowed copies, scope ends inside
// branches and loops), and TestUnionGenVerdicts, which pins the verdicts
// of 600 of them by digest.
// How: a structured generator over the kit builder: diamonds and loops
// nest to a bounded depth; every local is initialized at the entry and its
// scope ends at the exit. The digest is over each body's sorted
// "code@span" list, so it changes only when a verdict does.

package borrow

import (
	"crypto/sha256"
	"encoding/hex"
	"math/rand/v2"
	"strings"
	"testing"

	"mk/internal/diag"
	"mk/internal/mir"
	"mk/internal/types"
)

// ugen is the state of one generated body.
type ugen struct {
	k      *kit
	m      *mb
	r      *rand.Rand
	u, ru  types.TypeID
	unions []mir.LocalID
	refs   []mir.LocalID
	// narrowed are the narrowed copies made so far, each with its source.
	narrowed [][2]mir.LocalID
	depth    int
	stmts    int
}

// genUnionBody builds one body of F(a: Bad!i32, k: bool, p: &Bad!i32) from
// seed: nUnions user locals, nRefs reference temporaries, about stmts
// statements, branches and loops nested to depth.
func genUnionBody(k *kit, seed uint64, nUnions, nRefs, stmts, depth int) *mb {
	g := newUgen(k, seed, nUnions, nRefs, stmts, depth)
	g.seq(0)
	return g.finish()
}

// newUgen declares the locals of a generated body and initializes them.
func newUgen(k *kit, seed uint64, nUnions, nRefs, stmts, depth int) *ugen {
	u := k.tab.ErrorUnion(k.errorItem("Bad"), types.I32)
	ru := k.tab.Ref(u)
	m := k.body(k.sig("F", []types.Param{k.param("a", u), k.param("k", types.Bool), k.param("p", ru)}, types.Void, types.EmptyErrors))
	g := &ugen{k: k, m: m, r: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)), u: u, ru: ru, depth: depth, stmts: stmts}
	for i := range nUnions {
		g.unions = append(g.unions, m.user("c"+string(rune('a'+i%26))+itoa(i), u, true))
	}
	for range nRefs {
		g.refs = append(g.refs, m.temp(ru))
	}
	for _, c := range g.unions {
		m.set(c, use(cp(m.local(1))))
	}
	for i, r := range g.refs {
		if i%2 == 0 {
			m.set(r, use(cp(m.local(3))))
		} else {
			m.set(r, ref(m.local(g.unions[i%len(g.unions)])))
		}
	}
	return g
}

// finish ends every scope and returns.
func (g *ugen) finish() *mb {
	m := g.m
	m.end(g.refs...)
	for i := len(g.narrowed) - 1; i >= 0; i-- {
		m.end(g.narrowed[i][1])
	}
	m.end(g.unions...)
	m.ret(mir.ExitNormal)
	return m
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for ; i > 0; i /= 10 {
		b = append([]byte{byte('0' + i%10)}, b...)
	}
	return string(b)
}

func (g *ugen) pick(ls []mir.LocalID) mir.LocalID { return ls[g.r.IntN(len(ls))] }

// seq emits statements and nested constructs until the budget runs out.
func (g *ugen) seq(d int) {
	n := 1 + g.r.IntN(6)
	for i := 0; i < n && g.stmts > 0; i++ {
		g.stmts--
		switch x := g.r.IntN(20); {
		case x < 2 && d < g.depth:
			g.diamond(d)
		case x < 4 && d < g.depth:
			g.loop(d)
		default:
			g.stmt(x)
		}
	}
}

func (g *ugen) diamond(d int) {
	m := g.m
	yes, no, join := m.block(), m.block(), m.block()
	m.branch(cp(m.local(2)), yes, no)
	m.at(yes)
	g.seq(d + 1)
	m.jump(join)
	m.at(no)
	if g.r.IntN(3) > 0 {
		g.seq(d + 1)
	}
	m.jump(join)
	m.at(join)
}

func (g *ugen) loop(d int) {
	m := g.m
	head, body, exit := m.block(), m.block(), m.block()
	m.jump(head)
	m.at(head)
	m.branch(cp(m.local(2)), body, exit)
	m.at(body)
	g.seq(d + 1)
	m.jump(head)
	m.at(exit)
}

// stmt emits one straight-line shape, chosen by x.
func (g *ugen) stmt(x int) {
	m := g.m
	c := g.pick(g.unions)
	r := g.pick(g.refs)
	switch x % 14 {
	case 4: // assigned from the parameter
		m.set(c, use(cp(m.local(1))))
	case 5: // assigned from another binding, which reads it
		m.set(c, use(cp(m.local(g.pick(g.unions)))))
	case 6, 7: // read
		t := m.temp(g.u)
		m.set(t, use(cp(m.local(c))))
		m.end(t)
	case 8: // a shared borrow kept in a reference
		m.set(r, ref(m.local(c)))
	case 9: // a reborrow of the whole referent, or a copy of the reference
		if g.r.IntN(2) == 0 {
			m.set(r, ref(m.pl(g.pick(g.refs), deref(g.u))))
		} else {
			m.set(r, use(cp(m.local(g.pick(g.refs)))))
		}
	case 10: // a read through a reference
		t := m.temp(g.u)
		m.set(t, use(cp(m.pl(r, deref(g.u)))))
		m.end(t)
	case 11: // a call that takes the reference
		m.callv("Use", []types.TypeID{g.u}, argCopy(m.local(r)))
	case 12: // a mut borrow
		mr := m.temp(g.k.tab.Mut(g.u))
		m.set(mr, mutRef(m.local(c)))
		m.end(mr)
	case 13: // a narrowed copy, read or not, then written back
		n := m.user("n"+itoa(len(g.narrowed)), g.u, true)
		m.set(n, mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastNarrow, A: cp(m.local(c)), Type: g.u})
		g.narrowed = append(g.narrowed, [2]mir.LocalID{c, n})
		if g.r.IntN(2) == 0 {
			t := m.temp(g.u)
			m.set(t, use(cp(m.local(n))))
			m.end(t)
		}
		if g.r.IntN(2) == 0 {
			m.set(c, mir.Rvalue{Kind: mir.RvCast, Cast: mir.CastNarrow, A: cp(m.local(n)), Type: g.u})
		}
	default: // the scope of a binding ends, and it is bound again
		m.end(c)
		m.set(c, use(cp(m.local(1))))
	}
}

// genUnionSeeds are the generated bodies the verdict pins run over.
func genUnionSeeds(t testing.TB, n int, each func(seed uint64, k *kit, m *mb)) {
	for seed := range uint64(n) {
		k := newKit(t)
		m := genUnionBody(k, seed, 1+int(seed%5), 1+int(seed%3), 10+int(seed%40), 1+int(seed%4))
		if err := m.b.Validate(k.mirEnv(m.sig)); err != nil {
			t.Fatalf("seed %d: Validate: %v\n%s", seed, err, m.print())
		}
		each(seed, k, m)
	}
}

// TestUnionGenVerdicts pins the diagnostics of 600 generated bodies: the
// digest of every body's sorted code@span list, and the count of E0802s.
func TestUnionGenVerdicts(t *testing.T) {
	t.Parallel()
	h := sha256.New()
	e0802, bodies := 0, 0
	genUnionSeeds(t, 600, func(seed uint64, k *kit, m *mb) {
		r := Check(m.b, k.env(m.sig))
		bodies++
		h.Write([]byte(itoa(int(seed)) + ":" + strings.Join(got(r), ",") + "\n"))
		for _, d := range r.Diags {
			if d.Code == diag.E0802 {
				e0802++
			}
		}
	})
	sum := hex.EncodeToString(h.Sum(nil))
	t.Logf("%d bodies, %d E0802, digest %s", bodies, e0802, sum)
	if e0802 < 300 {
		t.Fatalf("only %d E0802 over %d bodies", e0802, bodies)
	}
	const want = "a9198ddf1eda92e8cd565c08f70216a66ab8bdf34b2cc665ca210521b9de5215"
	if sum != want {
		t.Fatalf("verdict digest %s, want %s", sum, want)
	}
}
