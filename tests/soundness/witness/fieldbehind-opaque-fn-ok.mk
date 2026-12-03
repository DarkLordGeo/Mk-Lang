// verdict: ok
// Why: a fn value passed beside the reference, not held in its referent, leaves the referent's type seen through.
// What: Next returns f(h) with f the Same parameter; mh.b holds the loan on y, which ends first.
// How: H holds no fn type and reaches no H, so t.a is mh's field a: keep holds the loan on x alone.
export struct H {
    export a: &i32
    export b: &i32
}

Same(h: &H): &H {
    return h
}

export Next(h: &H, f: fn(&H): &H): &H {
    return f(h)
}

Body() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        mh := H(a: &x, b: &y)
        t := Next(&mh, Same)
        keep = t.a
    }
    Use(keep)
}
