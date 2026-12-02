// verdict: reject E0608
// Why: a struct field of a fn type given a module-private function is a conversion, which must keep the function's inferred flows.
// What: Ph.g's type declares no store, but Pv stores v into *dst, so keep would hold z past its block.
// How: the field value is a conversion judged against Pv's inferred flows.
struct Ph {
    g: fn(dst: mut &i64, v: &i64)
}

Pv(dst: mut &i64, v: &i64) {
    *dst = v
}

Pc(c: bool, r: &i64): i64 {
    var keep: &i64 = r
    h := Ph(g: Pv) // <- E0608
    if c {
        z: i64 = 7
        h.g(mut keep, &z)
    }
    return *keep
}
