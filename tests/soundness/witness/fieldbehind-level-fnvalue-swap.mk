// verdict: reject E0505
// Why: a read below the referent must not lose the referent's own field: the twin of fieldbehind-level-fnvalue with the two nodes' a swapped.
// What: mh.a holds the loan on y, g.a the loan on x; Via reads t.a through the fn value Next.
// How: the result is read below mh as well as at mh.a, and both reads keep the top node's loan on y, which ends first.
Next(h: &H): ?&H {
    return h.nx
}

Via(q: &H, f: fn(&H): ?&H, d: &i32): &i32 {
    return match f(q) {
        some(t) { t.a }
        none { d }
    }
}

F(q: &H, d: &i32): &i32 {
    return Via(q, Next, d)
}

struct H {
    a: &i32
    nx: ?&H
}

Param() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        g := H(a: &x, nx: none)
        mh := H(a: &y, nx: some(&g))
        keep = F(&mh, &x) // <- E0505
    }
    Use(keep)
}
