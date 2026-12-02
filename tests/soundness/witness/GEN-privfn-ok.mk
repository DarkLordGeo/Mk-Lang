// verdict: ok
// Why: the generator's accepted half of the module-private fn value forms must stay accepted: each value carries the function's inferred flows.
// What: an exact local, a typed local and an argument whose fn types declare the store, and a result whose fn type names its source, each given a reference that outlives keep.
// How: Pv stores v into *dst and Ps returns b; every fn type declares that, so nothing is lost.
Pv(dst: mut &i64, v: &i64) {
    *dst = v
}

Ps(a: &i64, b: &i64): &i64 {
    _ = *a
    return b
}

Pa(g: fn(dst: mut &i64, v: &i64 into dst), dst: mut &i64, v: &i64 into dst) {
    g(dst, v)
}

Pf(c: bool, r: &i64, s: &i64): i64 {
    var keep: &i64 = r
    e := Pv
    f: fn(dst: mut &i64, v: &i64 into dst) = Pv
    g: fn(a: &i64, b: &i64): &i64 from b = Ps
    if c {
        z: i64 = 7
        e(mut keep, s)
        f(mut keep, s)
        Pa(Pv, mut keep, s)
        keep = g(&z, s)
    }
    return *keep
}
