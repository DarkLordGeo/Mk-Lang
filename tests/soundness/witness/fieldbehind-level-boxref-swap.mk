// verdict: reject E0505
// Why: a read below the referent must not lose the referent's own field: the twin of fieldbehind-level-boxref with the two nodes' a swapped.
// What: mh.a holds the loan on y, the boxed node's a the loan on x; ReadDeep reads t.a of bx.Ref().
// How: the result is read below mh as well as at mh.a, and both reads keep the top node's loan on y, which ends first.
linear struct H {
    a: &i32
    nx: ?Box[H]
}

ReadDeep(q: &H, d: &i32): &i32 {
    n := &q.nx
    return match n {
        some(bx) {
            t := bx.Ref()
            t.a
        }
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

Body(al: &Alloc): OutOfMemory!void {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        bx := Box[H].New(al, H(a: &x, nx: none)).Must()
        mh := H(a: &y, nx: some(bx))
        keep = ReadDeep(&mh, &x) // <- E0505
        Drop(mh, al)
    }
    Use(keep)
}
