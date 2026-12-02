// verdict: reject E0501
// rule: R5
// note: s points into .B, which ToA replaces with an int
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

Hole(): int {
    var e := E.B(s: "hello")
    r := mut e
    match r {
        .B(s) if ToA(r) { return s.Len() } // <- E0501
        .A(n) { return *n }
        .B(s) { return s.Len() }
        .C(n) { return *n }
    }
}
