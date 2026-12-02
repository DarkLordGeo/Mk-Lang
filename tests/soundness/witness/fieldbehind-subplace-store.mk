// verdict: reject E0505
// note: a write path B(2, [0]) of W (dst.r = w.r) reached through &rh.w, a shared reborrow into the inline h.w through a reference to the split local h. What is stored is what h.w holds (the loan on y), never h's field 0 (h.a, the loan on t0). Accepted, s.r reads y's dead slot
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

PutW(dst: mut Slot, w: &W) {
    dst.r = w.r
}

Reborrow() {
    x: i32 = 1
    t0 := T(p: &x)
    var s := Slot(r: &t0)
    if Cond() {
        y := T(p: &x)
        h := H(a: &t0, w: W(r: &y))
        rh := &h
        PutW(mut s, &rh.w) // <- E0505
    }
    Use(s.r)
}
