// verdict: reject E0505
// Why: a call's result holding a local's whole loan may point below that local, at a node of its type.
// What: rm := &mh, and b.Ref() is the H in the box mh.nx holds, whose a holds the loan on y; the body reads its a with no callee of its own.
// How: b.Ref() holds mh's whole loan; H reaches itself through ?Box[H], so the result also holds that loan's deep twin, which is never narrowed: .a reads what lies behind mh, y's loan among it. Narrowed to mh's field a it was the loan on x, and keep reads y's dead slot.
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
        bx := Box[H].New(al, H(a: &y, nx: none)).Must()
        mh := H(a: &x, nx: some(bx))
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
