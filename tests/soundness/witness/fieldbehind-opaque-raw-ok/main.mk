// verdict: ok
// Why: a raw pointer passed beside the reference, not held in its referent, leaves the referent's type seen through.
// What: Next returns h itself; the pointer it is given and mh.b both hold y's address, and y ends first. This package's pkg.mk lists `.` in unsafe_modules.
// How: H holds no raw pointer and reaches no H, so t.a is mh's field a: keep holds the loan on x alone.
import std.raw

export struct H {
    export a: &i32
    export b: &i32
}

export Next(h: &H, p: ?*i32): &H from h {
    _ = p
    return h
}

export Main(sys: &System) {
    _ = sys
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        mh := H(a: &x, b: &y)
        t := Next(&mh, some(raw.Of(&y)))
        keep = t.a
    }
    Use(keep)
}