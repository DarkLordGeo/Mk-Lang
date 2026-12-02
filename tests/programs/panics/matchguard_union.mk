// Why: a guard that writes an err into the E!T a match reads through a
// reference, where only an earlier arm matches an err: the match panics
// "unreachable" at its last arm and never reads the error as a payload.
// What: Main matches a mut Bad!str whose guarded ok arm swaps in an err.
// How: Main returns the arm's length; ok(s) after the guard must not see
// the err.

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

Tail(x: int): int {
    var v: Bad!str = Get(x)
    pre := v else { "" }
    r := mut v
    res := match r {
        err(_) { 500 }
        ok(_) if Flip(r) { 100 }
        ok(s) { s.Len() }
    }
    post := v else { "" }
    return res + 0 * (pre.Len() + post.Len())
}

export Main(sys: &System): int {
    return Tail(sys.args.Len())
}
