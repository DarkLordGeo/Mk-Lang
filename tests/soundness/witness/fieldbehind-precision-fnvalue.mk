// verdict: reject E0505
// Why: a sound program the call rule rejects: a fn value that returns its argument is read as one that may point below it.
// What: Same returns some(h); Via reads t.a of f(q), which is mh.a, the loan on x.
// How: f(q) holds q's loan of the referent and, H reaching itself, q's inner loan: t.a is B(1, *) as well as B(1, [a]), so keep holds g's loan, and g ends first. Precision only: a call's result is read whole for a type that reaches itself.
Same(h: &H): ?&H {
    return some(h)
}

Via(q: &H, f: fn(&H): ?&H, d: &i32): &i32 {
    return match f(q) {
        some(t) { t.a }
        none { d }
    }
}

F(q: &H, d: &i32): &i32 {
    return Via(q, Same, d)
}

struct H {
    a: &i32
    nx: ?&H
}

Param() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        g := H(a: &y, nx: none)
        mh := H(a: &x, nx: some(&g))
        keep = F(&mh, &x) // <- E0505
    }
    Use(keep)
}
