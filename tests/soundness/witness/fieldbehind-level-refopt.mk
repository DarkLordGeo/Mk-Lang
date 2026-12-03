// verdict: reject E0505
// Why: a value read through a reference to a ?H below a &?H parameter's referent is not a field of the referent's payload.
// What: ReadDeep's w is the reference h.nx holds, to g, a ?H; t, the payload of *w, is g's H, so t.a is the loan on y.
// How: w and t hold q's inner loan, below the referent, so the inner loan t.a reads stays untagged and the result is B(1, *). Tagged with t.a's path it was B(1, [0]), mh's field a, the loan on x, and keep reads y's dead slot.
struct H {
    a: &i32
    nx: ?&?H
}

ReadDeep(q: &?H, d: &i32): &i32 {
    return match q {
        some(h) {
            n := &h.nx
            v := *n
            match v {
                some(w) {
                    match w {
                        some(t) { t.a }
                        none { d }
                    }
                }
                none { d }
            }
        }
        none { d }
    }
}

Param() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        g: ?H = some(H(a: &y, nx: none))
        mh: ?H = some(H(a: &x, nx: some(&g)))
        keep = ReadDeep(&mh, &x) // <- E0505
    }
    Use(keep)
}
