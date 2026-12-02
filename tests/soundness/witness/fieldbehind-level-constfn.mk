// verdict: reject E0505
// Why: a const fn literal's result holds its argument's loans and may point below the argument's referent, at a value of the referent's own type.
// What: Via reads r.a through f(q); the literal F passes returns the H that h.nx points at, the H g whose a holds the loan on y.
// How: f(q) holds q's loan of the referent; H reaches itself through nx, so r also holds q's inner loan and r.a is read below mh as well as at mh.a: keep holds what lies behind mh, the loan on g among it, and g ends first. Read only as mh's field a it was the loan on x, and keep reads y's dead slot.
Via(q: &H, const f: fn(&H): &H): &i32 {
    r := f(q)
    return r.a
}

F(q: &H, d: &i32): &i32 {
    return Via(q, fn(h: &H): &H {
        return match h.nx {
            some(t) { t }
            none { h }
        }
    })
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
