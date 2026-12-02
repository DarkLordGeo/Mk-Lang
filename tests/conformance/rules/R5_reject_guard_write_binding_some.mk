// verdict: reject E0501
// rule: R5
// note: n points into the some payload, which the guard empties
ToNone(o: mut ?int): bool {
    *o = none
    return false
}

Hole(x: int): int {
    var o: ?int = some(x)
    r := mut o
    match r {
        some(n) if ToNone(r) { return *n } // <- E0501
        some(n) { return *n }
        none { return 0 }
    }
}
