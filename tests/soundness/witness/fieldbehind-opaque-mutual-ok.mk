// verdict: ok
// Why: a type that reaches another type, but never itself, keeps the narrowed read.
// What: H reaches G, and G holds only a &i32; Next returns h itself and mh.b holds the loan on y, which ends first.
// How: H reaches no H, so t.a is mh's field a: keep holds the loan on x alone.
export struct H {
    export a: &i32
    export b: &i32
    export g: ?&G
}

export struct G {
    export v: &i32
}

export Next(h: &H): &H {
    return h
}

Body() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        mid := G(v: &y)
        mh := H(a: &x, b: &y, g: some(&mid))
        t := Next(&mh)
        keep = t.a
    }
    Use(keep)
}
