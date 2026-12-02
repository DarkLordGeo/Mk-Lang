// verdict: reject E0505
// note: as WT-split-field with a two-step path: `PutN(x: &i32 into m.sub.r, m: mut Mid)` on `mut o.mid`, o's field 2, while the path's steps are fields 1 and 0 of Mid and Sub. The store lands in o.mid, E0505 at `&short`
struct Sub {
    r: &i32
}

struct Mid {
    k: &i32
    sub: Sub
}

struct Outer {
    a: &i32
    b: &i32
    mid: Mid
}

PutN(x: &i32 into m.sub.r, m: mut Mid) {
    m.sub.r = x
}

Caller() {
    x0: i32 = 1
    var o := Outer(a: &x0, b: &x0, mid: Mid(k: &x0, sub: Sub(r: &x0)))
    if Cond() {
        short: i32 = 2
        PutN(&short, mut o.mid) // <- E0505
    }
    Use(o.mid.sub.r)
}
