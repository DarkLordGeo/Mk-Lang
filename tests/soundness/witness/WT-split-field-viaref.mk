// verdict: reject E0505
// note: as WT-split-field through a reference local: w := mut o, then `PutR(&short, mut w.sub)` borrows a field inside what w points at. The step r is Sub's field 0, not o's, so the store lands in o (every field, as the step does not name one of o's), E0505 at `&short`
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
        w := mut o
        PutR(&short, mut w.sub) // <- E0505
    }
    Use(o.sub.r)
}
