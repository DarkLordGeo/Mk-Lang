// verdict: reject E0608
// Why: some(..) of a module-private function converts it to the optional's payload type, which must keep the function's inferred flows.
// What: the payload type declares no store, but Pv stores v into *dst, so keep would hold z past its block.
// How: the payload is a conversion judged against Pv's inferred flows.
Pv(dst: mut &i64, v: &i64) {
    *dst = v
}

Pc(c: bool, r: &i64): i64 {
    var keep: &i64 = r
    o: ?fn(dst: mut &i64, v: &i64) = some(Pv) // <- E0608
    if c {
        z: i64 = 7
        if g := o {
            g(mut keep, &z)
        }
    }
    return *keep
}
