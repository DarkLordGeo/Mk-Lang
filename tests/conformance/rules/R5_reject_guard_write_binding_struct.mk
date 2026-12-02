// verdict: reject E0501
// rule: R5
// note: the field shorthand a binds a reference into *r, which the guard writes
struct S {
    a: int
    b: int
}

Reset(s: mut S): bool {
    *s = S(a: 0, b: 0)
    return false
}

Hole(x: int): int {
    var s := S(a: x, b: 2)
    r := mut s
    match r {
        S(a, b: 2) if Reset(r) { return *a } // <- E0501
        S(a, b: _) { return *a }
    }
}
