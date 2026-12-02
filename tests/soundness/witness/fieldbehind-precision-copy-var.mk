// verdict: reject E0505
// Why: a sound program the level rule rejects: a var copied from the referent on both paths is read whole.
// What: best is *q on both paths; F reads rb.a through rb := &best: the result is mh.a, the loan on x.
// How: best holds q's inner loan untagged, so rb.a is B(1, *): keep holds g's loan too, and g ends first. Precision only, as fieldbehind-precision-copy.
F(q: &H, d: &i32): &i32 {
    var best := *q
    if Cond() {
        best = *q
    }
    rb := &best
    return rb.a
}

struct H {
    a: &i32
    nx: ?&H
}

Param() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        g := H(a: &y, nx: none)
        mh := H(a: &x, nx: some(&g))
        keep = F(&mh, &x) // <- E0505
    }
    Use(keep)
}
