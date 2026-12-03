// verdict: reject E0505
// Why: a private walker's result may point two levels below its argument's referent.
// What: Down returns the H two nx steps below h, g2, whose a holds the loan on y2; Body reads t.a of t := Down(&mh).
// How: t holds what Down's summary gives, mh's loan and what lies behind it, each with its deep twin, so t.a reads what lies behind mh and g whole, g2's loan among it. Narrowed to a field a it was the loan on x, and keep reads y2's dead slot.
struct H {
    a: &i32
    nx: ?&H
}

Down(h: &H): &H {
    return match h.nx {
        some(t) {
            match t.nx {
                some(u) { u }
                none { t }
            }
        }
        none { h }
    }
}

Body() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y2: i32 = 3
        g2 := H(a: &y2, nx: none)
        g := H(a: &x, nx: some(&g2))
        mh := H(a: &x, nx: some(&g))
        t := Down(&mh)
        keep = t.a // <- E0505
    }
    Use(keep)
}
