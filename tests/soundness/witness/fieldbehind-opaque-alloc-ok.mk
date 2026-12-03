// verdict: ok
// Why: a type with no allocator and no path to itself keeps the narrowed read of a call's result.
// What: Next returns h itself; mh.b holds the loan on y, which ends first.
// How: H reaches no H, so t.a is mh's field a: keep holds the loan on x alone.
export struct H {
    export a: &i32
    export b: &i32
    export n: i64
}

export Next(h: &H): &H {
    return h
}

Body() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        mh := H(a: &x, b: &y, n: 0)
        t := Next(&mh)
        keep = t.a
    }
    Use(keep)
}
