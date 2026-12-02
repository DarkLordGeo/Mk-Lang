// verdict: reject E0505
// Why: a result read below a reference parameter's referent is not the referent's field.
// What: ReadDeep returns t.a of t := Next(q), g's a, the loan on y.
// How: t holds q's loan of the referent and, H reaching itself, q's inner loan: ReadDeep's result is B(1, *) as well as B(1, [a]), and keep holds what lies behind mh, g's loan among it. Read only as mh's field a it was the loan on x.
export struct H {
    export a: &i32
    export nx: ?&H
}

export Next(h: &H): &H {
    return match h.nx {
        some(t) { t }
        none { h }
    }
}

ReadDeep(q: &H): &i32 {
    t := Next(q)
    return t.a
}

Param() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        g := H(a: &y, nx: none)
        mh := H(a: &x, nx: some(&g))
        keep = ReadDeep(&mh) // <- E0505
    }
    Use(keep)
}
