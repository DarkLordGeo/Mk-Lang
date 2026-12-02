// verdict: ok
// note: twin of fieldbehind-abstract-depth with the short-lived loan in h.a: Mid's result is B(1, [1, 0]), what h.w holds, the loan on x, so y may end first. Rejected, Mid's result would be widened to everything behind its parameter
struct T {
    v: i32
}

struct W {
    r: &T
}

struct H {
    a: &T
    w: W
}

ReadR(h: &H): &T {
    return h.w.r
}

Mid(q: &H): &T {
    return ReadR(q)
}

Caller() {
    x := T(v: 1)
    var keep := &x
    if Cond() {
        y := T(v: 2)
        h := H(a: &y, w: W(r: &x))
        keep = Mid(&h)
    }
    Use(keep)
}
