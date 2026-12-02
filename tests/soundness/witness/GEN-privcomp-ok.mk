// verdict: ok
// Why: the generator's accepted half of the composite forms must stay accepted: an array, an optional and a struct field whose fn types declare the store keep it.
// What: each composite holds Pv under a fn type with `v into dst`, and is called with a reference that outlives keep.
// How: every conversion keeps Pv's inferred flow, so nothing is lost.
struct Ph {
    g: fn(dst: mut &i64, v: &i64 into dst)
}

Pv(dst: mut &i64, v: &i64) {
    *dst = v
}

Pc(c: bool, r: &i64, s: &i64): i64 {
    var keep: &i64 = r
    fs: [2]fn(dst: mut &i64, v: &i64 into dst) = [Pv, Pv]
    o: ?fn(dst: mut &i64, v: &i64 into dst) = some(Pv)
    h := Ph(g: Pv)
    if c {
        fs[1](mut keep, s)
        if g := o {
            g(mut keep, s)
        }
        h.g(mut keep, s)
    }
    return *keep
}
