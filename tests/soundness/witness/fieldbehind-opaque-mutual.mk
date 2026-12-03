// verdict: reject E0505
// Why: two types that reach each other reach themselves: H -> ?&G -> ?&H.
// What: Next returns the H that h.g's G points at, low, whose a holds the loan on y; Body reads t.a.
// How: H reaches itself through G, so t holds mh's whole loan and its deep twin, and t.a reads what lies behind mh, mid's loan among it. Read as mh's field a it was the loan on x, and keep reads y's dead slot.
export struct H {
    export a: &i32
    export g: ?&G
}

export struct G {
    export h: ?&H
}

export Next(h: &H): &H {
    return match h.g {
        some(g) {
            match g.h {
                some(t) { t }
                none { h }
            }
        }
        none { h }
    }
}

Body() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        low := H(a: &y, g: none)
        mid := G(h: some(&low))
        mh := H(a: &x, g: some(&mid))
        t := Next(&mh)
        keep = t.a // <- E0505
    }
    Use(keep)
}
