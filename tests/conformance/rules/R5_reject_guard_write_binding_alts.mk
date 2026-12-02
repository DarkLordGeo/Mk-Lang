// verdict: reject E0501
// rule: R5
// note: either alternative binds n into *r, which the guard writes
enum E {
    A(n: int)
    B(s: str)
    C(n: int)
}

ToB(e: mut E): bool {
    *e = E.B(s: "hello")
    return false
}

ToA(e: mut E): bool {
    *e = E.A(n: 4096)
    return true
}

Hole(x: int): int {
    var e := E.C(n: x)
    r := mut e
    match r {
        .A(n) | .C(n) if ToB(r) { return *n } // <- E0501
        .A(n) | .C(n) { return *n }
        .B(s) { return s.Len() }
    }
}
