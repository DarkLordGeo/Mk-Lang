// verdict: reject E0505
// Why: a private helper's result is a call's value: it may point below its argument's referent.
// What: Next wraps bx.Ref() of q.nx's box; ReadDeep reads t.a of Next(q), the boxed H whose a holds the loan on y.
// How: Next(q) holds q's loan of the referent and, H reaching itself, q's inner loan: t.a is read below mh as well as at mh.a, so keep holds y's loan. Read only as mh's field a it was the loan on x.
linear struct H {
    a: &i32
    nx: ?Box[H]
}

Next(q: &H): ?&H {
    n := &q.nx
    return match n {
        some(bx) { some(bx.Ref()) }
        none { none }
    }
}

ReadDeep(q: &H, d: &i32): &i32 {
    return match Next(q) {
        some(t) { t.a }
        none { d }
    }
}

Drop(h: H, al: &Alloc) {
    H(nx, ..) := h
    match nx {
        some(bx) { Drop(bx.Take(al), al) }
        none {}
    }
}

Body(al: &Alloc) {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        bx := Box[H].New(al, H(a: &y, nx: none)).Must()
        mh := H(a: &x, nx: some(bx))
        keep = ReadDeep(&mh, &x) // <- E0505
        Drop(mh, al)
    }
    Use(keep)
}
