// verdict: ok
// Why: a `*q into l` store's mark must judge q's referent, not q's own type: the referent []u8 holds no loan of its own, so the loans Push2 stores in out are shallow.
// What: Copy2 pushes a slice of d's bytes and then each slice of ys into out through Push2, whose clause is `*q into l`; Copy2's clauses name a, d and ys as sources and `*ys into a`, and the program is accepted.
// How: judged by q's own type (&[]u8, whose referent []u8 is a carrier), the loans Push2 stores in out are deep, so the next Push2(mut out, ...) walks through out's loan of d into d, a `mut Doc` whose names field can hold a loan, and finds a loan of ys stored there: E0604 at the second Push2, asking for `*ys into d`. Mutant M-F3-star-q-by-q makes that judgement. Without the names field Doc takes no store, and fld3/p-star-q.mk has no `mut` parameter for the walk to reach, so neither can tell the two marks apart.
struct Doc {
    bytes: [8]u8
    names: List[str]
}

Push2(l: mut List[[]u8], q: &[]u8) *q into l {
    l.Push(*q) else { return }
}

Copy2(a: &Arena, d: mut Doc into a, ys: &List[[]u8]): OutOfMemory!List[[]u8] from a, d, ys *ys into a {
    var out := List[[]u8].New(a)
    s := d.bytes[0..2]
    Push2(mut out, &s)
    for i in 0..ys.Len() {
        t := ys[i]
        Push2(mut out, &t)
    }
    return out
}

export Main(sys: &System) {
}
