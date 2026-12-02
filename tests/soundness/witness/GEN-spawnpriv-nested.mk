// verdict: reject E0505
// Why: a spawned module-private function whose store is inferred through a call of another one keeps that store.
// What: Th forwards to Tw, which stores v into *out, so *p would refer to short after Tg returns.
// How: the generator's Tg form spawning the forwarder.
Tw(out: mut &i64, v: &i64) {
    *out = v
}

Th(out: mut &i64, v: &i64) {
    Tw(out, v)
}

Tg(io: Io, p: mut &i64): i64 {
    short: i64 = 22
    scope s := io.Scope() {
        s.go Th(p, &short) // <- E0505
    }
    return short
}

Run(io: Io): i64 {
    x: i64 = 3
    var q := &x
    n := Tg(io, mut q)
    return *q + n
}
