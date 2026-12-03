// verdict: reject E0505
// Why: a read below a local must not lose the local's own field: the twin of fieldbehind-level-boxbody with the two nodes' a swapped.
// What: mh.a holds the loan on y, the boxed node's a the loan on x; the body reads b.Ref().a.
// How: b.Ref() holds mh's whole loan and its deep twin: the read is mh's field a and what lies behind mh, and both keep the loan on y, which ends first.
linear struct H {
    a: &i32
    nx: ?Box[H]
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
        bx := Box[H].New(al, H(a: &x, nx: none)).Must()
        mh := H(a: &y, nx: some(bx))
        rm := &mh
        n := &rm.nx
        match n {
            some(b) { keep = b.Ref().a } // <- E0505
            none {}
        }
        Drop(mh, al)
    }
    Use(keep)
}
