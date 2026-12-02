// verdict: reject E0505
// note: ReadR returns h.w.r, a two-step path origin B(1, [0, 0]) whose second step is a field of the inline W, not a step behind a reference. The result is the loan on y that h.w holds, never what y itself holds (the loan on x). Accepted, keep reads y's dead slot
struct T {
    p: &i32
}

struct W {
    r: &T
}

struct H {
    w: W
}

ReadR(h: &H): &T {
    return h.w.r
}

Caller() {
    x: i32 = 1
    t0 := T(p: &x)
    var keep := &t0
    if Cond() {
        y := T(p: &x)
        h := H(w: W(r: &y))
        keep = ReadR(&h) // <- E0505
    }
    Use(keep)
}
