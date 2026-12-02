// verdict: reject E0608
// Why: a fn type's from clause must name every source of the module-private function it is given.
// What: Ps returns b, but f's type says its result is from a, so a call through fs[0], a copy of f, would let keep hold z past its block.
// How: the typed binding is judged against Ps's inferred result sources; the copy is called by its type alone.
Ps(a: &i64, b: &i64): &i64 {
    _ = *a
    return b
}

Pf(c: bool, r: &i64): i64 {
    var keep: &i64 = r
    f: fn(a: &i64, b: &i64): &i64 from a = Ps // <- E0608
    fs := [f]
    if c {
        z: i64 = 7
        keep = fs[0](r, &z)
    }
    return *keep
}
