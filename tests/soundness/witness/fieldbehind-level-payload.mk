// verdict: reject E0505
// Why: a value read through a reference into memory below the payload of a &?H parameter's referent is not a field of that payload.
// What: ReadDeep's t, in a some(h) arm of a match on q, is the reference h.nx holds, to g, read through n := &h.nx and v := *n, so t.a is g.a, the loan on y.
// How: t holds q's inner loan, below the referent, so the inner loan t.a reads stays untagged and the result is B(1, *). Tagged with t.a's path, as the type test through ?T allows (H is ?H's payload), it was B(1, [0]), mh's field a, the loan on x, and keep reads y's dead slot.
struct H {
    a: &i32
    nx: ?&H
}

ReadDeep(q: &?H, d: &i32): &i32 {
    return match q {
        some(h) {
            n := &h.nx
            v := *n
            match v {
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
