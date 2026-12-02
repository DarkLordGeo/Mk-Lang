// verdict: reject E0501
// rule: R5
// note: a guard cannot write what its arm's bindings reach: n points into .A, which ToB replaces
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
    var e := E.A(n: x)
    r := mut e
    match r {
        .A(n) if ToB(r) { return *n } // <- E0501
        .A(n) { return *n }
        .B(s) { return s.Len() }
        .C(n) { return *n }
    }
}
