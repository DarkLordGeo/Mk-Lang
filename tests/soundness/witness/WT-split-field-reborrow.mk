// verdict: reject E0505
// note: as WT-split-field through a reborrow local: w := mut o.sub holds the loan of o's field 1, and PutR(&short, w) stores short into o.sub, E0505 at `&short`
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
        w := mut o.sub
        PutR(&short, w) // <- E0505
    }
    Use(o.sub.r)
}
