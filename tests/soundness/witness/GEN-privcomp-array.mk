// verdict: reject E0608
// Why: an array of module-private functions converts each element to the element type, which must keep the functions' inferred flows.
// What: the element type declares no store, but Pv stores v into *dst, so keep would hold z past its block.
// How: each element is a conversion judged against Pv's inferred flows, the generator's Pc array form with the clause left out.
Pv(dst: mut &i64, v: &i64) {
    *dst = v
}

Pc(c: bool, r: &i64): i64 {
    var keep: &i64 = r
    fs: [2]fn(dst: mut &i64, v: &i64) = [Pv, Pv] // <- E0608
    if c {
        z: i64 = 7
        fs[1](mut keep, &z)
    }
    return *keep
}
