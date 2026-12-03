// verdict: reject E0505
// Why: a fn-typed field is opaque to the self-reach walk; a fn value hands back what its code makes, and the walk cannot see it.
// What: Next returns h.f(h); f is Same, so t is mh itself, and mh.b holds the loan on y, which ends first.
// How: H holds a fn type, so it counts as reaching itself: t holds mh's whole loan and its deep twin, and t.a reads what lies behind mh, y's loan among it. The program is sound, and the rejection is the precision the opaque rule costs.
export struct H {
    export a: &i32
    export b: &i32
    export f: fn(&H): &H
}

Same(h: &H): &H {
    return h
}

export Next(h: &H): &H {
    return h.f(h)
}

Body() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        mh := H(a: &x, b: &y, f: Same)
        t := Next(&mh)
        keep = t.a // <- E0505
    }
    Use(keep)
}
