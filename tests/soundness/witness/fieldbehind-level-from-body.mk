// verdict: reject E0505
// Why: a call's result holding a local's whole loan may point below that local, at a node of its type.
// What: t := Next(&mh) is g, whose a holds the loan on y; the body reads t.a.
// How: t holds mh's whole loan and, H reaching itself, its deep twin, which is never narrowed: t.a reads what lies behind mh, g's loan among it. Narrowed to mh's field a it was the loan on x, and keep reads y's dead slot.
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

Body() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        g := H(a: &y, nx: none)
        mh := H(a: &x, nx: some(&g))
        t := Next(&mh)
        keep = t.a // <- E0505
    }
    Use(keep)
}
