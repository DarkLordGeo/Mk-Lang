// Why: a guard that empties the ?int a match reads through a reference,
// where only an earlier arm matches none: the match panics "unreachable" at
// its last arm and never reads the old payload.
// What: Main matches a mut ?int whose first guarded arm sets it to none.
// How: Main returns the arm's int; some(n) after the guard must not see none.

ToNone(o: mut ?int): bool {
    *o = none
    return false
}

Tail(x: int): int {
    var o: ?int = some(x)
    r := mut o
    match r {
        none { return 500 }
        some(2) if ToNone(r) { return 100 }
        some(n) { return *n }
    }
}

export Main(sys: &System): int {
    return Tail(sys.args.Len() + 1)
}
