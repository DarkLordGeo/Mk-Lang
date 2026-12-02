// verdict: reject E0505
// note: B(i, path) read through a method receiver (h.w.Get()), an inferred write dst.r = h.w.r (B(2, [0, 0])) and a write from the borrowed field h.w (B(2, [0])): each result or stored value holds the loan on y that h.w holds. Accepted, s or keep reads y's dead slot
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

W.Get(&self): &T {
    return self.r
}

Put(dst: mut Slot, h: &H) {
    dst.r = h.w.r
}

PutW(dst: mut Slot, w: &W) {
    dst.r = w.r
}

Method() {
    x: i32 = 1
    t0 := T(p: &x)
    var keep := &t0
    if Cond() {
        y := T(p: &x)
        h := H(a: &t0, w: W(r: &y))
        keep = h.w.Get() // <- E0505
    }
    Use(keep)
}

StoreDepth() {
    x: i32 = 1
    t0 := T(p: &x)
    var s := Slot(r: &t0)
    if Cond() {
        y := T(p: &x)
        h := H(a: &t0, w: W(r: &y))
        Put(mut s, &h) // <- E0505
    }
    Use(s.r)
}

StoreField() {
    x: i32 = 1
    t0 := T(p: &x)
    var s := Slot(r: &t0)
    if Cond() {
        y := T(p: &x)
        h := H(a: &t0, w: W(r: &y))
        PutW(mut s, &h.w) // <- E0505
    }
    Use(s.r)
}
