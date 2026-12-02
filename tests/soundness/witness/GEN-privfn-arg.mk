// verdict: reject E0608
// Why: a module-private function's flows are inferred, so a fn type that names it must declare at least those flows, or a call through the value loses them.
// What: Pv stores v into *dst; Pa's parameter type declares no store, so keep would hold z past its block.
// How: the argument is a conversion judged against Pv's inferred flows, the generator's Pf form with the clause left out.
Pv(dst: mut &i64, v: &i64) {
    *dst = v
}

Pa(g: fn(dst: mut &i64, v: &i64), dst: mut &i64, v: &i64) {
    g(dst, v)
}

Pf(c: bool, r: &i64): i64 {
    var keep: &i64 = r
    if c {
        z: i64 = 7
        Pa(Pv, mut keep, &z) // <- E0608
    }
    return *keep
}
