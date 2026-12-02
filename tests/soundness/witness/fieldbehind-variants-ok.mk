// verdict: ok
// note: twin of fieldbehind-variants with the short-lived loan in h.a: what h.w holds is the loan on t0, so y may end first through the write path and through a forwarding Mid. Rejected, h.a's field set stood for h.w's or Mid's result named q.a
struct T {
    p: &i32
}

struct W {
    r: &T
}

struct H {
    a: &T
    w: W
}

struct Slot {
    r: &T
}

Put(dst: mut Slot, h: &H) {
    dst.r = h.w.r
}

PutW(dst: mut Slot, w: &W) {
    dst.r = w.r
}

ReadR(h: &H): &T {
    return h.w.r
}

Mid(q: &H): &T {
    return ReadR(q)
}

StoreDepth() {
    x: i32 = 1
    t0 := T(p: &x)
    var s := Slot(r: &t0)
    if Cond() {
        y := T(p: &x)
        h := H(a: &y, w: W(r: &t0))
        Put(mut s, &h)
    }
    Use(s.r)
}

StoreField() {
    x: i32 = 1
    t0 := T(p: &x)
    var s := Slot(r: &t0)
    if Cond() {
        y := T(p: &x)
        h := H(a: &y, w: W(r: &t0))
        PutW(mut s, &h.w)
    }
    Use(s.r)
}

Forward() {
    x: i32 = 1
    t0 := T(p: &x)
    var keep := &t0
    if Cond() {
        y := T(p: &x)
        h := H(a: &y, w: W(r: &t0))
        keep = Mid(&h)
    }
    Use(keep)
}
