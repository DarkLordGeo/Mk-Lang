// verdict: reject E0502
// Why: a read below the referent must not lose the referent's own field: the twin of fieldbehind-level-mutation with the two nodes' a swapped.
// What: mh.a holds the loan on y, g.a the loan on x; keep := Via(&mh, Next) and then y = 3.
// How: keep holds mh's field a and what lies behind mh, both with the loan on y, so the write of y under keep is E0502.
struct H {
    a: &i32
    nx: ?&H
}

Next(h: &H): &H {
    return match h.nx {
        some(t) { t }
        none { h }
    }
}

Via(q: &H, f: fn(&H): &H): &i32 {
    r := f(q)
    return r.a
}

Body() {
    x: i32 = 1
    var y: i32 = 2
    g := H(a: &x, nx: none)
    mh := H(a: &y, nx: some(&g))
    keep := Via(&mh, Next)
    y = 3 // <- E0502
    Use(keep)
}
