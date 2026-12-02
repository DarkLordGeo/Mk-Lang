// verdict: ok
// Why: a Box of a type that reaches nothing keeps the narrowed read.
// What: Next returns h itself; mh.nx points at a Box[i32], mh.b holds the loan on y, which ends first.
// How: H reaches no H through ?&Box[i32], so t.a is mh's field a: keep holds the loan on x alone, and bx is freed while keep is live.
export struct H {
    export a: &i32
    export b: &i32
    export nx: ?&Box[i32]
}

export Next(h: &H): &H {
    return h
}

Body(al: &Alloc) {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        bx := Box[i32].New(al, 3).Must()
        mh := H(a: &x, b: &y, nx: some(&bx))
        t := Next(&mh)
        keep = t.a
        bx.Free(al)
    }
    Use(keep)
}
