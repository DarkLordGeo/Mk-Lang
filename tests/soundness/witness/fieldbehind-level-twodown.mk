// verdict: reject E0505
// Why: a result read behind a reference parameter's referent may come from two levels below it.
// What: Next2 returns the H two nx steps below its argument, g2, whose a holds the loan on y2; Body reads its a.
// How: Next2's result is B(1, [nx]) or behind it; at the call each share is read as a call's value, so g's loan comes with its deep twin and t.a reads what lies behind g, g2's loan among it. Narrowed to g's field a it was the loan on x, and keep reads y2's dead slot.
struct H {
    a: &i32
    nx: ?&H
}

Next2(h: &H): ?&H {
    return match h.nx {
        some(t) { t.nx }
        none { none }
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
        match Next2(&mh) {
            some(t) { keep = t.a } // <- E0505
            none {}
        }
    }
    Use(keep)
}
