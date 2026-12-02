// verdict: ok
// note: the precision twin of WT-split-field: PutR stores short into o.sub only, and o.sub is replaced before short dies, so o.a (field 0, the index of the path's step r in Sub) never holds short and Use(o.a) is fine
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
        PutR(&short, mut o.sub)
        o.sub = Sub(r: &x0)
    }
    Use(o.a)
    Use(o.sub.r)
}
