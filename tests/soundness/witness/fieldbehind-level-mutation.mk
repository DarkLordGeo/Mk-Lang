// verdict: reject E0502
// Why: a field read below the referent but taken as the referent's own field also hides a mutation under a live shared reference.
// What: keep := Via(&mh, Next) is g.a, a shared reference to y; y = 3 writes y while keep is live.
// How: f(q) holds q's loan of the referent and, H reaching itself, q's inner loan, so keep holds what lies behind mh, g's loan among it, and through g the loan on y: the write is E0502. Read only as mh's field a it was the loan on x, and y was written under keep.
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
    g := H(a: &y, nx: none)
    mh := H(a: &x, nx: some(&g))
    keep := Via(&mh, Next)
    y = 3 // <- E0502
    Use(keep)
}
