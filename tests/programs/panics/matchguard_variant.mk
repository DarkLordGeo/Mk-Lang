// Why: a guard that replaces the variant a match reads through a reference,
// where no later arm matches the new variant (an earlier arm did): the match
// panics "unreachable" at its last arm and never reads the old payload.
// What: Main matches a mut E whose first guarded arm turns .A into .B.
// How: Main returns the arm's int; .A(n) after the guard must not see .B.

enum E {
    A(n: int)
    B(s: str)
}

ToB(e: mut E): bool {
    *e = E.B(s: "hello")
    return false
}

Tail(x: int): int {
    var e := E.A(n: x)
    r := mut e
    match r {
        .B(s) { return s.Len() }
        .A(n: 2) if ToB(r) { return 100 }
        .A(n) { return *n }
    }
}

export Main(sys: &System): int {
    return Tail(sys.args.Len() + 1)
}
