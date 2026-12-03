// verdict: reject E0505
// Why: what a call stores holds its argument's loans and may be a value below the argument's referent.
// What: Store puts h.nx, the H g that mh.nx points at, into o under `h into out`; Body reads t.a of o's payload, g.a, the loan on y.
// How: o takes mh's whole loan and, H reaching itself, its deep twin, so t.a reads what lies behind mh, g's loan among it. Read as mh's field a it was the loan on x, and keep reads y's dead slot.
export struct H {
    export a: &i32
    export nx: ?&H
}

export Store(h: &H into out, out: mut ?&H) {
    *out = h.nx
}

Body() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        g := H(a: &y, nx: none)
        mh := H(a: &x, nx: some(&g))
        var o: ?&H = none
        Store(&mh, mut o)
        match o {
            some(t) { keep = t.a } // <- E0505
            none {}
        }
    }
    Use(keep)
}
