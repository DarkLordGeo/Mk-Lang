// verdict: reject E0505
// note: Mid forwards ReadR's two-step origin B(1, [1, 0]) (q.w.r, w an inline W) on its own parameter. Its result must stay B(1, [1, 0]); indexing q's per-field nodes with W's field 0 named q.a instead, so Caller's keep held the loan on x while it points at y. Accepted, keep reads y's dead slot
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
        h := H(a: &x, w: W(r: &y))
        keep = Mid(&h) // <- E0505
    }
    Use(keep)
}
