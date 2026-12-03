// verdict: reject E0505
// Why: a value read through a reference into memory below a reference parameter's referent is not a field of that referent, even when its type is the referent's own.
// What: ReadDeep's t is the reference mh.nx holds, to g, read out of q's referent through n := &q.nx and v := *n, so t.a is g.a, the loan on y.
// How: t holds q's inner loan, which stands for every value below *q, so the inner loan t.a reads stays untagged and ReadDeep's result is B(1, *): all mh points at, the loan on g with it. Tagged with t.a's path, as the type test alone allows (t's referent is H, q's referent too), it was B(1, [0]), mh's field a, the loan on x, and keep reads y's dead slot.
struct H {
    a: &i32
    nx: ?&H
}

ReadDeep(q: &H, d: &i32): &i32 {
    n := &q.nx
    v := *n
    return match v {
        some(t) { t.a }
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
