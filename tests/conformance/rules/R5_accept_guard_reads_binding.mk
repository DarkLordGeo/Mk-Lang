// verdict: ok
// rule: R5
// note: a guard may read its arm's bindings; an arm that binds nothing may write the referent, and by value the arm binds into the match's own copy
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

Reads(e: mut E): int {
    match e {
        .A(n) if *n > 2 { return *n }
        .B(s) if s.Len() > 2 { return s.Len() }
        _ { return 0 }
    }
}

NoBinding(x: int): int {
    var e := E.A(n: x)
    r := mut e
    match r {
        .A(n: 2) if ToB(r) { return 100 }
        .A(n) { return *n }
        .B(s) { return s.Len() }
        .C(n) { return *n }
    }
}

ByValue(x: int): int {
    var e := E.A(n: x)
    match e {
        .A(n) if ToB(mut e) { return n }
        .A(n) { return n }
        .B(s) { return s.Len() }
        .C(n) { return n }
    }
}
