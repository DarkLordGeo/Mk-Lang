// verdict: reject E0501
// rule: R5
// note: through a mut parameter, n points into *e, which the guard writes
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

Hole(e: mut E): int {
    match e {
        .A(n) if ToB(e) { return *n } // <- E0501
        .A(n) { return *n }
        .B(s) { return s.Len() }
        .C(n) { return *n }
    }
}
