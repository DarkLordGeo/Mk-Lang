// verdict: reject E0505
// note: `PutR(x: &i32 into s.r, s: mut Sub)` called as `PutR(&short, mut o.sub)` on a split local o: the path's step r is field 0 of Sub, while the argument borrows o's field 1. The store lands in o.sub, so o holds short's loan in field 1 and `&short` is E0505. Comparing the step with the borrowed field index drops the store: accepted, Use(o.sub.r) reads short after its scope
struct Sub {
    r: &i32
}

struct Outer {
    a: &i32
    sub: Sub
}

PutR(x: &i32 into s.r, s: mut Sub) {
    s.r = x
}

Caller() {
    x0: i32 = 1
    var o := Outer(a: &x0, sub: Sub(r: &x0))
    if Cond() {
        short: i32 = 2
        PutR(&short, mut o.sub) // <- E0505
    }
    Use(o.sub.r)
}
