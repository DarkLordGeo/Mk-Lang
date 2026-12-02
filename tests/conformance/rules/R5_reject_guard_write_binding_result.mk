// verdict: reject E0501
// rule: R5
// note: s points into the ok payload of the E!T, which the guard swaps for an error
error Bad(code: int)

Get(n: int): Bad!str {
    if n < 0 {
        fail Bad(code: 4096)
    }
    return "hello"
}

Flip(r: mut (Bad!str)): bool {
    var w: Bad!str = Get(-1)
    k := w else { "" }
    Swap[Bad!str](r, mut w)
    j := w else { "" }
    return k.Len() + j.Len() > 100000
}

Hole(x: int): int {
    var v: Bad!str = Get(x)
    pre := v else { "" }
    r := mut v
    res := match r {
        ok(s) if Flip(r) { s.Len() } // <- E0501
        ok(s) { s.Len() }
        err(_) { 500 }
    }
    post := v else { "" }
    return res + 0 * (pre.Len() + post.Len())
}
