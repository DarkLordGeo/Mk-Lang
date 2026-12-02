// verdict: reject E0501
// rule: R5
// note: match &e binds n through a shared loan of e, which the guard's mut e conflicts with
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
    match &e {
        .A(n) if ToB(mut e) { return *n } // <- E0501
        .A(n) { return *n }
        .B(s) { return s.Len() }
        .C(n) { return *n }
    }
}
