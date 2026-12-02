// verdict: reject E0505
// Why: a raw pointer is opaque to the self-reach walk: it may point at a value of any type, its holder's own among them.
// What: Next returns &*p of the pointer h.p holds, g, whose a holds the loan on y; mh.b holds the same loan. This package's pkg.mk lists `.` in unsafe_modules.
// How: H reaches itself through ?*H, so t holds mh's whole loan and its deep twin, and t.a reads what lies behind mh, y's loan among it. With a raw pointer taken to reach nothing t.a was mh's field a, the loan on x, and keep reads y's dead slot.
import std.raw

export struct H {
    export a: &i32
    export b: &i32
    export p: ?*H
}

export Next(h: &H): &H {
    match h.p {
        some(p) {
            unsafe "witness: p is the address of g, alive while y is" {
                return &*p
            }
        }
        none {}
    }
    return h
}

export Main(sys: &System) {
    _ = sys
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        g := H(a: &y, b: &y, p: none)
        mh := H(a: &x, b: &y, p: some(raw.Of(&g)))
        t := Next(&mh)
        keep = t.a // <- E0505
    }
    Use(keep)
}