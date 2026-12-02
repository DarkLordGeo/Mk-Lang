// verdict: ok
// note: the precision twin of WT-split-field-call: the call result points at o.sub, the only Sub inside Outer, so the store lands in o.sub alone, and o.sub is replaced before short dies: o.a never holds short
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

GetSub(o: mut Outer): mut Sub {
    return mut o.sub
}

Caller() {
    x0: i32 = 1
    var o := Outer(a: &x0, sub: Sub(r: &x0))
    if Cond() {
        short: i32 = 2
        PutR(&short, GetSub(mut o))
        o.sub = Sub(r: &x0)
    }
    Use(o.a)
    Use(o.sub.r)
}
