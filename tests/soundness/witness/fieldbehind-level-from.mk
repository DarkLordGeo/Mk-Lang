// verdict: reject E0505
// Why: an exported function's automatic `from h` covers what lies behind h, so its result may point below h's referent.
// What: F reads r.a of r := Next(q); Next returns the H h.nx points at, g, whose a holds the loan on y.
// How: Next(q) holds q's loan of the referent and, H reaching itself, q's inner loan: r.a is read below mh as well as at mh.a, so keep holds g's loan. Read only as mh's field a it was the loan on x, and keep reads y's dead slot.
export Next(h: &H): &H {
    return match h.nx {
        some(t) { t }
        none { h }
    }
}

F(q: &H, d: &i32): &i32 {
    r := Next(q)
    return r.a
}

export struct H {
    export a: &i32
    export nx: ?&H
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
