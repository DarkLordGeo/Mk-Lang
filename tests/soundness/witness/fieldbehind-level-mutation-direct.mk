// verdict: reject E0502
// Why: the control of fieldbehind-level-mutation: a shared reference read directly from g.a is a loan on y.
// What: keep := g.a, then y = 3 while keep is live.
// How: g.a is a direct read of a split local's field: keep holds the loan on y, and the write is E0502 with no call in between.
struct H {
    a: &i32
    nx: ?&H
}

Body() {
    x: i32 = 1
    var y: i32 = 2
    g := H(a: &y, nx: none)
    mh := H(a: &x, nx: some(&g))
    Use(&mh)
    keep := g.a
    y = 3 // <- E0502
    Use(keep)
}
