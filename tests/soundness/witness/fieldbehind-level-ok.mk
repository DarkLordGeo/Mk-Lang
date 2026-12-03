// verdict: ok
// Why: a read through a reference parameter's own reference is a field of its referent, whatever else the body reads below the referent.
// What: ReadA uses t.a, t the reference q.nx holds, then returns q.a; ReadPayload does the same in a some(h) arm of a match on its &?H parameter. Both results are mh's field a, the loan on x alone, so y and g may end first.
// How: q, and h, hold the loan of q's referent, p#1, so the inner loan q.a reads is tagged B(1, [0]); t holds q's inner loan, and t.a's untagged inner loan joins no result. Read untagged too, q.a is B(1, *), which holds the loan on g, and both are refused with E0505.
struct H {
    a: &i32
    nx: ?&H
}

ReadA(q: &H): &i32 {
    n := &q.nx
    v := *n
    match v {
        some(t) { Use(t.a) }
        none {}
    }
    return q.a
}

ReadPayload(q: &?H, d: &i32): &i32 {
    return match q {
        some(h) {
            n := &h.nx
            v := *n
            match v {
                some(t) { Use(t.a) }
                none {}
            }
            h.a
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
        mh := H(a: &x, nx: some(&g))
        keep = ReadA(&mh)
    }
    Use(keep)
}

Payload() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        g := H(a: &y, nx: none)
        mh: ?H = some(H(a: &x, nx: some(&g)))
        keep = ReadPayload(&mh, &x)
    }
    Use(keep)
}
