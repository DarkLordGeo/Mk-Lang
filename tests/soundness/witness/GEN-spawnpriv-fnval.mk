// verdict: reject E0505
// Why: a spawn through a local fn value bound to a module-private function applies the function's inferred store.
// What: f names Tw, which stores v into *out, so *p would refer to short after Tg returns.
// How: the generator's Tg form through an exact local.
Tw(out: mut &i64, v: &i64) {
    *out = v
}

Tg(io: Io, p: mut &i64): i64 {
    short: i64 = 22
    f := Tw
    scope s := io.Scope() {
        s.go f(p, &short) // <- E0505
    }
    return short
}

Run(io: Io): i64 {
    x: i64 = 3
    var q := &x
    n := Tg(io, mut q)
    return *q + n
}
