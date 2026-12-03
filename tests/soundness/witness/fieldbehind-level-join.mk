// verdict: reject E0505
// Why: a reference that points at a reference parameter's referent on one path and below it on another reads a field of either.
// What: ReadDeep's cur is q, or t, the reference mh.nx holds, to g, read through n := &q.nx and v := *n; cur.a is mh.a or g.a, the loan on x or on y.
// How: cur holds q's loan of the referent and q's inner loan, so cur.a holds the tagged B(1, [0]) from the first and the untagged inner loan from the second, and the result is B(1, *). Tagged on both paths it was B(1, [0]) alone, mh's field a, the loan on x, and keep reads y's dead slot.
struct H {
    a: &i32
    nx: ?&H
}

ReadDeep(q: &H): &i32 {
    var cur := q
    n := &q.nx
    v := *n
    match v {
        some(t) { cur = t }
        none {}
    }
    return cur.a
}

Param() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        g := H(a: &y, nx: none)
        mh := H(a: &x, nx: some(&g))
        keep = ReadDeep(&mh) // <- E0505
    }
    Use(keep)
}
