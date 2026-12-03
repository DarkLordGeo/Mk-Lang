// verdict: reject E0505
// Why: an allocator is opaque to the self-reach walk: its memory may hold a value of any type.
// What: Next puts a new H in h.al's arena, built from h.b, and returns it; Body reads t.a, the loan on y.
// How: t holds mh's whole loan, its deep twin, and the arena's loan: t.a reads what lies behind mh and the arena's memory, y's loan among them. Read as mh's field a it was the loan on x.
export struct H {
    export a: &i32
    export b: &i32
    export al: &Arena
}

export Next(h: &H): &H {
    t := h.al.Put(H(a: h.b, b: h.b, al: h.al)) else {
        return h
    }
    return &*t
}

Body(ar: &Arena) {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        mh := H(a: &x, b: &y, al: ar)
        t := Next(&mh)
        keep = t.a // <- E0505
    }
    Use(keep)
}
