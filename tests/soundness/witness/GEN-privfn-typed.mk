// verdict: reject E0608
// Why: binding a module-private function to a local of a fn type is a conversion, which must keep the function's inferred flows.
// What: f's type declares no store, but Pv stores v into *dst; a call through fs[0], a copy of f, would let keep hold z past its block.
// How: the typed binding is judged against Pv's inferred flows; the copy is called by its type alone.
Pv(dst: mut &i64, v: &i64) {
    *dst = v
}

Pf(c: bool, r: &i64): i64 {
    var keep: &i64 = r
    f: fn(dst: mut &i64, v: &i64) = Pv // <- E0608
    fs := [f]
    if c {
        z: i64 = 7
        fs[0](mut keep, &z)
    }
    return *keep
}
