// verdict: reject E0505
// Why: a sound program the level rule rejects: a copy of the referent is read whole.
// What: F copies *q into c and reads rc.a through rc := &c: the result is mh.a, the loan on x.
// How: c holds q's inner loan untagged, as a copy of the referent at any level does, so rc.a is B(1, *): keep holds g's loan too, and g ends first. Precision only: memory.md lists the shape among the programs Mk rejects.
F(q: &H, d: &i32): &i32 {
    c := *q
    rc := &c
    return rc.a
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
