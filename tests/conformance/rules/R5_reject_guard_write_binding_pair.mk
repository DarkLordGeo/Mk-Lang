// verdict: reject E0501
// rule: R5
// note: with two scrutinees, n points into *ra, which the guard writes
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

Bump(c: mut int): bool {
    *c += 1
    return false
}

Hole(x: int): int {
    var e := E.A(n: x)
    var k := 2
    ra := mut e
    rb := mut k
    match ra, rb {
        .A(n), 2 if ToB(ra) { return *n } // <- E0501
        .A(n), _ { return *n }
        .B(s), _ { return s.Len() }
        .C(n), _ { return *n }
    }
}
