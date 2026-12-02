// verdict: reject E0505
// Why: a spawned module-private function's inferred store applies to its spawn's arguments.
// What: Tw stores v into *out; Tg spawns it with p and &short, so *p would refer to short after Tg returns.
// How: the generator's Tg form with a block-local loan.
Tw(out: mut &i64, v: &i64) {
    *out = v
}

Tg(io: Io, p: mut &i64): i64 {
    short: i64 = 22
    scope s := io.Scope() {
        s.go Tw(p, &short) // <- E0505
    }
    return short
}

Run(io: Io): i64 {
    x: i64 = 3
    var q := &x
    n := Tg(io, mut q)
    return *q + n
}
