// verdict: reject E0505
// Why: a local copy of a value below a reference parameter's referent holds loans of that deeper value, so a read through a reference to the copy is below the referent too.
// What: ReadDeep's c := *t copies g, the H mh.nx refers to; rc := &c, and rc.a is g.a, the loan on y.
// How: c holds q's inner loan as one set, a copy of a value behind a reference being whole, so the inner loan rc.a reads behind the loan on c stays untagged and the result is B(1, *). Tagged with rc.a's path it was B(1, [0]), mh's field a, the loan on x, and keep reads y's dead slot.
struct H {
    a: &i32
    nx: ?&H
}

ReadDeep(q: &H, d: &i32): &i32 {
    n := &q.nx
    v := *n
    return match v {
        some(t) {
            c := *t
            rc := &c
            rc.a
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
        keep = ReadDeep(&mh, &x) // <- E0505
    }
    Use(keep)
}
