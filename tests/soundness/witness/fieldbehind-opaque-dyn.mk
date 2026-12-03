// verdict: reject E0505
// Why: a view with no type argument is opaque to the self-reach walk: dyn.SharedRef holds the address of any T.
// What: Next returns r.Get[H]() of the SharedRef h.nx holds, g, whose a holds the loan on y; Body reads t.a.
// How: H reaches itself through the SharedRef, so t holds mh's whole loan and its deep twin, and t.a reads what lies behind mh, g's loan among it. With such a view taken to reach nothing t.a was mh's field a, the loan on x, and keep reads y's dead slot.
import std.dyn

export struct H {
    export a: &i32
    export nx: ?dyn.SharedRef
}

export Next(h: &H): &H {
    n := &h.nx
    return match n {
        some(r) { r.Get[H]() }
        none { h }
    }
}

Body() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        g := H(a: &y, nx: none)
        mh := H(a: &x, nx: some(dyn.SharedRef.Of(&g)))
        t := Next(&mh)
        keep = t.a // <- E0505
    }
    Use(keep)
}
