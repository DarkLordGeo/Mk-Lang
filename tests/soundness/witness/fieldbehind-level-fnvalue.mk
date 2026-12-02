// verdict: reject E0505
// Why: a fn value's result holds its argument's loans and may point below the argument's referent, at a value of the referent's own type.
// What: Via reads t.a through f(q), f is Next, and Next returns h.nx: the H g that mh.nx points at, whose a holds the loan on y.
// How: f(q) holds q's loan of the referent; H reaches itself through nx, so the result also holds q's inner loan and t.a is read below mh as well as at mh.a: keep holds what lies behind mh, the loan on g among it, and g ends first. Read only as mh's field a it was the loan on x, and keep reads y's dead slot.
Next(h: &H): ?&H {
    return h.nx
}

Via(q: &H, f: fn(&H): ?&H, d: &i32): &i32 {
    return match f(q) {
        some(t) { t.a }
        none { d }
    }
}

F(q: &H, d: &i32): &i32 {
    return Via(q, Next, d)
}

struct H {
    a: &i32
    nx: ?&H
}

Body() {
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
