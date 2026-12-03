// verdict: reject E0505
// Why: a sound program the level rule rejects: a copy of the referent in an optional is read whole.
// What: F puts *q in o and reads h.a of the payload through ro := &o: the result is mh.a, the loan on x.
// How: o's payload holds q's inner loan untagged, so h.a is B(1, *): keep holds g's loan too, and g ends first. Precision only, as fieldbehind-precision-copy.
F(q: &H, d: &i32): &i32 {
    o: ?H = some(*q)
    ro := &o
    return match ro {
        some(h) { h.a }
        none { d }
    }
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
