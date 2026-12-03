// verdict: reject E0505
// Why: a value read through a Box below a reference parameter's referent is a node of the referent's type, not the referent.
// What: ReadDeep reads t.a through t := bx.Ref(), the H in the box mh.nx holds, whose a holds the loan on y.
// How: bx.Ref() holds q's loan of the referent; H reaches itself through ?Box[H], so the result also holds q's inner loan and t.a is read below mh as well as at mh.a: keep holds what lies behind mh, y's loan among it. Read only as mh's field a it was the loan on x, and keep reads y's dead slot.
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
        bx := Box[H].New(al, H(a: &y, nx: none)).Must()
        mh := H(a: &x, nx: some(bx))
        keep = ReadDeep(&mh, &x) // <- E0505
        Drop(mh, al)
    }
    Use(keep)
}
