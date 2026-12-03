// verdict: reject E0505
// Why: a read below the referent must not lose the referent's own field: the twin of fieldbehind-level-from with the two nodes' a swapped.
// What: mh.a holds the loan on y, g.a the loan on x; F reads r.a of an exported Next's result.
// How: the result is read below mh as well as at mh.a, and both reads keep the top node's loan on y, which ends first.
export Next(h: &H): &H {
    return match h.nx {
        some(t) { t }
        none { h }
    }
}

F(q: &H, d: &i32): &i32 {
    r := Next(q)
    return r.a
}

export struct H {
    export a: &i32
    export nx: ?&H
}

Param() {
    x: i32 = 1
    var keep := &x
    if Cond() {
        y: i32 = 2
        g := H(a: &x, nx: none)
        mh := H(a: &y, nx: some(&g))
        keep = F(&mh, &x) // <- E0505
    }
    Use(keep)
}
