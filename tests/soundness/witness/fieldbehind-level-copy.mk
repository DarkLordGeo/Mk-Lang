// verdict: reject E0505
// Why: a copy of a reference parameter's referent holds what the referent's references point at, so a value read through one of them is below the referent.
// What: ReadDeep's c := *q copies mh; h.nx's payload t is the reference to g, so t.a is g.a, the loan on y.
// How: c holds q's inner loan, and t with it, so the inner loan t.a reads stays untagged and the result is B(1, *). Tagged with t.a's path it was B(1, [0]), mh's field a, the loan on x, and keep reads y's dead slot.
struct H {
    a: &i32
    nx: ?&H
}

ReadDeep(q: &?H, d: &i32): &i32 {
    c := *q
    return match c {
        some(h) {
            match h.nx {
                some(t) { t.a }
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
        g := H(a: &y, nx: none)
        mh: ?H = some(H(a: &x, nx: some(&g)))
        keep = ReadDeep(&mh, &x) // <- E0505
    }
    Use(keep)
}
