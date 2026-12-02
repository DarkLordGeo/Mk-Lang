// verdict: reject E0505
// note: Mid passes &q.w, a reference into its parameter's inline W, to ReadR, whose result is B(1, [0]) of W (w.r). Read at H's level the path named q.a, so Mid's result left out the loan h.w holds (the loan on y). Accepted, keep reads y's dead slot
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

ReadR(w: &W): &T {
    return w.r
}

Mid(q: &H): &T {
    return ReadR(&q.w)
}

Caller() {
    x := T(v: 1)
    var keep := &x
    if Cond() {
        y := T(v: 2)
        h := H(a: &x, w: W(r: &y))
        keep = Mid(&h) // <- E0505
    }
    Use(keep)
}
