// verdict: reject E0505
// Why: a value read below a reference parameter's referent and stored through another parameter is not a field of the referent.
// What: Steal stores t.a, t the reference h.nx holds, to g, read through n := &h.nx and v := *n, into *out: the loan on y lands in keep.
// How: t holds q's inner loan, below the referent, so the inner loan t.a reads stays untagged and the store is B(1, *) into out. Tagged with t.a's path it was B(1, [0]), mh's field a, the loan on x, and keep reads y's dead slot.
struct H {
    a: &i32
    nx: ?&H
}

Steal(q: &?H, out: mut &i32) {
    match q {
        some(h) {
            n := &h.nx
            v := *n
            match v {
                some(t) { *out = t.a }
                none {}
            }
        }
        none {}
    }
}

Param() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        g := H(a: &y, nx: none)
        mh: ?H = some(H(a: &x, nx: some(&g)))
        Steal(&mh, mut keep) // <- E0505
    }
    Use(keep)
}
