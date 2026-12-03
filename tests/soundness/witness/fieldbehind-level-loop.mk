// verdict: reject E0505
// Why: a value read below a reference parameter's referent and returned early from a loop is not a field of the referent.
// What: ReadDeep's loop returns t.a, t the reference h.nx holds, to g, read through n := &h.nx and v := *n: the loan on y.
// How: t holds q's inner loan, below the referent, so the inner loan t.a reads stays untagged and the result is B(1, *). Tagged with t.a's path it was B(1, [0]), mh's field a, the loan on x, and keep reads y's dead slot.
struct H {
    a: &i32
    nx: ?&H
}

ReadDeep(q: &?H, d: &i32): &i32 {
    var cur := d
    for _ in 0..2 {
        match q {
            some(h) {
                n := &h.nx
                v := *n
                match v {
                    some(t) { return t.a }
                    none {}
                }
            }
            none { return cur }
        }
    }
    return cur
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
